// L2 Core: lifecycle state machine (architecture.md "SDK Lifecycle State Machine"; event surface contract
// events.md Frozen v1). The state machine is platform-agnostic: platform differences (foreground/background/process signals)
// are injected as Triggers by the L3 Adapter (isomorphic to cocos lifecycle.ts / unity Lifecycle.cs).
//
//   Uninitialized → Initializing → Ready → Authenticating → Authenticated → PlayerReady
//                                    ▲                        │              │
//                                    │        ┌───────────────┘              │
//                                    │        ▼                              ▼
//                                    └── SignedOut                Suspended ⇄ Resuming
//
// UE has no exception contract: fire/try_fire both return bool; an illegal transition returns false and leaves the state unchanged
// (business flows use fire and judge the return; platform signals use try_fire for an idempotent no-op veto).
#ifndef COURIER_CORE_LIFECYCLE_HPP
#define COURIER_CORE_LIFECYCLE_HPP

#include <cstdint>
#include <functional>
#include <map>
#include <string>
#include <utility>
#include <vector>

namespace courier {

enum class LifecycleState {
    kUninitialized,
    kInitializing,
    kReady,
    kAuthenticating,
    kAuthenticated,
    kPlayerReady,
    kSuspended,
    kResuming,
    kSignedOut,
};

/// State machine triggers (the unified entry point for platform signals and business actions).
enum class LifecycleTrigger {
    kInitStarted,
    kInitCompleted,
    kAuthStarted,
    kAuthSucceeded,
    kAuthFailed,
    kEnterPlayerReady,
    kSignedOut,
    kSuspended,
    kResumeStarted,
    kResumeCompleted,
};

/// Contract lifecycle events (events.md "Lifecycle Events" #5; token_expired is raised by
/// SessionService when an automatic refresh starts).
struct LifecycleEvent {
    std::string type;
    LifecycleState from;
    LifecycleState to;
};

inline const char* lifecycle_state_name(LifecycleState s) {
    switch (s) {
        case LifecycleState::kUninitialized: return "Uninitialized";
        case LifecycleState::kInitializing: return "Initializing";
        case LifecycleState::kReady: return "Ready";
        case LifecycleState::kAuthenticating: return "Authenticating";
        case LifecycleState::kAuthenticated: return "Authenticated";
        case LifecycleState::kPlayerReady: return "PlayerReady";
        case LifecycleState::kSuspended: return "Suspended";
        case LifecycleState::kResuming: return "Resuming";
        case LifecycleState::kSignedOut: return "SignedOut";
    }
    return "?";
}

inline const char* lifecycle_trigger_name(LifecycleTrigger t) {
    switch (t) {
        case LifecycleTrigger::kInitStarted: return "InitStarted";
        case LifecycleTrigger::kInitCompleted: return "InitCompleted";
        case LifecycleTrigger::kAuthStarted: return "AuthStarted";
        case LifecycleTrigger::kAuthSucceeded: return "AuthSucceeded";
        case LifecycleTrigger::kAuthFailed: return "AuthFailed";
        case LifecycleTrigger::kEnterPlayerReady: return "EnterPlayerReady";
        case LifecycleTrigger::kSignedOut: return "SignedOut";
        case LifecycleTrigger::kSuspended: return "Suspended";
        case LifecycleTrigger::kResumeStarted: return "ResumeStarted";
        case LifecycleTrigger::kResumeCompleted: return "ResumeCompleted";
    }
    return "?";
}

/// Legal transition table (the full table from the architecture.md state diagram; anything off the table is illegal).
/// Resuming → kResumeCompleted is special-cased: it returns to the stable state held before Suspended (see LifecycleMachine).
inline bool lifecycle_transition(LifecycleState from, LifecycleTrigger trigger,
                                 LifecycleState& to) {
    switch (from) {
        case LifecycleState::kUninitialized:
            if (trigger == LifecycleTrigger::kInitStarted) { to = LifecycleState::kInitializing; return true; }
            return false;
        case LifecycleState::kInitializing:
            if (trigger == LifecycleTrigger::kInitCompleted) { to = LifecycleState::kReady; return true; }
            return false;
        case LifecycleState::kReady:
            if (trigger == LifecycleTrigger::kAuthStarted) { to = LifecycleState::kAuthenticating; return true; }
            return false;
        case LifecycleState::kAuthenticating:
            if (trigger == LifecycleTrigger::kAuthSucceeded) { to = LifecycleState::kAuthenticated; return true; }
            if (trigger == LifecycleTrigger::kAuthFailed) { to = LifecycleState::kReady; return true; }
            return false;
        case LifecycleState::kAuthenticated:
            if (trigger == LifecycleTrigger::kEnterPlayerReady) { to = LifecycleState::kPlayerReady; return true; }
            if (trigger == LifecycleTrigger::kSignedOut) { to = LifecycleState::kSignedOut; return true; }
            if (trigger == LifecycleTrigger::kSuspended) { to = LifecycleState::kSuspended; return true; }
            return false;
        case LifecycleState::kPlayerReady:
            if (trigger == LifecycleTrigger::kSignedOut) { to = LifecycleState::kSignedOut; return true; }
            if (trigger == LifecycleTrigger::kSuspended) { to = LifecycleState::kSuspended; return true; }
            return false;
        case LifecycleState::kSuspended:
            if (trigger == LifecycleTrigger::kResumeStarted) { to = LifecycleState::kResuming; return true; }
            return false;
        case LifecycleState::kResuming:
            return false;  // kResumeCompleted is special-cased (returns to the stable state held before Suspended)
        case LifecycleState::kSignedOut:
            if (trigger == LifecycleTrigger::kAuthStarted) { to = LifecycleState::kAuthenticating; return true; }
            return false;
    }
    return false;
}

/// Maps a state-machine trigger to a contract event type; non-contract triggers return nullptr (not emitted externally).
inline const char* lifecycle_event_of(LifecycleTrigger trigger) {
    switch (trigger) {
        case LifecycleTrigger::kInitCompleted: return "lifecycle.initialized";  // Init completed, entering Ready
        case LifecycleTrigger::kSignedOut: return "lifecycle.signed_out";       // logout / kicked out
        case LifecycleTrigger::kSuspended: return "lifecycle.suspended";        // backgrounded / network lost
        case LifecycleTrigger::kResumeCompleted: return "lifecycle.resumed";    // resumed, usable again
        default: return nullptr;  // AuthStarted/Succeeded/Failed/EnterPlayerReady are not contract events
    }
}

/// Lifecycle state machine: strict table; an illegal transition returns false and leaves the state unchanged (business flows use fire / platform signals use try_fire).
class LifecycleMachine {
public:
    using Listener = std::function<void(const LifecycleEvent&)>;

