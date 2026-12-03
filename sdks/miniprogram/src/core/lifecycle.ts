// L2 Core: lifecycle state machine (architecture.md "SDK lifecycle state machine"; event face
// contract events.md Frozen v1). The machine is platform-agnostic: platform differences (foreground/
// background, process signals) enter as Triggers injected by the L3 Adapter (unity Lifecycle.cs isomorphic).
//
//   Uninitialized → Initializing → Ready → Authenticating → Authenticated → PlayerReady
//                                    ▲                        │              │
//                                    │        ┌───────────────┘              │
//                                    │        ▼                              ▼
//                                    └── SignedOut                Suspended ⇄ Resuming

export const LifecycleState = {
  Uninitialized: "Uninitialized",
  Initializing: "Initializing",
  Ready: "Ready",
  Authenticating: "Authenticating",
  Authenticated: "Authenticated",
  PlayerReady: "PlayerReady",
  Suspended: "Suspended",
  Resuming: "Resuming",
  SignedOut: "SignedOut",
} as const;
export type LifecycleState = (typeof LifecycleState)[keyof typeof LifecycleState];

/** Lifecycle state machine triggers (unified entry point for platform signals and business actions). */
export const LifecycleTrigger = {
  InitStarted: "InitStarted",
  InitCompleted: "InitCompleted",
  AuthStarted: "AuthStarted",
  AuthSucceeded: "AuthSucceeded",
  AuthFailed: "AuthFailed",
  EnterPlayerReady: "EnterPlayerReady",
  SignedOut: "SignedOut",
  Suspended: "Suspended",
  ResumeStarted: "ResumeStarted",
  ResumeCompleted: "ResumeCompleted",
} as const;
export type LifecycleTrigger = (typeof LifecycleTrigger)[keyof typeof LifecycleTrigger];

/** Contract lifecycle events (one of the five in events.md "lifecycle events";
 *  token_expired is emitted by SessionService when automatic refresh starts). */
export interface LifecycleEvent {
  readonly type: string;
  readonly from: LifecycleState;
  readonly to: LifecycleState;
}

export type LifecycleListener = (event: LifecycleEvent) => void;

type TransitionTable = Readonly<Record<string, LifecycleState>>;
const key = (state: LifecycleState, trigger: LifecycleTrigger): string => state + ">" + trigger;

/** Legal transition table (the full state diagram from architecture.md; anything outside it is illegal). */
const transitions: TransitionTable = Object.freeze({
  [key(LifecycleState.Uninitialized, LifecycleTrigger.InitStarted)]: LifecycleState.Initializing,
  [key(LifecycleState.Initializing, LifecycleTrigger.InitCompleted)]: LifecycleState.Ready,
  [key(LifecycleState.Ready, LifecycleTrigger.AuthStarted)]: LifecycleState.Authenticating,
  [key(LifecycleState.Authenticating, LifecycleTrigger.AuthSucceeded)]: LifecycleState.Authenticated,
  [key(LifecycleState.Authenticating, LifecycleTrigger.AuthFailed)]: LifecycleState.Ready,
  [key(LifecycleState.Authenticated, LifecycleTrigger.EnterPlayerReady)]: LifecycleState.PlayerReady,
  [key(LifecycleState.Authenticated, LifecycleTrigger.SignedOut)]: LifecycleState.SignedOut,
  [key(LifecycleState.Authenticated, LifecycleTrigger.Suspended)]: LifecycleState.Suspended,
  [key(LifecycleState.PlayerReady, LifecycleTrigger.SignedOut)]: LifecycleState.SignedOut,
  [key(LifecycleState.PlayerReady, LifecycleTrigger.Suspended)]: LifecycleState.Suspended,
  [key(LifecycleState.Suspended, LifecycleTrigger.ResumeStarted)]: LifecycleState.Resuming,
  // Resuming → ResumeCompleted returns to the stable pre-suspend state (handled specially outside the table via _preSuspend).
  [key(LifecycleState.SignedOut, LifecycleTrigger.AuthStarted)]: LifecycleState.Authenticating,
});

