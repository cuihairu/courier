// L2 Core session domain (contract auth.md F5–F8): cold-start recovery, refresh rotation, logout revocation,
// device listing. Security events (REFRESH_REUSED/TOKEN_REVOKED) → local wipe
// (the whole session was revoked server-side, contract auth.md "replay detection").
#ifndef COURIER_CORE_SESSION_HPP
#define COURIER_CORE_SESSION_HPP

#include <optional>
#include <string>

#include "api_client.hpp"
#include "lifecycle.hpp"
#include "token_store.hpp"
#include "types.hpp"

namespace courier {

class SessionService {
public:
    // api is back-filled by the two-stage CourierClient assembly (session is created first, api later — api's
    // token_provider/refresh_hook call back into this service, so a natural cycle exists and wiring must be deferred).
    SessionService(TokenStore* store, LifecycleMachine* lifecycle)
        : store_(store), lifecycle_(lifecycle) {}

    /// Back-filled during CourierClient assembly (internal wiring point, not part of the public construction path).
    void attach_api(ApiClient* api) { api_ = api; }

    /// Current session (at cold start it tries to recover from the store; nullopt = unauthenticated).
    std::optional<SessionDto> current() { return store_->load(); }

    /// Current access token (automatically the new value after rotation; empty = unauthenticated).
    std::string access_token() {
        const std::optional<SessionDto> s = store_->load();
        return s.has_value() ? s->access_token : std::string();
    }

    /// Persist a fresh session (called by IdentityService via on_session after login/rotation succeeds).
    void adopt(const SessionDto& session) {
        store_->save(session);
        lifecycle_->report_account_id(session.account.has_value() ? session.account->id
                                                                  : std::string());  // account-switch detection (events.md)
    }

    /// Local wipe (after successful logout / a security event).
    void clear() { store_->clear(); }

    /// Refresh rotation. Returns whether fresh credentials were obtained (synchronous contract: re-entry is refused).
    bool refresh() {
        if (refreshing_) {
            return false;  // re-entry guard (the synchronous core has no concurrency; defends against recursive refresh)
        }
        refreshing_ = true;
        const bool ok = try_refresh();
        refreshing_ = false;
        return ok;
    }

    /// Logout: revoke the current session (F6, Bearer) + local wipe; the local store is wiped even if the server fails (best effort).
    bool logout() {
        bool revoked = false;
        if (api_ != nullptr) {
            const RequestOutcome out = api_->request("POST", "/v1/identity/logout", nullptr, true);
            revoked = out.ok;
        }
        store_->clear();
        lifecycle_->try_fire(LifecycleTrigger::kSignedOut);
        return revoked;
    }

    /// Current session info (F7).
    RequestOutcome info() {
        return require_api()->request("GET", "/v1/identity/session", nullptr, true);
    }

    /// List of bound devices (F8).
    RequestOutcome list_devices() {
        return require_api()->request("GET", "/v1/identity/devices", nullptr, true);
    }

    /// Unbind a device and revoke all of its sessions (F9; device_id needs URL encoding).
    RequestOutcome unbind_device(const std::string& device_id) {
        return require_api()->request("DELETE", "/v1/identity/devices/" + url_encode(device_id),
                                      nullptr, true);
    }

private:
    ApiClient* require_api() {
        return api_;  // unwired = programming error (must be constructed via CourierClient); the caller checks for null
    }

    bool try_refresh() {
        const std::optional<SessionDto> current = store_->load();
        if (!current.has_value()) {
            return false;
        }
        lifecycle_->raise_token_expired();  // contract event: automatic refresh starts (state unchanged)
        json::Value body = json::Value::object();
        body.set("refreshToken", json::Value::str(current->refresh_token));
        const RequestOutcome out = require_api()->request("POST", "/v1/identity/refresh", &body, false);
        if (out.ok) {
            store_->save(decode_session(out.data));
            return true;
        }
        if (out.error.wire == "AUTH_REFRESH_REUSED" || out.error.wire == "AUTH_TOKEN_REVOKED") {
            // Security event: local wipe + lifecycle sign-out (re-login; contract auth.md "replay detection").
            store_->clear();
            lifecycle_->try_fire(LifecycleTrigger::kSignedOut);
            return false;
        }
        return false;  // other errors: this refresh failed (the caller judges the original 401 from the outcome)
    }

    ApiClient* api_ = nullptr;
    TokenStore* store_;
    LifecycleMachine* lifecycle_;
    bool refreshing_ = false;
};

}  // namespace courier

#endif  // COURIER_CORE_SESSION_HPP
