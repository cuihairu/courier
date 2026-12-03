// L2 Identity domain: the client-facing side of the auth.md Frozen v1 "Endpoint Overview".
// Stateless: tokens are fetched fresh via ApiClient's AccessTokenProvider; lifecycle orchestration lives in CourierClient.
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;

namespace Courier.Identity
{
    public sealed class IdentityService
    {
        const string Prefix = "/v1/identity/";

        readonly ApiClient _api;

        public IdentityService(ApiClient api)
        {
            _api = api;
        }

        public Task<SessionDto> RegisterAsync(RegisterRequest request, CancellationToken ct)
        {
            return Send<SessionDto>("POST", "register", request, false, ct);
        }

        public Task<SessionDto> LoginAsync(LoginRequest request, CancellationToken ct)
        {
            return Send<SessionDto>("POST", "login", request, false, ct);
        }

        public Task<SessionDto> GuestAsync(GuestRequest request, CancellationToken ct)
        {
            return Send<SessionDto>("POST", "guest", request, false, ct);
        }

        /// <summary>Guest promotion (Bearer).</summary>
        public Task<AccountDto> BindAsync(BindRequest request, CancellationToken ct)
        {
            return Send<AccountDto>("POST", "bind", request, true, ct);
        }

        public Task<SessionDto> RefreshAsync(RefreshRequest request, CancellationToken ct)
        {
            return Send<SessionDto>("POST", "refresh", request, false, ct);
        }

        public Task LogoutAsync(CancellationToken ct)
        {
            return SendVoid("POST", "logout", null, true, ct);
        }

        public Task<SessionInfoDto> GetSessionAsync(CancellationToken ct)
        {
            return Send<SessionInfoDto>("GET", "session", null, true, ct);
        }

        public Task<DeviceListDto> ListDevicesAsync(CancellationToken ct)
        {
            return Send<DeviceListDto>("GET", "devices", null, true, ct);
        }

        /// <summary>DELETE /v1/identity/devices/{deviceId} (unbinds the device and revokes all its sessions).</summary>
        public Task UnbindDeviceAsync(string deviceId, CancellationToken ct)
        {
            return SendVoid("DELETE", "devices/" + deviceId, null, true, ct);
        }

        /// <summary>POST /v1/identity/account/delete (v1.1): acceptance revokes all sessions immediately.
        /// EMAIL goes through a grace period (response PENDING_DELETE + one-time CancelToken); GUEST is deleted immediately;
        /// login during the grace period is rejected (AUTH_ACCOUNT_PENDING_DELETE).</summary>
        public Task<DeleteAccountDto> DeleteAccountAsync(CancellationToken ct)
        {
            return Send<DeleteAccountDto>("POST", "account/delete", null, true, ct);
        }

        /// <summary>POST /v1/identity/account/delete/cancel (v1.1, anonymous): cancels within the grace period,
        /// one-time CancelToken; already revoked sessions are not restored, re-login is required; invalid/expired token -> AUTH_DELETE_TOKEN_INVALID.</summary>
        public Task CancelDeleteAsync(string cancelToken, CancellationToken ct)
        {
            return SendVoid("POST", "account/delete/cancel",
                new CancelDeleteRequest { CancelToken = cancelToken }, false, ct);
        }

        /// <summary>POST /v1/identity/oauth/exchange (v1.1 oauth.md): exchanges a third-party credential for a session;
        /// no match creates a type=OAUTH account, a hit logs into the same account (a fresh session is issued each time);
        /// OAUTH_IDENTITY_INVALID -> prompt re-authorization, never retried automatically;
        /// OAUTH_PROVIDER_UNKNOWN -> this login method is unavailable (possibly not configured).</summary>
        public Task<SessionDto> ExchangeAsync(OAuthExchangeRequest request, CancellationToken ct)
        {
            return Send<SessionDto>("POST", "oauth/exchange", request, false, ct);
        }

        /// <summary>POST /v1/identity/oauth/bind (v1.1 oauth.md; Bearer): binds a third-party identity
        /// for one-click login next time; OAUTH_IDENTITY_TAKEN -> that identity is already bound to another account, the user may be guided to log in with that account.</summary>
        public Task<OAuthBindingDto> OauthBindAsync(string provider, string token, CancellationToken ct)
        {
            return Send<OAuthBindingDto>("POST", "oauth/bind",
                new OauthBindRequest { Provider = provider, Token = token }, true, ct);
        }

        /// <summary>DELETE /v1/identity/oauth/bindings/{provider} (v1.1 oauth.md; Bearer, idempotent;
        /// unbinding does not affect the account itself).</summary>
        public Task OauthUnbindAsync(string provider, CancellationToken ct)
        {
            return SendVoid("DELETE", "oauth/bindings/" + provider, null, true, ct);
        }

        /// <summary>GET /v1/identity/oauth/bindings (v1.1 oauth.md; Bearer; ascending by CreatedAt,
        /// Subject not returned).</summary>
        public Task<OAuthBindingListDto> OauthBindingsAsync(CancellationToken ct)
        {
            return Send<OAuthBindingListDto>("GET", "oauth/bindings", null, true, ct);
        }

        async Task<T> Send<T>(string method, string action, object body, bool withAuth, CancellationToken ct)
        {
            var data = await _api.SendAsync(method, Prefix + action, body, withAuth, ct).ConfigureAwait(false);
            return Json.Deserialize<T>(data);
        }

        async Task SendVoid(string method, string action, object body, bool withAuth, CancellationToken ct)
        {
            await _api.SendAsync(method, Prefix + action, body, withAuth, ct).ConfigureAwait(false);
        }
    }
}
