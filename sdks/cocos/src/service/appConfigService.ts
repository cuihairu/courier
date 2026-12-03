// M3 remote config client (contract config.md Frozen v1).
// Client requirements: fetch at startup / on foreground; after a config.updated event arrives, decide refetch via needsRefetch
// (same version is ignored); on refetch failure keep the cache (config is an accelerator, not a dependency).
import type { ApiClient } from "../core/apiClient.ts";
import { isCapabilityDisabled } from "../core/courierError.ts";
import type { AppConfigDto } from "./appDto.ts";

const path = "/v1/app/config";

export class AppConfigService {
  private readonly api: ApiClient;
  private cached: AppConfigDto | null = null;

  constructor(api: ApiClient) {
    this.api = api;
  }

  /** Most recent successful fetch (cache); null = never fetched. */
  get cachedConfig(): AppConfigDto | null {
    return this.cached;
  }

  /** Fetch the full key-value set matching the current conditions (platform/appVersion/region optional; absent dimensions do not participate in filtering).
   *  501 capability not wired → empty result (v0 + empty items; the integrator uses built-in defaults, not an error path). */
  async fetchAsync(platform?: string, appVersion?: string, region?: string): Promise<AppConfigDto> {
    const params = new URLSearchParams();
    if (platform) params.set("platform", platform);
    if (appVersion) params.set("appVersion", appVersion);
    if (region) params.set("region", region);
    const q = params.toString();
    try {
      const snapshot = await this.api.request<AppConfigDto>("GET",
        path + (q ? "?" + q : ""), undefined, true);
      this.cached = snapshot;
      return snapshot;
    } catch (e) {
      if (isCapabilityDisabled(e)) {
        return { configVersion: 0, items: {} };
      }
      throw e; // other errors (auth / rate limit / network) are thrown as usual
    }
  }

  /** Refetch criterion after a config.updated event arrives: refetch only when the event version differs from the cache
   *  (same version is ignored, no re-render); never fetched → always refetch. */
  needsRefetch(eventConfigVersion: number): boolean {
    return this.cached === null || this.cached.configVersion !== eventConfigVersion;
  }

  /** Get a value; a missing key returns undefined (value as-is, type narrowed by the integrator). */
  get<T = unknown>(key: string): T | undefined {
    return this.cached?.items[key] as T | undefined;
  }
}
