// L3 Adapter: normalization of foreground/background signals → state machine events (engine-agnostic part).
// ApplicationLifecycleMonitor (MonoBehaviour) only forwards engine callbacks; all normalization lives in this piece,
// so it is covered from a pure dotnet project (CoreTests~/LifecycleSignalRelayTests.cs);
// isomorphic to godot src/platform/lifecycleMonitor.gd and cocos lifecycleMonitor.
// Semantics: mobile OnApplicationPause and desktop OnApplicationFocus fire in pairs → idempotent dedup;
// resume fires the pair ResumeStarted+ResumeCompleted (transition table lives in L2); a rejected transition keeps the baseline unchanged,
// so the next signal retries (a hidden launch does not lose the suspension); illegal transitions go through TryFire (no throw, platform message handlers must not crash);
// everything is a no-op when unbound (the safety surface for signals arriving before Bind).
using Courier.Core;

namespace Courier.Adapter
{
    /// <summary>Foreground/background signal normalizer: dedup + paired transitions; zero engine API dependency (packcheck accepts per file).</summary>
    public sealed class LifecycleSignalRelay
    {
        LifecycleMachine _lifecycle;
        bool _suspended;

        /// <summary>Dedup baseline: whether already suspended (kept at its old value when a transition is rejected, so the next signal retries).</summary>
        public bool Suspended
        {
            get { return _suspended; }
        }

        /// <summary>Bind the state machine; rebinding resets the dedup baseline (the new state machine has no prior suspension history).</summary>
        public void Bind(LifecycleMachine lifecycle)
        {
            _lifecycle = lifecycle;
            _suspended = false;
        }

        /// <summary>Switch to background: a no-op when already suspended or unbound; returns whether it really suspended.</summary>
        public bool Suspend()
        {
            if (_suspended || _lifecycle == null)
            {
                return false;
            }
            if (!_lifecycle.TryFire(LifecycleTrigger.Suspended))
            {
                return false;
            }
            _suspended = true;
            return true;
        }

        /// <summary>Return to foreground: a no-op when not suspended or unbound; fires the resume pair and returns whether it really resumed.</summary>
        public bool Resume()
        {
            if (!_suspended || _lifecycle == null)
            {
                return false;
            }
            if (!_lifecycle.TryFire(LifecycleTrigger.ResumeStarted) ||
                !_lifecycle.TryFire(LifecycleTrigger.ResumeCompleted))
            {
                return false;
            }
            _suspended = false;
            return true;
        }
    }
}