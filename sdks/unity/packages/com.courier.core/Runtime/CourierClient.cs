// L2 facade: CourierClient.Init({ gameId, env, endpoint }) -> per-domain sub-modules (layers.md L2).
// Orchestration: config validation -> state machine -> token restore; the login family all go through AuthStarted/.../EnterPlayerReady.
// Platform agnostic: transport/storage/clock arrive via injected interfaces, L3 Adapter supplies the implementations.
using System;
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;
using Courier.Identity;
using Courier.Session;

namespace Courier
{
    public sealed class CourierClient
    {
        readonly CourierConfig _config;
        readonly ApiClient _api;
        readonly IdentityService _identity;
        readonly SessionService _session;

        public CourierConfig Config { get { return _config; } }
        public LifecycleMachine Lifecycle { get; }
        public IdentityService Identity { get { return _identity; } }
        public SessionService Session { get { return _session; } }

        /// <summary>L2 channel entry: lets the service package (com.courier.service) facade reuse the same ApiClient
        /// (token/refresh/envelope/retry are not wired twice). Business code must not hold this directly -- route domain calls through the service package.</summary>
        public ApiClient Api { get { return _api; } }

        public CourierClient(CourierConfig config, ITransport transport, ITokenStore tokenStore,
            IClock clock = null, RetryPolicy retry = null)
        {
            _config = config;
            Lifecycle = new LifecycleMachine();
            _api = new ApiClient(config, transport, retry)
            {
                AccessTokenProvider = () => _session == null || _session.Current == null
                    ? null
                    : _session.Current.AccessToken,
                RefreshHook = async () => _session != null &&
                    await _session.TryRefreshAsync(CancellationToken.None).ConfigureAwait(false)
            };
            _identity = new IdentityService(_api);
            _session = new SessionService(_api, _identity, tokenStore, clock ?? SystemClock.Instance, Lifecycle);
        }

        /// <summary>Initialization: validate config -> restore session -> Ready -> (restored session) enter the authenticated state.</summary>
        public async Task InitAsync(CancellationToken ct)
        {
            _config.Validate();
            Lifecycle.Fire(LifecycleTrigger.InitStarted);
            var restored = await _session.RestoreAsync(ct).ConfigureAwait(false);
            Lifecycle.Fire(LifecycleTrigger.InitCompleted);
            if (restored)
            {
                // Restored session: silently enter the authenticated state (AuthStarted/AuthSucceeded are not contract events, not emitted outward).
                Lifecycle.Fire(LifecycleTrigger.AuthStarted);
                Lifecycle.Fire(LifecycleTrigger.AuthSucceeded);
                Lifecycle.Fire(LifecycleTrigger.EnterPlayerReady);
            }
        }

        /// <summary>Email registration with login (auth.md POST /register).</summary>
        public async Task<SessionDto> RegisterAsync(RegisterRequest request, CancellationToken ct)
        {
            return await AuthAsync(() => _identity.RegisterAsync(request, ct), ct).ConfigureAwait(false);
        }

        public async Task<SessionDto> LoginAsync(LoginRequest request, CancellationToken ct)
        {
            return await AuthAsync(() => _identity.LoginAsync(request, ct), ct).ConfigureAwait(false);
        }

        /// <summary>Guest login (idempotent per device, auth.md POST /guest).</summary>
        public async Task<SessionDto> GuestAsync(GuestRequest request, CancellationToken ct)
        {
            return await AuthAsync(() => _identity.GuestAsync(request, ct), ct).ConfigureAwait(false);
        }

        /// <summary>Guest account promotion (current session Bearer; promotion does not change the session, state unchanged).</summary>
        public Task<AccountDto> BindAsync(BindRequest request, CancellationToken ct)
        {
            return _identity.BindAsync(request, ct);
        }

        /// <summary>Exchange a third-party credential for a session (v1.1 oauth.md; login-family orchestration, session persisted + lifecycle transition).</summary>
        public Task<SessionDto> OAuthExchangeAsync(OAuthExchangeRequest request, CancellationToken ct)
        {
            return AuthAsync(() => _identity.ExchangeAsync(request, ct), ct);
        }

        /// <summary>Bind a third-party identity (current session Bearer; binding does not change the session, state unchanged).</summary>
        public Task<OAuthBindingDto> OauthBindAsync(string provider, string token, CancellationToken ct)
        {
            return _identity.OauthBindAsync(provider, token, ct);
        }

        /// <summary>Unbind the given provider (Bearer, idempotent; unbinding does not affect the account itself).</summary>
        public Task OauthUnbindAsync(string provider, CancellationToken ct)
        {
            return _identity.OauthUnbindAsync(provider, ct);
        }

        /// <summary>List of third-party identities bound to the current account (Bearer; ascending by CreatedAt, Subject not returned).</summary>
        public Task<OAuthBindingListDto> OauthBindingsAsync(CancellationToken ct)
        {
            return _identity.OauthBindingsAsync(ct);
        }

        /// <summary>Sign out: server-side revocation + local cleanup + signed_out.</summary>
        public Task SignOutAsync(CancellationToken ct)
        {
            return _session.SignOutAsync(ct);
        }

        /// <summary>Login-family orchestration: Ready/SignedOut -> Authenticating -> Authenticated -> PlayerReady.</summary>
        async Task<SessionDto> AuthAsync(Func<Task<SessionDto>> call, CancellationToken ct)
        {
            if (Lifecycle.State != LifecycleState.Ready && Lifecycle.State != LifecycleState.SignedOut)
            {
                throw new InvalidOperationException(
                    "login requires state Ready/SignedOut, current: " + Lifecycle.State);
            }
            Lifecycle.Fire(LifecycleTrigger.AuthStarted);
            try
            {
                var dto = await call().ConfigureAwait(false);
                _session.SetSession(dto);
                Lifecycle.Fire(LifecycleTrigger.AuthSucceeded);
                Lifecycle.Fire(LifecycleTrigger.EnterPlayerReady);
                return dto;
            }
            catch
            {
                if (Lifecycle.State == LifecycleState.Authenticating)
                {
                    Lifecycle.Fire(LifecycleTrigger.AuthFailed);
                }
                throw;
            }
        }
    }
}
