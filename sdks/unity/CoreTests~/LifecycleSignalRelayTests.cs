// Batch 81: foreground/background signal normalization (LifecycleSignalRelay) unit tests - the MonoBehaviour only forwards engine callbacks;
// idempotent dedupe, paired resume, suspend retention on rejection, and the unbound no-op all live in this piece (engine-agnostic), so pure dotnet can cover it.
// Cases align one-to-one with godot tests/test_adapter.gd (isomorphic to the cocos lifecycle) to guarantee the same cross-engine lifecycle semantics.
using System;
using System.Collections.Generic;
using Courier.Adapter;
using Courier.Core;
using Xunit;

namespace Courier.CoreTests
{
    public class LifecycleSignalRelayTests
    {
        sealed class Recorder
        {
            public readonly List<LifecycleEvent> Events = new List<LifecycleEvent>();
            public Recorder(LifecycleMachine m)
            {
                m.EventRaised += e => Events.Add(e);
            }
            public List<string> Types
            {
                get { return Events.ConvertAll(e => e.Type); }
            }
            public int CountOf(string type)
            {
                int n = 0;
                foreach (var e in Events)
                {
                    if (e.Type == type) n++;
                }
                return n;
            }
        }

        static LifecycleMachine MachineAt(string state)
        {
            var m = new LifecycleMachine();
            if (state == "Uninitialized") return m;
            m.Fire(LifecycleTrigger.InitStarted);
            m.Fire(LifecycleTrigger.InitCompleted);
            m.Fire(LifecycleTrigger.AuthStarted);
            m.Fire(LifecycleTrigger.AuthSucceeded);
            if (state == "Authenticated") return m;
            m.Fire(LifecycleTrigger.EnterPlayerReady);
            return m;
        }

        [Fact]
        public void SuspendResume_FromPlayerReady_RestoresAndEmitsContractEvents()
        {
            var m = MachineAt("PlayerReady");
            var rec = new Recorder(m);
            var relay = new LifecycleSignalRelay();
            relay.Bind(m);

            Assert.True(relay.Suspend());
            Assert.Equal(LifecycleState.Suspended, m.State);
            Assert.True(relay.Suspended);

            Assert.True(relay.Resume());
            Assert.Equal(LifecycleState.PlayerReady, m.State);  // restored to the pre-suspend state
            Assert.False(relay.Suspended);
            Assert.Equal(new[] { "lifecycle.suspended", "lifecycle.resumed" }, rec.Types);
        }

        [Fact]
        public void SuspendResume_FromAuthenticated_ReturnsAuthenticated()
        {
            // If the pre-suspend state was Authenticated, resume returns to Authenticated, not always PlayerReady.
            var m = MachineAt("Authenticated");
            var relay = new LifecycleSignalRelay();
            relay.Bind(m);

            Assert.True(relay.Suspend());
            Assert.Equal(LifecycleState.Suspended, m.State);
            Assert.True(relay.Resume());
            Assert.Equal(LifecycleState.Authenticated, m.State);
        }

        [Fact]
        public void PairedSignals_AreDeduplicated()
        {
            // Mobile pause and desktop focus fire in pairs: duplicate signals must not re-enter the state machine.
            var m = MachineAt("PlayerReady");
            var rec = new Recorder(m);
            var relay = new LifecycleSignalRelay();
            relay.Bind(m);

            Assert.True(relay.Suspend());
            for (int i = 0; i < 4; i++)
            {
                Assert.False(relay.Suspend());  // the first signal already suspended; the rest are no-ops
            }
            Assert.Equal(LifecycleState.Suspended, m.State);
            Assert.Equal(1, rec.CountOf("lifecycle.suspended"));

            Assert.True(relay.Resume());
            for (int i = 0; i < 4; i++)
            {
                Assert.False(relay.Resume());
            }
            Assert.Equal(LifecycleState.PlayerReady, m.State);
            Assert.Equal(1, rec.CountOf("lifecycle.resumed"));
        }

        [Fact]
        public void Resume_WithoutSuspend_IsNoOp()
        {
            // Returning to the foreground right at startup (focus arrives first): must not fire any resume event.
            var m = MachineAt("PlayerReady");
            var rec = new Recorder(m);
            var relay = new LifecycleSignalRelay();
            relay.Bind(m);

            Assert.False(relay.Resume());
            Assert.Equal(LifecycleState.PlayerReady, m.State);
            Assert.Empty(rec.Events);
        }

        [Fact]
        public void Unbound_IsNoOp_NoThrow()
        {
            // Not Bound: the platform message handler must not crash (safety face for a MonoBehaviour receiving signals before Bind).
            var relay = new LifecycleSignalRelay();
            Assert.False(relay.Suspend());
            Assert.False(relay.Resume());
            Assert.False(relay.Suspended);
        }

        [Fact]
        public void RejectedTransition_KeepsBaseline_SuspendAppliesLater()
        {
            // Hidden startup: when the state machine is not ready the transition is rejected -> the state stays put, no baseline is recorded, and a later signal can suspend then.
            var m = MachineAt("Uninitialized");
            var rec = new Recorder(m);
            var relay = new LifecycleSignalRelay();
            relay.Bind(m);

            Assert.False(relay.Suspend());
            Assert.Equal(LifecycleState.Uninitialized, m.State);
            Assert.False(relay.Suspended);
            Assert.Empty(rec.Events);

            m.Fire(LifecycleTrigger.InitStarted);
            m.Fire(LifecycleTrigger.InitCompleted);
            m.Fire(LifecycleTrigger.AuthStarted);
            m.Fire(LifecycleTrigger.AuthSucceeded);
            m.Fire(LifecycleTrigger.EnterPlayerReady);

            Assert.True(relay.Suspend());
            Assert.Equal(LifecycleState.Suspended, m.State);
            Assert.Equal(1, rec.CountOf("lifecycle.suspended"));
        }

        [Fact]
        public void Rebind_ResetsDedupeBaseline()
        {
            // Rebinding to a new machine: the old machine's suspend marker must not keep the new machine from ever receiving background signals (otherwise the new machine would never suspend).
            var oldMachine = MachineAt("PlayerReady");
            var relay = new LifecycleSignalRelay();
            relay.Bind(oldMachine);
            Assert.True(relay.Suspend());

            var fresh = MachineAt("PlayerReady");
            var rec = new Recorder(fresh);
            relay.Bind(fresh);
            Assert.False(relay.Suspended);

            Assert.True(relay.Suspend());
            Assert.Equal(LifecycleState.Suspended, fresh.State);
            Assert.Equal(1, rec.CountOf("lifecycle.suspended"));
        }

        [Fact]
        public void SignedOutMachine_SuspendRejected_NoStuckBaseline()
        {
            // SignedOut cannot suspend (SignedOut -> Suspended is invalid) -> a rejection does not suspend; a retry is still rejected without crashing.
            var m = MachineAt("PlayerReady");
            m.Fire(LifecycleTrigger.SignedOut);
            var relay = new LifecycleSignalRelay();
            relay.Bind(m);

            Assert.False(relay.Suspend());
            Assert.False(relay.Suspend());
            Assert.Equal(LifecycleState.SignedOut, m.State);

            // After logging in again, suspend works normally (no residual baseline).
            m.Fire(LifecycleTrigger.AuthStarted);
            m.Fire(LifecycleTrigger.AuthSucceeded);
            m.Fire(LifecycleTrigger.EnterPlayerReady);
            Assert.True(relay.Suspend());
            Assert.Equal(LifecycleState.Suspended, m.State);
        }
    }
}