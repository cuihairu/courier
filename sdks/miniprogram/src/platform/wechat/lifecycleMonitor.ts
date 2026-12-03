// L3 platform adapter (WeChat miniprogram): foreground/background and network-loss signals -> state
// machine events (isomorphic with unity ApplicationLifecycleMonitor). resume returns to the pre-suspend
// state (the transition table is owned by L2); the two signal paths (onAppShow/onAppHide and network
// change) fire in pairs, so this dedupes idempotently; illegal transitions go through tryFire, no throw.
import { LifecycleMachine, LifecycleTrigger } from "../../core/lifecycle.ts";
import type { WxAppHooks } from "./wxApi.ts";

export class WechatLifecycleMonitor {
  private readonly lifecycle: LifecycleMachine;
  private suspended = false;

  constructor(lifecycle: LifecycleMachine) {
    this.lifecycle = lifecycle;
  }

  /** Registers the platform signals (recommended right after client init). */
  bind(wx: WxAppHooks): void {
    wx.onAppShow(() => this.resume());
    wx.onAppHide(() => this.suspend());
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
