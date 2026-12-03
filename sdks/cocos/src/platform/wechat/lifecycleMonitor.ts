// L3 platform adaptation (WeChat minigame): foreground/background and network-loss signals -> state machine events (isomorphic to unity
// ApplicationLifecycleMonitor). resume restores the pre-suspend state (the transition table lives in L2);
// the two signal paths (onShow/onHide and network change) fire in pairs, deduplicated idempotently here;
// illegal transitions go through tryFire without throwing (platform message handlers must never crash).
import { LifecycleMachine, LifecycleTrigger } from "../../core/lifecycle.ts";
import type { WxAppHooks } from "./wxApi.ts";

export class WechatLifecycleMonitor {
  private readonly lifecycle: LifecycleMachine;
  private suspended = false;

  constructor(lifecycle: LifecycleMachine) {
    this.lifecycle = lifecycle;
  }

  /** Registers the platform signals (bind them right after the client init). */
  bind(wx: WxAppHooks): void {
    wx.onShow(() => this.resume());
    wx.onHide(() => this.suspend());
    wx.onNetworkStatusChange((res) => {
      if (res.isConnected) {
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
