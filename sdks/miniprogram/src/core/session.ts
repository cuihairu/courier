// L2 Core session domain (contract auth.md F5–F8): cold-start recovery, refresh rotation (single-flight),
// logout revocation, device list. Security events (REFRESH_REUSED/TOKEN_REVOKED) → local wipe
// (the whole session has been revoked server-side, contract auth.md "replay detection").
import type { ApiClient } from "./apiClient.ts";
import type { LifecycleMachine } from "./lifecycle.ts";
import type { TokenStore } from "./tokenStore.ts";
import type { DeviceListDto, SessionDto, SessionInfoDto } from "./types.ts";

export class SessionService {
  // api is patched in via CourierClient's two-phase wiring (session is built first, api later —
  // api's accessTokenProvider/refreshHook call back into this service, a natural cycle; only lazy wiring works).
  private api: ApiClient | null = null;
  private readonly store: TokenStore;
  private readonly lifecycle: LifecycleMachine;
  private refreshInFlight: Promise<boolean> | null = null;

  constructor(store: TokenStore, lifecycle: LifecycleMachine) {
    this.store = store;
    this.lifecycle = lifecycle;
  }

  /** CourierClient wiring backfill (internal hook; integrators never construct through this). */
  attachApi(api: ApiClient): void {
    this.api = api;
  }

  private requireApi(): ApiClient {
    if (!this.api) {
      throw new Error("courier: SessionService 未接线(须经理由 CourierClient 构造)");
    }
    return this.api;
  }

  /** Current session (on cold start, attempts one recovery from the store; null = unauthenticated). */
  current(): SessionDto | null {
    return this.store.load();
  }

  /** Current access token (always the new value after rotation; null = unauthenticated). */
  accessToken(): string | null {
    return this.store.load()?.accessToken ?? null;
  }

  /** Persists the new session (called by IdentityService via onSession after a successful login/rotation). */
  adopt(session: SessionDto): void {
    this.store.save(session);
    this.lifecycle.reportAccountId(session.account?.id ?? null); // account-switch detection (events.md account_switched)
  }

  /** Local wipe (after a successful logout / a security event). */
  clear(): void {
    this.store.clear();
  }

  /** refresh rotation (single-flight: concurrent calls share one request). Returns whether new credentials were obtained. */
  refresh(): Promise<boolean> {
    if (this.refreshInFlight) {
      return this.refreshInFlight;
    }
    this.refreshInFlight = this.tryRefresh().finally(() => {
      this.refreshInFlight = null;
    });
    return this.refreshInFlight;
  }

  private async tryRefresh(): Promise<boolean> {
    const current = this.store.load();
    if (!current) {
      return false;
    }
    this.lifecycle.raiseTokenExpired(); // contract event: automatic refresh starting (state unchanged)
    try {
      const dto = await this.requireApi().request<SessionDto>("POST", "/v1/identity/refresh",
        { refreshToken: current.refreshToken }, false);
      this.store.save(dto);
      return true;
    } catch (e) {
      const wire = e instanceof Error && "wire" in e ? String((e as { wire: unknown }).wire) : "";
      if (wire === "AUTH_REFRESH_REUSED" || wire === "AUTH_TOKEN_REVOKED") {
        // Security event: local wipe + lifecycle sign-out (re-login; contract auth.md "replay detection").
        this.store.clear();
        this.lifecycle.tryFire("SignedOut");
        return false;
      }
      throw e;
    }
  }

  /** Logout: revoke the current session (F6, Bearer) + local wipe; on a server-side failure the local state is still cleared (best effort). */
  async logout(): Promise<void> {
    try {
      await this.requireApi().request<null>("POST", "/v1/identity/logout", undefined, true);
    } catch {
      // A failed revocation does not block logout (the local wipe is authoritative; the next request will 401 naturally).
    } finally {
      this.store.clear();
      this.lifecycle.tryFire("SignedOut");
    }
  }

  /** Current session info (F7). */
  async info(): Promise<SessionInfoDto> {
    return await this.requireApi().request<SessionInfoDto>("GET", "/v1/identity/session", undefined, true);
  }

  /** Bound device list (F8). */
  async listDevices(): Promise<DeviceListDto> {
    return await this.requireApi().request<DeviceListDto>("GET", "/v1/identity/devices", undefined, true);
  }

  /** Unbinds a device and revokes all of its sessions (F9; deviceId must be URL-encoded). */
  async unbindDevice(deviceId: string): Promise<null> {
    return await this.requireApi().request<null>("DELETE",
      "/v1/identity/devices/" + encodeURIComponent(deviceId), undefined, true);
  }
}
