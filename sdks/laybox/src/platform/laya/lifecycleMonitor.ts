// L3 platform adaptation (Layabox): foreground/background + network-loss signals -> state machine events (isomorphic to the
// unity ApplicationLifecycleMonitor). resume restores the pre-suspend state (the transition table belongs to L2); the two signal paths (visibility and network change) fire
// in pairs and are deduplicated idempotently here; illegal transitions go through
// tryFire and do not throw (platform message handlers must never crash).
import { LifecycleMachine, LifecycleTrigger } from "../../core/lifecycle.ts";
import type { LayaboxAppHooks } from "./layaApi.ts";

export class LayaboxLifecycleMonitor {
  private readonly lifecycle: LifecycleMachine;
  private suspended = false;

  constructor(lifecycle: LifecycleMachine) {
    this.lifecycle = lifecycle;
  }

  /** Registers platform signals (binding right after the client's init is recommended). */
  bind(hooks: LayaboxAppHooks): void {
    hooks.onVisibilityChange((visible) => {
      if (visible) {
        this.resume();
      } else {
        this.suspend();
      }
    });
    hooks.onNetworkStatusChange((isConnected) => {
      if (isConnected) {
        this.resume();
      } else {
        this.suspend();
      }
    });
  }

  private suspend(): void {
    if (this.suspended) {
      return;
    }
    if (this.lifecycle.tryFire(LifecycleTrigger.Suspended)) {
      this.suspended = true;
    }
  }

  private resume(): void {
    if (!this.suspended) {
      return;
    }
    if (this.lifecycle.tryFire(LifecycleTrigger.ResumeStarted) &&
      this.lifecycle.tryFire(LifecycleTrigger.ResumeCompleted)) {
      this.suspended = false;
    }
  }
}
