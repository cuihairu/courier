// Batch 4 acceptance: lifecycle state machine all-event unit tests (full valid transition table + invalid transitions + contract event surface).
using System;
using System.Collections.Generic;
using Courier.Core;
using Xunit;

namespace Courier.CoreTests
{
    public class LifecycleMachineTests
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
        }

        static LifecycleMachine MachineAt(string state)
        {
            var m = new LifecycleMachine();
            if (state == "Uninitialized") return m;
            m.Fire(LifecycleTrigger.InitStarted);
            if (state == "Initializing") return m;
            m.Fire(LifecycleTrigger.InitCompleted);
            if (state == "Ready") return m;
            m.Fire(LifecycleTrigger.AuthStarted);
            if (state == "Authenticating") return m;
            m.Fire(LifecycleTrigger.AuthSucceeded);
            if (state == "Authenticated") return m;
            m.Fire(LifecycleTrigger.EnterPlayerReady);
            if (state == "PlayerReady") return m;
            if (state == "SignedOut")
            {
                m.Fire(LifecycleTrigger.SignedOut);  // sign out directly from PlayerReady
                return m;
            }
            m.Fire(LifecycleTrigger.Suspended);
            if (state == "Suspended") return m;
            m.Fire(LifecycleTrigger.ResumeStarted);
            if (state == "Resuming") return m;
            throw new ArgumentException("未知构造态: " + state);
        }

        public static IEnumerable<object[]> FullTransitionTable()
        {
            // (start state, trigger, expected state) - the full table from the architecture.md state diagram.
            yield return new object[] { "Uninitialized", LifecycleTrigger.InitStarted, "Initializing" };
            yield return new object[] { "Initializing", LifecycleTrigger.InitCompleted, "Ready" };
            yield return new object[] { "Ready", LifecycleTrigger.AuthStarted, "Authenticating" };
            yield return new object[] { "Authenticating", LifecycleTrigger.AuthSucceeded, "Authenticated" };
            yield return new object[] { "Authenticating", LifecycleTrigger.AuthFailed, "Ready" };
            yield return new object[] { "Authenticated", LifecycleTrigger.EnterPlayerReady, "PlayerReady" };
            yield return new object[] { "Authenticated", LifecycleTrigger.SignedOut, "SignedOut" };
            yield return new object[] { "Authenticated", LifecycleTrigger.Suspended, "Suspended" };
            yield return new object[] { "PlayerReady", LifecycleTrigger.SignedOut, "SignedOut" };
            yield return new object[] { "PlayerReady", LifecycleTrigger.Suspended, "Suspended" };
            yield return new object[] { "Suspended", LifecycleTrigger.ResumeStarted, "Resuming" };
            yield return new object[] { "Resuming", LifecycleTrigger.ResumeCompleted, "PlayerReady" };
            yield return new object[] { "SignedOut", LifecycleTrigger.AuthStarted, "Authenticating" };
        }

        [Theory]
        [MemberData(nameof(FullTransitionTable))]
        public void FullTable_ValidTransitions(string from, LifecycleTrigger trigger, string to)
        {
            var m = MachineAt(from);
            m.Fire(trigger);
            Assert.Equal(to, m.State.ToString());
        }

        [Fact]
        public void Resume_ReturnsToPreSuspendState()
        {
            // Suspend from Authenticated -> resume returns to Authenticated (not PlayerReady).
            var m = MachineAt("Authenticated");
            m.Fire(LifecycleTrigger.Suspended);
            m.Fire(LifecycleTrigger.ResumeStarted);
            m.Fire(LifecycleTrigger.ResumeCompleted);
            Assert.Equal(LifecycleState.Authenticated, m.State);
        }

        [Theory]
        [InlineData("Ready", LifecycleTrigger.Suspended)]        // unauthenticated has no suspend semantics
        [InlineData("Uninitialized", LifecycleTrigger.AuthStarted)]
        [InlineData("Uninitialized", LifecycleTrigger.InitCompleted)]
        [InlineData("Ready", LifecycleTrigger.EnterPlayerReady)] // must authenticate first
        [InlineData("PlayerReady", LifecycleTrigger.AuthStarted)]
        [InlineData("PlayerReady", LifecycleTrigger.InitCompleted)]
        [InlineData("SignedOut", LifecycleTrigger.Suspended)]
        [InlineData("Authenticating", LifecycleTrigger.SignedOut)]
        public void InvalidTransition_Throws(string from, LifecycleTrigger trigger)
        {
            var m = MachineAt(from);
            Assert.Throws<InvalidOperationException>(() => m.Fire(trigger));
            Assert.Equal(from, m.State.ToString());  // an invalid trigger must not corrupt the state
        }

        [Fact]
        public void ContractEvents_EmittedForInitSuspendResumeSignOut()
        {
            var m = MachineAt("Uninitialized");
            var rec = new Recorder(m);
            m.Fire(LifecycleTrigger.InitStarted);
            m.Fire(LifecycleTrigger.InitCompleted);
            m.Fire(LifecycleTrigger.AuthStarted);
            m.Fire(LifecycleTrigger.AuthSucceeded);
            m.Fire(LifecycleTrigger.EnterPlayerReady);
            m.Fire(LifecycleTrigger.Suspended);
            m.Fire(LifecycleTrigger.ResumeStarted);
            m.Fire(LifecycleTrigger.ResumeCompleted);
            m.Fire(LifecycleTrigger.SignedOut);
            // Contract events.md: AuthStarted/Succeeded/EnterPlayerReady are not contract lifecycle events.
            Assert.Equal(new[]
            {
                "lifecycle.initialized", "lifecycle.suspended", "lifecycle.resumed", "lifecycle.signed_out"
            }, rec.Types);
        }

        [Fact]
        public void TokenExpired_EventWithoutStateChange()
        {
            var m = MachineAt("PlayerReady");
            var rec = new Recorder(m);
            m.RaiseTokenExpired();
            Assert.Equal(new[] { "lifecycle.token_expired" }, rec.Types);
            Assert.Equal(LifecycleState.PlayerReady, m.State);
        }

        [Fact]
        public void AccountSwitched_FirstLoginNoEvent_ThenSwitchDetected()
        {
            var m = MachineAt("Uninitialized");
            var rec = new Recorder(m);
            Assert.False(m.ReportAccountId("acc_A"));   // the first login is not a switch
            Assert.Empty(rec.Types);
            Assert.True(m.ReportAccountId("acc_B"));    // account switch
            Assert.Equal(new[] { "lifecycle.account_switched" }, rec.Types);
            Assert.False(m.ReportAccountId("acc_B"));   // re-login on the same account is not a switch
        }

        // --- TryFire (batch 5: idempotent Adapter platform signals; invalid transitions do not throw) ---

        [Fact]
        public void TryFire_ValidTransition_MatchesFire()
        {
            var m = MachineAt("PlayerReady");
            Assert.True(m.TryFire(LifecycleTrigger.Suspended));
            Assert.Equal(LifecycleState.Suspended, m.State);
            Assert.True(m.TryFire(LifecycleTrigger.ResumeStarted));
            Assert.True(m.TryFire(LifecycleTrigger.ResumeCompleted));
            Assert.Equal(LifecycleState.PlayerReady, m.State);   // back to the pre-suspend state
        }

        [Fact]
        public void TryFire_InvalidTransition_ReturnsFalse_StateUnchanged_NoEvent()
        {
            var m = MachineAt("PlayerReady");
            var rec = new Recorder(m);
            Assert.False(m.TryFire(LifecycleTrigger.AuthStarted));   // PlayerReady cannot log in again
            Assert.False(m.TryFire(LifecycleTrigger.ResumeStarted)); // cannot resume when not suspended
            Assert.Equal(LifecycleState.PlayerReady, m.State);
            Assert.Empty(rec.Types);
        }

        [Fact]
        public void Fire_InvalidTransition_StillThrows_AfterTryFireRefactor()
        {
            var m = MachineAt("PlayerReady");
            Assert.Throws<InvalidOperationException>(() => m.Fire(LifecycleTrigger.AuthStarted));
            Assert.Equal(LifecycleState.PlayerReady, m.State);
        }
    }
}
