// M3 application status client (contract app.md Frozen v1). All three endpoints are anonymous-accessible (still queryable during maintenance);
// 501 capability not wired → null (skip version/maintenance checks and log in directly; the capability quietly does not exist).
// 503 APP_MAINTENANCE / 426 APP_VERSION_UNSUPPORTED are thrown as typed errors as usual (registered in the envelope),
// and callers route to the maintenance page / update flow accordingly; the SDK never auto-redirects to the store.
import type { ApiClient } from "../core/apiClient.ts";
import { isCapabilityDisabled } from "../core/courierError.ts";
import type { AppEnvironmentDto, AppMaintenanceDto, AppVersionDto } from "./appDto.ts";

const prefix = "/v1/app";

export class AppService {
  private readonly api: ApiClient;

  constructor(api: ApiClient) {
    this.api = api;
  }

  /** Version check: reporting appVersion participates in the forceUpdate decision (omitted = no decision); platform is optional. */
  async checkUpdateAsync(appVersion?: string, platform?: string): Promise<AppVersionDto | null> {
    const params = new URLSearchParams();
    if (appVersion) params.set("appVersion", appVersion);
    if (platform) params.set("platform", platform);
    const q = params.toString();
    return await this.sendOrDisabled<AppVersionDto>("GET",
      prefix + "/version" + (q ? "?" + q : ""));
  }

  /** Maintenance status query: the data source for the maintenance page; estimatedRecoveryAt informs the polling cadence. */
  async checkMaintenanceAsync(): Promise<AppMaintenanceDto | null> {
    return await this.sendOrDisabled<AppMaintenanceDto>("GET", prefix + "/maintenance");
  }

  /** Environment echo: verify after initialization that the scope matches the gateway (to diagnose a wrong-environment wiring). */
  async getEnvironmentAsync(): Promise<AppEnvironmentDto | null> {
    return await this.sendOrDisabled<AppEnvironmentDto>("GET", prefix + "/environment");
  }

  // App-domain degradation: 501 capability off → null (not-enabled state; skip checks and log in directly).
  private async sendOrDisabled<T>(method: string, path: string): Promise<T | null> {
    try {
      // This domain is anonymous (withAuth=false): it must stay queryable while not logged in during maintenance.
      return await this.api.request<T>(method, path, undefined, false);
    } catch (e) {
      if (isCapabilityDisabled(e)) {
        return null;
      }
      throw e;
    }
  }
}
