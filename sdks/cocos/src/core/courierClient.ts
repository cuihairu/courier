// Courier Cocos SDK facade (isomorphic with unity CourierClient): wires the lifecycle state machine +
// ApiClient + identity/session; domain services attach into services per batch (matching the unity
// CourierServices facade). Dependency direction service→core; core is platform-free (Transport/TokenStore absorb platform variance).
import { ApiClient, type ApiClientOptions } from "./apiClient.ts";
import { IdentityService } from "./identity.ts";
import { LifecycleMachine, LifecycleTrigger, LifecycleState } from "./lifecycle.ts";
import { SessionService } from "./session.ts";
import { MemoryTokenStore, type TokenStore } from "./tokenStore.ts";
import type { CredentialsRequest, CourierConfig, GuestRequest, SessionDto } from "./types.ts";

export interface CourierClientOptions {
  readonly config: CourierConfig;
  readonly transport: ApiClientOptions["transport"];
  readonly tokenStore?: TokenStore;
  readonly retry?: ApiClientOptions["retry"];
  readonly sleep?: ApiClientOptions["sleep"];
}

export class CourierClient {
  readonly config: CourierConfig;
  readonly lifecycle: LifecycleMachine;
  readonly api: ApiClient;
  readonly identity: IdentityService;
  readonly session: SessionService;

  constructor(options: CourierClientOptions) {
    if (!options.config.gameId.trim() || !options.config.env.trim()) {
      throw new Error("courier: gameId/env 必填(scope 头,契约 scope.md)");
    }
    this.config = options.config;
    this.lifecycle = new LifecycleMachine();
    const store: TokenStore = options.tokenStore ?? new MemoryTokenStore();
    // Two-phase wiring: session is constructed first (api's tokenProvider/refreshHook call back into it),
    // then patched once api exists — the cycle can only be wired lazily.
    this.session = new SessionService(store, this.lifecycle);
    this.api = new ApiClient({
      config: options.config,
      transport: options.transport,
      retry: options.retry,
      sleep: options.sleep,
      accessTokenProvider: () => this.session.accessToken(),
      refreshHook: () => this.session.refresh(),
    });
    this.session.attachApi(this.api);
    this.identity = new IdentityService(this.api, (s) => this.session.adopt(s));
  }

  /** Initialize (Uninitialized→Initializing→Ready): validates config, then advances the state machine. */
  init(): this {
    if (!this.config.gameId.trim() || !this.config.env.trim()) {
      throw new Error("courier: gameId/env 必填(scope 头,契约 scope.md)");
    }
    this.lifecycle.fire(LifecycleTrigger.InitStarted);
    this.lifecycle.fire(LifecycleTrigger.InitCompleted);
    return this;
  }

  /** Full guest login flow (Ready/SignedOut → Authenticating → PlayerReady). */
  async guestLoginAsync(request: GuestRequest): Promise<SessionDto> {
    return await this.authFlow(() => this.identity.guest(request));
  }

  /** Full email+password login flow. */
  async loginAsync(request: CredentialsRequest): Promise<SessionDto> {
    return await this.authFlow(() => this.identity.login(request));
  }

  /** Full email+password register-and-login flow. */
  async registerAsync(request: CredentialsRequest): Promise<SessionDto> {
    return await this.authFlow(() => this.identity.register(request));
  }

  // Auth state flow (isomorphic with unity LoginAsync): only Ready/SignedOut may start it;
  // AuthFailed is fired only while still in Authenticating (no failure after success).
  private async authFlow(send: () => Promise<SessionDto>): Promise<SessionDto> {
    const state = this.lifecycle.current;
    if (state !== LifecycleState.Ready && state !== LifecycleState.SignedOut) {
      throw new Error("courier: login requires state Ready/SignedOut, current: " + state);
    }
    this.lifecycle.fire(LifecycleTrigger.AuthStarted);
    try {
      const session = await send();
      this.lifecycle.fire(LifecycleTrigger.AuthSucceeded);
      this.lifecycle.fire(LifecycleTrigger.EnterPlayerReady);
      return session;
    } catch (e) {
      if (this.lifecycle.current === LifecycleState.Authenticating) {
        this.lifecycle.fire(LifecycleTrigger.AuthFailed);
      }
      throw e;
    }
  }
}
