// L2 Core identity domain (contract auth.md F1–F4). register/login/guest are anonymous, bind requires Bearer;
// success responses are always a fresh session (except bind: returns the account) — handed back to the owner via on_session for persistence.
// restore (cold-start recovery), refresh rotation, and logout revocation belong to SessionService.
#ifndef COURIER_CORE_IDENTITY_HPP
#define COURIER_CORE_IDENTITY_HPP

#include <functional>
#include <string>

#include "api_client.hpp"
#include "types.hpp"

namespace courier {

class IdentityService {
public:
    IdentityService(ApiClient* api, std::function<void(const SessionDto&)> on_session)
        : api_(api), on_session_(std::move(on_session)) {}

    /// Email + password register and login (F1).
    RequestOutcome register_account(const CredentialsRequest& request) {
        return send("register", encode_credentials(request));
    }

    /// Email + password login (F2).
    RequestOutcome login(const CredentialsRequest& request) {
        return send("login", encode_credentials(request));
    }

    /// Guest login (F3, idempotent per device: the same device returns to the same guest account).
    RequestOutcome guest(const GuestRequest& request) {
        return send("guest", encode_guest(request));
    }

    /// Bind an email to a guest account (upgrade, F4; Bearer; returns the upgraded account, session unchanged).
    RequestOutcome bind(const BindRequest& request) {
        json::Value body = encode_bind(request);
        return api_->request("POST", prefix() + "bind", &body, true);
    }

    /// Refresh rotation (F5, anonymous; the response is the rotated fresh session).
    RequestOutcome refresh(const std::string& refresh_token) {
        json::Value body = json::Value::object();
        body.set("refreshToken", json::Value::str(refresh_token));
        return send("refresh", body);
    }

    /// Delete account (v1.1): acceptance revokes all sessions immediately. EMAIL goes through a grace period (data is a
    /// DeleteAccountDto, parsed by decode_delete_account; PENDING_DELETE + one-shot cancel_token), GUEST is deleted at once;
    /// login during the grace period is rejected (AUTH_ACCOUNT_PENDING_DELETE).
    RequestOutcome delete_account() {
        return api_->request("POST", prefix() + "account/delete", nullptr, true);
    }

    /// Cancel deletion within the grace period (v1.1, anonymous): the token is one-shot; revoked sessions are not restored, re-login required;
    /// invalid/expired → AUTH_DELETE_TOKEN_INVALID.
    RequestOutcome cancel_delete(const std::string& cancel_token) {
        json::Value body = encode_cancel_delete(cancel_token);
        return api_->request("POST", prefix() + "account/delete/cancel", &body, false);
    }

    /// Exchange a third-party credential for a session (v1.1 oauth.md): no match creates a type=OAUTH account, a match logs into
    /// the same account (a fresh session is issued each time). OAUTH_IDENTITY_INVALID → prompt re-authorization, no automatic retry;
    /// OAUTH_PROVIDER_UNKNOWN → this login method is unavailable (possibly not configured).
    RequestOutcome oauth_exchange(const OAuthExchangeRequest& request) {
        return send("oauth/exchange", encode_oauth_exchange(request));
    }

    /// Bind a third-party identity to the current account (v1.1 oauth.md; Bearer): enables one-click login next time.
    /// OAUTH_IDENTITY_TAKEN → the identity is already bound to another account; the user can be guided to log in with that account instead.
    RequestOutcome oauth_bind(const std::string& provider, const std::string& token) {
        json::Value body = encode_oauth_bind(provider, token);
        return api_->request("POST", prefix() + "oauth/bind", &body, true);
    }

    /// Unbind the given provider (v1.1 oauth.md; Bearer, idempotent; unbinding does not affect the account itself).
    RequestOutcome oauth_unbind(const std::string& provider) {
        return api_->request("DELETE", prefix() + "oauth/bindings/" + provider, nullptr, true);
    }

    /// List of identities bound to the current account (v1.1 oauth.md; Bearer; ascending by created_at, subject not returned;
    /// data is an OAuthBindingListDto, parsed by decode_oauth_bindings).
    RequestOutcome oauth_bindings() {
        return api_->request("GET", prefix() + "oauth/bindings", nullptr, true);
    }

private:
    static std::string prefix() { return "/v1/identity/"; }

    RequestOutcome send(const char* action, const json::Value& body) {
        const RequestOutcome out = api_->request("POST", prefix() + action, &body, false);
        if (out.ok && out.data.is_object() && out.data.has("accessToken")) {
            on_session_(decode_session(out.data));
        }
        return out;
    }

    ApiClient* api_;
    std::function<void(const SessionDto&)> on_session_;
};

}  // namespace courier

#endif  // COURIER_CORE_IDENTITY_HPP
