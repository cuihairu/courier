// L2 Identity domain DTOs (auth.md Frozen v1, fields map one-to-one to the wire camelCase;
// Newtonsoft camelCase resolver maps uniformly, unknown fields tolerated).
// An optional field left unset = omitted from serialization (Json.NullValueHandling.Ignore).
using System.Collections.Generic;

namespace Courier.Identity
{
    // --- Requests ---

    /// <summary>POST /v1/identity/register</summary>
    public sealed class RegisterRequest
    {
        public string Email { get; set; }
        public string Password { get; set; }
        public string DeviceId { get; set; }    // optional
        public string Platform { get; set; }    // optional
    }

    /// <summary>POST /v1/identity/login</summary>
    public sealed class LoginRequest
    {
        public string Email { get; set; }
        public string Password { get; set; }
        public string DeviceId { get; set; }    // optional
        public string Platform { get; set; }    // optional
    }

    /// <summary>POST /v1/identity/guest (idempotent per device)</summary>
    public sealed class GuestRequest
    {
        public string DeviceId { get; set; }
        public string Platform { get; set; }    // optional
    }

    /// <summary>POST /v1/identity/bind (guest promotion)</summary>
    public sealed class BindRequest
    {
        public string Email { get; set; }
        public string Password { get; set; }
    }

    /// <summary>POST /v1/identity/refresh</summary>
    public sealed class RefreshRequest
    {
        public string RefreshToken { get; set; }
    }

    /// <summary>POST /v1/identity/account/delete/cancel (grace-period cancellation, anonymous; one-time token).</summary>
    public sealed class CancelDeleteRequest
    {
        public string CancelToken { get; set; }
    }

    /// <summary>POST /v1/identity/oauth/bind (bind a third-party identity; Bearer).</summary>
    public sealed class OauthBindRequest
    {
        public string Provider { get; set; }
        public string Token { get; set; }
    }

    /// <summary>POST /v1/identity/oauth/exchange (v1.1 oauth.md: the SDK bundles no third-party SDK;
    /// credentials are obtained through the integrator's own integration; a credential is sent only once and never cached locally; TokenType defaults to ID_TOKEN).</summary>
    public sealed class OAuthExchangeRequest
    {
        public string Provider { get; set; }
        public string Token { get; set; }
        public string TokenType { get; set; }   // ID_TOKEN / ACCESS_TOKEN / CODE, optional
        public string DeviceId { get; set; }    // optional
        public string Platform { get; set; }    // optional
    }

    // --- Responses ---

    public sealed class AccountDto
    {
        public string Id { get; set; }
        public string Type { get; set; }        // EMAIL / GUEST
        public string Email { get; set; }       // omitted for GUEST
        public string Status { get; set; }      // ACTIVE / DISABLED / PENDING_DELETE / DELETED (v1.1)
        public string CreatedAt { get; set; }   // RFC3339 ms UTC
    }

    /// <summary>Session response for login/register/guest/refresh.</summary>
    public sealed class SessionDto
    {
        public AccountDto Account { get; set; }
        public string AccessToken { get; set; }
        public string AccessExpiresAt { get; set; }
        public string RefreshToken { get; set; }
        public string RefreshExpiresAt { get; set; }
        public string DeviceId { get; set; }
    }

    /// <summary>GET /v1/identity/session.</summary>
    public sealed class SessionInfoDto
    {
        public AccountDto Account { get; set; }
        public string SessionId { get; set; }
        public string DeviceId { get; set; }
    }

    public sealed class DeviceDto
    {
        public string Id { get; set; }
        public string DeviceId { get; set; }
        public string Platform { get; set; }
        public string CreatedAt { get; set; }
    }

    /// <summary>GET /v1/identity/devices (pagination envelope: items + nextCursor; missing/empty = last page).</summary>
    public sealed class DeviceListDto
    {
        public List<DeviceDto> Items { get; set; }
        public string NextCursor { get; set; }
    }

    /// <summary>POST /v1/identity/account/delete response (v1.1): PENDING_DELETE carries a one-time
    /// CancelToken; DELETED (immediate deletion: GUEST, or grace period configured to 0) carries DeletedAt.</summary>
    public sealed class DeleteAccountDto
    {
        public string Status { get; set; }       // PENDING_DELETE / DELETED
        public string CancelToken { get; set; }  // grace-period cancellation credential, one-time, cancellation endpoint is anonymous
        public bool PendingDelete { get; set; }
        public string DeletedAt { get; set; }    // RFC3339 ms UTC, present only on immediate deletion
    }

    /// <summary>A bound third-party identity (v1.1 oauth.md GET bindings: Subject is not returned,
    /// preventing third-party identifiers from leaking on the client side).</summary>
    public sealed class OAuthBindingDto
    {
        public string Provider { get; set; }
        public string CreatedAt { get; set; }
    }

    /// <summary>GET /v1/identity/oauth/bindings (pagination envelope: items + nextCursor; missing/empty = last page).</summary>
    public sealed class OAuthBindingListDto
    {
        public List<OAuthBindingDto> Items { get; set; }
        public string NextCursor { get; set; }
    }
}
