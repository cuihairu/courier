// M3 branding client (contract branding.md Frozen v1). The SDK passes raw JSON through — zero interpretation,
// zero rendering, zero caching policy (caching belongs to the host/integrator); fallback rules and consumption live entirely in integrator UI.
// 501 capability not wired → null (UI falls back to all defaults). Anonymous-accessible: branding must show on the login page.
import type { ApiClient } from "../core/apiClient.ts";
import { isCapabilityDisabled } from "../core/courierError.ts";
import type { BrandingDto } from "./appDto.ts";

const path = "/v1/app/branding";

export class BrandingService {
  private readonly api: ApiClient;
  private cached: BrandingDto | null = null;

  constructor(api: ApiClient) {
    this.api = api;
  }

  /** Most recent successful fetch; null = never fetched. */
  get cachedBranding(): BrandingDto | null {
    return this.cached;
  }

  /** Fetch the branding material (version + business fields passed through). 501 → null (not-enabled state, UI falls back to all defaults). */
  async fetchAsync(): Promise<BrandingDto | null> {
    try {
      // Anonymous (withAuth=false): consumed on the login page.
      const dto = await this.api.request<BrandingDto>("GET", path, undefined, false);
      this.cached = dto;
      return dto;
    } catch (e) {
      if (isCapabilityDisabled(e)) {
        return null;
      }
      throw e;
    }
  }

  /** Refetch criterion after a branding.updated event arrives: refetch only when the event version differs from the cache
   *  (same version is ignored, no re-render); never fetched → always refetch. */
  needsRefetch(eventVersion: number): boolean {
    return this.cached === null || this.cached.version !== eventVersion;
  }
}