    LifecycleState current() const { return state_; }

    /// Subscribe to contract lifecycle events; returns a subscription id (remove_listener unsubscribes).
    int add_listener(Listener listener) {
        const int id = next_listener_id_++;
        listeners_.emplace_back(id, std::move(listener));
        return id;
    }

    void remove_listener(int id) {
        for (std::size_t i = 0; i < listeners_.size(); i++) {
            if (listeners_[i].first == id) {
                listeners_.erase(listeners_.begin() + static_cast<std::ptrdiff_t>(i));
                return;
            }
        }
    }

    /// Advance the state machine; on success the corresponding contract event is emitted. For business flows (failure = programming error, judge the return).
    bool fire(LifecycleTrigger trigger) { return try_fire(trigger); }

    /// Non-throwing variant: an illegal transition returns false and leaves the state unchanged (used by the Adapter for idempotent platform signals).
    bool try_fire(LifecycleTrigger trigger) {
        LifecycleState target = state_;
        if (state_ == LifecycleState::kResuming && trigger == LifecycleTrigger::kResumeCompleted) {
            transition(trigger, pre_suspend_);
            return true;
        }
        if (!lifecycle_transition(state_, trigger, target)) {
            return false;
        }
        transition(trigger, target);
        return true;
    }

    /// Account-switch detection: a new account different from the last one → account_switched (called by SessionService).
    /// The first login is not a switch; re-login on the same account is not a switch.
    bool report_account_id(const std::string& account_id) {
        const bool switched = !last_account_id_.empty() && !account_id.empty() &&
                              last_account_id_ != account_id;
        if (!account_id.empty()) {
            last_account_id_ = account_id;
        }
        if (switched) {
            emit("lifecycle.account_switched");
        }
        return switched;
    }

    /// Access token expired, an automatic refresh starts (called by SessionService); state unchanged.
    void raise_token_expired() { emit("lifecycle.token_expired"); }

private:
    void transition(LifecycleTrigger trigger, LifecycleState target) {
        if (target == LifecycleState::kSuspended) {
            pre_suspend_ = state_;
        }
        const LifecycleState from = state_;
        state_ = target;
        if (const char* type = lifecycle_event_of(trigger); type != nullptr) {
            dispatch(LifecycleEvent{type, from, target});
        }
    }

    void emit(const char* type) { dispatch(LifecycleEvent{type, state_, state_}); }

    void dispatch(const LifecycleEvent& event) {
        // Snapshot dispatch: adding/removing subscriptions inside a listener does not affect this round.
        const std::vector<std::pair<int, Listener>> snapshot = listeners_;
        for (const auto& kv : snapshot) {
            kv.second(event);
        }
    }

    LifecycleState state_ = LifecycleState::kUninitialized;
    LifecycleState pre_suspend_ = LifecycleState::kUninitialized;  // stable state held before Suspended
    std::string last_account_id_;                                  // account-switch detection
    std::vector<std::pair<int, Listener>> listeners_;
    int next_listener_id_ = 1;
};

}  // namespace courier

#endif  // COURIER_CORE_LIFECYCLE_HPP
