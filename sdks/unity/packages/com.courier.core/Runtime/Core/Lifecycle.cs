// L2 Core: lifecycle state machine (architecture.md "SDK Lifecycle State Machine"; event surface per contract events.md Frozen v1).
// The state machine is platform agnostic: platform differences (foreground/background, process signals) are injected by the L3 Adapter as Triggers.
//
//   Uninitialized → Initializing → Ready → Authenticating → Authenticated → PlayerReady
//                                    ▲                        │              │
//                                    │        ┌───────────────┘              │
//                                    │        ▼                              ▼
//                                    └── SignedOut                Suspended ⇄ Resuming
using System;
using System.Collections.Generic;

namespace Courier.Core
{
    public enum LifecycleState
    {
        Uninitialized,
        Initializing,
        Ready,
        Authenticating,
        Authenticated,
        PlayerReady,
        Suspended,
        Resuming,
        SignedOut
    }

    /// <summary>State machine triggers (the single entry point for platform signals and business actions).</summary>
    public enum LifecycleTrigger
    {
        InitStarted,
        InitCompleted,
        AuthStarted,
        AuthSucceeded,
        AuthFailed,
        EnterPlayerReady,
        SignedOut,
        Suspended,
        ResumeStarted,
        ResumeCompleted
    }

    /// <summary>Outbound lifecycle event (five of the six types under events.md "Lifecycle Events";
    /// token_expired is emitted by SessionService when the automatic refresh starts).</summary>
    public sealed class LifecycleEvent
    {
        public string Type { get; }
        public LifecycleState From { get; }
        public LifecycleState To { get; }

        public LifecycleEvent(string type, LifecycleState from, LifecycleState to)
        {
            Type = type;
            From = from;
            To = to;
        }
    }

    /// <summary>Lifecycle state machine: invalid triggers throw InvalidOperationException (strict table, full-event unit test coverage).</summary>
    public sealed class LifecycleMachine
    {
        static readonly Dictionary<long, LifecycleState> Transitions = BuildTransitions();

        LifecycleState _state = LifecycleState.Uninitialized;
        LifecycleState _preSuspend;  // stable state before Suspended; ResumeCompleted returns to that state
        string _lastAccountId;       // account switching detection (contract events.md lifecycle.account_switched)

        public LifecycleState State { get { return _state; } }

        /// <summary>Contract lifecycle events (lifecycle.*). SessionService appends token_expired.</summary>
        public event Action<LifecycleEvent> EventRaised;

        static Dictionary<long, LifecycleState> BuildTransitions()
        {
            var t = new Dictionary<long, LifecycleState>();
            Action<LifecycleState, LifecycleTrigger, LifecycleState> add = (s, trg, to) =>
                t[(long)s * 100 + (long)trg] = to;
            add(LifecycleState.Uninitialized, LifecycleTrigger.InitStarted, LifecycleState.Initializing);
            add(LifecycleState.Initializing, LifecycleTrigger.InitCompleted, LifecycleState.Ready);
            add(LifecycleState.Ready, LifecycleTrigger.AuthStarted, LifecycleState.Authenticating);
            add(LifecycleState.Authenticating, LifecycleTrigger.AuthSucceeded, LifecycleState.Authenticated);
            add(LifecycleState.Authenticating, LifecycleTrigger.AuthFailed, LifecycleState.Ready);
            add(LifecycleState.Authenticated, LifecycleTrigger.EnterPlayerReady, LifecycleState.PlayerReady);
            add(LifecycleState.Authenticated, LifecycleTrigger.SignedOut, LifecycleState.SignedOut);
            add(LifecycleState.Authenticated, LifecycleTrigger.Suspended, LifecycleState.Suspended);
            add(LifecycleState.PlayerReady, LifecycleTrigger.SignedOut, LifecycleState.SignedOut);
            add(LifecycleState.PlayerReady, LifecycleTrigger.Suspended, LifecycleState.Suspended);
            add(LifecycleState.Suspended, LifecycleTrigger.ResumeStarted, LifecycleState.Resuming);
            // Resuming → the stable state before suspension: dispatched by _preSuspend inside Trigger
            add(LifecycleState.SignedOut, LifecycleTrigger.AuthStarted, LifecycleState.Authenticating);
            return t;
        }

        /// <summary>Advances the state machine; emits the corresponding contract event on success. Throws on an invalid transition.</summary>
        public LifecycleState Fire(LifecycleTrigger trigger)
        {
            if (!TryFire(trigger))
            {
                throw new InvalidOperationException(
                    "invalid lifecycle transition: " + _state + " --" + trigger + "--> ?");
            }
            return _state;
        }

        /// <summary>Non-throwing variant: an invalid transition returns false and leaves the state unchanged (Adapter idempotent platform-signal use).</summary>
        public bool TryFire(LifecycleTrigger trigger)
        {
            if (_state == LifecycleState.Resuming && trigger == LifecycleTrigger.ResumeCompleted)
            {
                Transition(trigger, _preSuspend, EventOf(trigger, _preSuspend));
                return true;
            }

            long key = (long)_state * 100 + (long)trigger;
            LifecycleState target;
            if (!Transitions.TryGetValue(key, out target))
            {
                return false;
            }
            Transition(trigger, target, EventOf(trigger, target));
            return true;
        }

        LifecycleState Transition(LifecycleTrigger trigger, LifecycleState target, string eventType)
        {
            if (target == LifecycleState.Suspended)
            {
                _preSuspend = _state;
            }
            var from = _state;
            _state = target;
            if (eventType != null && EventRaised != null)
            {
                EventRaised(new LifecycleEvent(eventType, from, target));
            }
            return _state;
        }

        /// <summary>State machine trigger → contract event type mapping; non-contract triggers return null (not emitted outward).</summary>
        static string EventOf(LifecycleTrigger trigger, LifecycleState to)
        {
            switch (trigger)
            {
                case LifecycleTrigger.InitCompleted:
                    return "lifecycle.initialized";      // init completed, entering Ready
                case LifecycleTrigger.SignedOut:
                    return "lifecycle.signed_out";       // signed out or kicked (unauthenticated)
                case LifecycleTrigger.Suspended:
                    return "lifecycle.suspended";        // moved to background / network lost
                case LifecycleTrigger.ResumeCompleted:
                    return "lifecycle.resumed";          // resumed, available again
                default:
                    return null;
            }
        }

        /// <summary>Account switching detection: a new account different from the last one → account_switched (called by SessionService).</summary>
        public bool ReportAccountId(string accountId)
        {
            var switched = _lastAccountId != null && accountId != null && _lastAccountId != accountId;
            _lastAccountId = accountId ?? _lastAccountId;
            if (switched && EventRaised != null)
            {
                EventRaised(new LifecycleEvent("lifecycle.account_switched", _state, _state));
            }
            return switched;
        }

        /// <summary>Access token expired, automatic refresh starting (called by SessionService).</summary>
        public void RaiseTokenExpired()
        {
            if (EventRaised != null)
            {
                EventRaised(new LifecycleEvent("lifecycle.token_expired", _state, _state));
            }
        }
    }
}
