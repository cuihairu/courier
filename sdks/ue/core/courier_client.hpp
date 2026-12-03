// Courier UE SDK facade (isomorphic to cocos courierClient.ts / unity CourierClient): assembles the
// lifecycle state machine + ApiClient + identity/session; domain services are wired in per batch (aligned with the
// unity CourierServices facade). Dependency direction is service→core; core has zero platform references (platform differences are confined to Transport/TokenStore).
#ifndef COURIER_CORE_COURIER_CLIENT_HPP
#define COURIER_CORE_COURIER_CLIENT_HPP

#include <memory>
#include <string>
#include <utility>

#include "api_client.hpp"
#include "identity.hpp"
#include "lifecycle.hpp"
#include "session.hpp"
#include "token_store.hpp"
#include "types.hpp"

namespace courier {

struct CourierClientOptions {
    CourierConfig config;
    Transport* transport = nullptr;
    TokenStore* token_store = nullptr;  // null = in-memory implementation (tests / no persistence)
    RetryPolicy retry;
    std::function<void(int)> sleep;  // backoff sleep injection (tests)
};

class CourierClient {
public:
    explicit CourierClient(CourierClientOptions options)
        : config_(options.config),
          external_store_(options.token_store),
          owned_store_(std::make_unique<MemoryTokenStore>()),
          session_(store(), &lifecycle_) {
        ApiClientOptions api_options;
        api_options.config = config_;
        api_options.transport = options.transport;
        api_options.retry = options.retry;
        api_options.sleep = std::move(options.sleep);
        api_options.access_token_provider = [this] { return session_.access_token(); };
        api_options.refresh_hook = [this] { return session_.refresh(); };
        api_ = std::make_unique<ApiClient>(std::move(api_options));
        session_.attach_api(api_.get());
        identity_ = std::make_unique<IdentityService>(
            api_.get(), [this](const SessionDto& s) { session_.adopt(s); });
    }

    const CourierConfig& config() const { return config_; }
    LifecycleMachine& lifecycle() { return lifecycle_; }
    ApiClient& api() { return *api_; }
    IdentityService& identity() { return *identity_; }
    SessionService& session() { return session_; }

    /// Whether the config is valid (gameId/env must be present and non-blank, contract scope.md).
    bool config_valid() const {
        return non_blank(config_.game_id) && non_blank(config_.env);
    }

    /// Init (Uninitialized→Initializing→Ready): validates the config, then advances the state machine.
    /// Returns whether it succeeded (invalid config / repeated init → false, state unchanged).
    bool init() {
        if (!config_valid()) {
            return false;
        }
        if (!lifecycle_.fire(LifecycleTrigger::kInitStarted)) {
            return false;  // repeated init: already past Uninitialized
        }
        return lifecycle_.fire(LifecycleTrigger::kInitCompleted);
    }

    /// Full guest login flow (Ready/SignedOut → Authenticating → PlayerReady).
    RequestOutcome guest_login(const GuestRequest& request) {
        return auth_flow([this, &request] { return identity_->guest(request); });
    }

    /// Full email + password login flow.
    RequestOutcome login(const CredentialsRequest& request) {
        return auth_flow([this, &request] { return identity_->login(request); });
    }

    /// Full email + password register-and-login flow.
    RequestOutcome register_account(const CredentialsRequest& request) {
        return auth_flow([this, &request] { return identity_->register_account(request); });
    }

    /// Full third-party credential exchange flow (v1.1 oauth.md; the login-family orchestration is the same as login/guest).
    RequestOutcome oauth_exchange(const OAuthExchangeRequest& request) {
        return auth_flow([this, &request] { return identity_->oauth_exchange(request); });
    }

private:
    TokenStore* store() { return external_store_ != nullptr ? external_store_ : owned_store_.get(); }

    /// Non-blank check (all whitespace characters are < 0x21, so no escape sequences are needed).
    static bool non_blank(const std::string& s) {
        for (const char c : s) {
            if (c > ' ') {
                return true;
            }
        }
        return false;
    }

    // Auth state flow (isomorphic to unity LoginAsync): guarded — may only start from Ready/SignedOut;
    // AuthFailed rolls back only while still Authenticating (a failure after success cannot exist).
    RequestOutcome auth_flow(const std::function<RequestOutcome()>& send) {
        const LifecycleState state = lifecycle_.current();
        if (state != LifecycleState::kReady && state != LifecycleState::kSignedOut) {
            RequestOutcome out;
            out.error = CourierApiError::make("COMMON_INVALID_ARGUMENT",
                std::string("login requires state Ready/SignedOut, current: ") +
                    lifecycle_state_name(state),
                400, false);
            return out;
        }
        lifecycle_.fire(LifecycleTrigger::kAuthStarted);
        RequestOutcome out = send();
        if (out.ok) {
            lifecycle_.fire(LifecycleTrigger::kAuthSucceeded);
            lifecycle_.fire(LifecycleTrigger::kEnterPlayerReady);
            return out;
        }
        if (lifecycle_.current() == LifecycleState::kAuthenticating) {
            lifecycle_.fire(LifecycleTrigger::kAuthFailed);
        }
        return out;
    }

    CourierConfig config_;
    TokenStore* external_store_;
    std::unique_ptr<MemoryTokenStore> owned_store_;
    LifecycleMachine lifecycle_;
    std::unique_ptr<ApiClient> api_;
    SessionService session_;
    std::unique_ptr<IdentityService> identity_;
};

}  // namespace courier

#endif  // COURIER_CORE_COURIER_CLIENT_HPP