/** Maps state machine triggers → contract event types; non-contract triggers return null (not emitted outward). */
function eventOf(trigger: LifecycleTrigger): string | null {
  switch (trigger) {
    case LifecycleTrigger.InitCompleted:
      return "lifecycle.initialized"; // Init completed, entering Ready
    case LifecycleTrigger.SignedOut:
      return "lifecycle.signed_out"; // logout / kicked out (unauthenticated)
    case LifecycleTrigger.Suspended:
      return "lifecycle.suspended"; // backgrounded / connection lost
    case LifecycleTrigger.ResumeCompleted:
      return "lifecycle.resumed"; // recovered, available again
    default:
      return null;
  }
}

/** Lifecycle state machine: fire throws on illegal triggers (strict table, every event covered by unit tests);
 *  tryFire is the non-throwing variant for Adapter platform-signal idempotency (platform message handlers must not crash). */
export class LifecycleMachine {
  private state: LifecycleState = LifecycleState.Uninitialized;
  private preSuspend: LifecycleState = LifecycleState.Uninitialized; // stable state before Suspended
  private lastAccountId: string | null = null; // account-switch detection (contract events.md account_switched)
  private readonly listeners: LifecycleListener[] = [];

  get current(): LifecycleState {
    return this.state;
  }

  /** Subscribes to contract lifecycle events; returns an unsubscribe function. */
  onEvent(listener: LifecycleListener): () => void {
    this.listeners.push(listener);
    return () => {
      const i = this.listeners.indexOf(listener);
      if (i >= 0) {
        this.listeners.splice(i, 1);
      }
    };
  }

  /** Advances the state machine; emits the corresponding contract event on success. Illegal transitions throw. */
  fire(trigger: LifecycleTrigger): LifecycleState {
    if (!this.tryFire(trigger)) {
      throw new Error("invalid lifecycle transition: " + this.state + " --" + trigger + "--> ?");
    }
    return this.state;
  }

  /** Non-throwing variant: an illegal transition returns false and leaves the state unchanged (used by the Adapter for idempotent platform signals). */
  tryFire(trigger: LifecycleTrigger): boolean {
    if (this.state === LifecycleState.Resuming && trigger === LifecycleTrigger.ResumeCompleted) {
      this.transition(trigger, this.preSuspend);
      return true;
    }
    const target = transitions[key(this.state, trigger)];
    if (target === undefined) {
      return false;
    }
    this.transition(trigger, target);
    return true;
  }

  private transition(trigger: LifecycleTrigger, target: LifecycleState): void {
    if (target === LifecycleState.Suspended) {
      this.preSuspend = this.state;
    }
    const from = this.state;
    this.state = target;
    const type = eventOf(trigger);
    if (type !== null) {
      const event: LifecycleEvent = { type, from, to: target };
      for (const listener of [...this.listeners]) {
        listener(event);
      }
    }
  }

  /** Account-switch detection: a new account differing from the last one → account_switched (called by SessionService).
   *  First login is not a switch; re-login with the same account is not a switch. */
  reportAccountId(accountId: string | null): boolean {
    const switched = this.lastAccountId !== null && accountId !== null &&
      this.lastAccountId !== accountId;
    this.lastAccountId = accountId ?? this.lastAccountId;
    if (switched) {
      this.emit("lifecycle.account_switched");
    }
    return switched;
  }

  /** Access expired and automatic refresh started (called by SessionService); state unchanged. */
  raiseTokenExpired(): void {
    this.emit("lifecycle.token_expired");
  }

  private emit(type: string): void {
    const event: LifecycleEvent = { type, from: this.state, to: this.state };
    for (const listener of [...this.listeners]) {
      listener(event);
    }
  }
}
