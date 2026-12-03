// L3 Adapter: foreground/background signals → state machine events (layers.md L3 "Lifecycle").
// architecture.md: Suspended⇄Resuming; resume restores the pre-suspension state (transition table lives in L2).
// Mobile OnApplicationPause and desktop OnApplicationFocus fire in pairs; normalization and idempotent
// dedup live in the engine-agnostic LifecycleSignalRelay (this class only forwards engine callbacks), so its logic is unit-testable in pure dotnet.
using Courier.Core;
using UnityEngine;

namespace Courier.Adapter
{
    /// <summary>Attach to a persistent scene object (DontDestroyOnLoad recommended); Bind passes in the client state machine.</summary>
    public sealed class ApplicationLifecycleMonitor : MonoBehaviour
    {
        readonly LifecycleSignalRelay _relay = new LifecycleSignalRelay();

        public void Bind(LifecycleMachine lifecycle)
        {
            _relay.Bind(lifecycle);
        }

        void OnApplicationPause(bool paused)
        {
            if (paused)
            {
                _relay.Suspend();
            }
            else
            {
                _relay.Resume();
            }
        }

        void OnApplicationFocus(bool focused)
        {
            if (focused)
            {
                _relay.Resume();
            }
            else
            {
                _relay.Suspend();
            }
        }
    }
}