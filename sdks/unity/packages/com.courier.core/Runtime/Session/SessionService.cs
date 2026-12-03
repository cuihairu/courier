// L2 Session domain: token rotation and lifecycle (auth.md "Token model").
// - access token auto-refreshes on expiry (single-flight); AUTH_REFRESH_REUSED / AUTH_TOKEN_REVOKED -> clear local + signed_out
// - persistence via ITokenStore (L3 secure storage); time checks via injected IClock
using System;
using System.Globalization;
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;
using Courier.Identity;

namespace Courier.Session
{
    public sealed class SessionService
    {
        static readonly TimeSpan ExpirySkew = TimeSpan.FromSeconds(30);

        readonly ApiClient _api;
        readonly IdentityService _identity;
        readonly ITokenStore _store;
        readonly IClock _clock;
        readonly LifecycleMachine _lifecycle;
        readonly SemaphoreSlim _refreshLock = new SemaphoreSlim(1, 1);
        Task<bool> _refreshInFlight;  // shared single-flight handle: concurrent callers follow the same rotation (same semantics as TS/Godot)

        public SessionService(ApiClient api, IdentityService identity, ITokenStore store,
            IClock clock, LifecycleMachine lifecycle)
        {
            _api = api;
            _identity = identity;
            _store = store;
            _clock = clock;
            _lifecycle = lifecycle;
        }

        /// <summary>Current credentials; null when not authenticated.</summary>
        public StoredTokens Current { get; private set; }

        public bool IsAuthenticated { get { return Current != null; } }

        /// <summary>Written and persisted after login/register/guest/refresh; raises account_switched on account switch.</summary>
        public void SetSession(SessionDto dto)
        {
            Current = new StoredTokens
            {
                AccountId = dto.Account == null ? null : dto.Account.Id,
                SessionId = null,  // session id is not part of the session DTO; obtain via GET /session or the device list
                DeviceId = dto.DeviceId,
                AccessToken = dto.AccessToken,
                AccessExpiresAt = dto.AccessExpiresAt,
                RefreshToken = dto.RefreshToken,
                RefreshExpiresAt = dto.RefreshExpiresAt
            };
            _store.Save(Current);
            _lifecycle.ReportAccountId(Current.AccountId);
        }

        /// <summary>Restore on Init: refresh already expired -> clear local (stay in Ready); valid -> restore the authenticated state.</summary>
        public async Task<bool> RestoreAsync(CancellationToken ct)
        {
            Current = _store.Load();
            if (Current == null || string.IsNullOrEmpty(Current.RefreshToken))
            {
                Current = null;
                return false;
            }
            if (IsExpired(Current.RefreshExpiresAt))
            {
                ClearLocal();
                return false;
            }
            // A restored session is authenticated: replace the access token first if it has expired.
            if (IsExpired(Current.AccessExpiresAt))
            {
                var ok = await TryRefreshAsync(ct).ConfigureAwait(false);
                return ok;
            }
            _lifecycle.ReportAccountId(Current.AccountId);
            return true;
        }

        /// <summary>Usable access token; refreshes automatically on expiry; throws COMMON_UNAUTHENTICATED when not authenticated.</summary>
        public async Task<string> GetValidAccessTokenAsync(CancellationToken ct)
        {
            if (Current == null)
            {
                throw new CourierException(CourierError.Unauthenticated("not authenticated"));
            }
            if (IsExpired(Current.AccessExpiresAt) &&
                !await TryRefreshAsync(ct).ConfigureAwait(false))
            {
                throw new CourierException(CourierError.Unauthenticated("session expired"));
            }
            return Current.AccessToken;
        }

        /// <summary>refresh rotation (single-flight: concurrent callers share one request, latecomers follow the
        /// in-flight rotation without a second refresh). Security events (REUSED/REVOKED) -> clear local + signed_out.
        /// Returns whether new credentials were obtained.</summary>
        public async Task<bool> TryRefreshAsync(CancellationToken ct)
        {
            var inFlight = _refreshInFlight;   // single-threaded continuation path reads the shared handle first to avoid a pointless lock wait
            if (inFlight != null)
            {
                return await inFlight.ConfigureAwait(false);
            }
            await _refreshLock.WaitAsync(ct).ConfigureAwait(false);
            try
            {
                if (Current == null)
                {
                    return false;
                }
                // a rotation went in-flight while waiting for the lock: follow it, do not refresh twice (the old refresh token was already consumed by the previous rotation).
                inFlight = _refreshInFlight;
                if (inFlight != null)
                {
                    return await inFlight.ConfigureAwait(false);
                }
                _lifecycle.RaiseTokenExpired();
                var task = RefreshCoreAsync(ct);
                _refreshInFlight = task;   // only the owner clears it; followers' finally must not
                try
                {
                    return await task.ConfigureAwait(false);
                }
                finally
                {
                    _refreshInFlight = null;
                }
            }
            finally
            {
                _refreshLock.Release();
            }
        }

        async Task<bool> RefreshCoreAsync(CancellationToken ct)
        {
            try
            {
                var dto = await _identity.RefreshAsync(
                    new RefreshRequest { RefreshToken = Current.RefreshToken }, ct).ConfigureAwait(false);
                SetSession(dto);
                return true;
            }
            catch (CourierException e)
            {
                var wire = e.Error == null ? null : e.Error.WireCode;
                if (wire == "AUTH_REFRESH_REUSED" || wire == "AUTH_TOKEN_REVOKED")
                {
                    // Security event: the whole session has been revoked server-side; tear down local state (contract auth.md "replay detection").
                    ClearLocal();
                    if (_lifecycle.State == LifecycleState.Authenticated ||
                        _lifecycle.State == LifecycleState.PlayerReady)
                    {
                        _lifecycle.Fire(LifecycleTrigger.SignedOut);
                    }
                    return false;
                }
                throw;
            }
        }

        /// <summary>Sign out: server-side revocation (best effort) + local teardown + signed_out.</summary>
        public async Task SignOutAsync(CancellationToken ct)
        {
            try
            {
                await _identity.LogoutAsync(ct).ConfigureAwait(false);
            }
            catch (CourierException)
            {
                // server unavailable/already revoked: local teardown alone satisfies sign-out semantics (idempotent).
            }
            ClearLocal();
            if (_lifecycle.State == LifecycleState.Authenticated ||
                _lifecycle.State == LifecycleState.PlayerReady)
            {
                _lifecycle.Fire(LifecycleTrigger.SignedOut);
            }
        }

        /// <summary>Clear local credentials (including persisted storage).</summary>
        public void ClearLocal()
        {
            Current = null;
            _store.Clear();
        }

        bool IsExpired(string expiresAtIso)
        {
            if (string.IsNullOrEmpty(expiresAtIso))
            {
                return true;
            }
            DateTimeOffset expiresAt;
            if (!DateTimeOffset.TryParse(expiresAtIso, CultureInfo.InvariantCulture,
                    DateTimeStyles.AssumeUniversal, out expiresAt))
            {
                return true;
            }
            return _clock.UtcNow >= expiresAt - ExpirySkew;
        }
    }
}
