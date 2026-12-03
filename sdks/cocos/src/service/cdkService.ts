// F62 redeem-code domain client (contract cdk.md Frozen v1). Player-side POST /v1/cdk/redeem, all Bearer;
// code generation / reporting belong to integrator live-ops; anti-abuse is covered by global rate limiting.
import type { ApiClient } from "../core/apiClient.ts";
import { isCapabilityDisabled } from "../core/courierError.ts";

const prefix = "/v1/cdk";

/** Redeem result (same account + code repeated → repeated=true, no second grant). */
export interface RedeemResultDto {
  readonly code: string;
  readonly grant: string;
  readonly repeated: boolean;
}

export class CdkService {
  private readonly api: ApiClient;

  constructor(api: ApiClient) {
    this.api = api;
  }

  /** Redeem one code (501 → null to hide the redeem UI; unknown code → CDK_NOT_FOUND; redemption limit reached → CDK_EXHAUSTED). */
  async redeemAsync(code: string): Promise<RedeemResultDto | null> {
    try {
      return await this.api.request<RedeemResultDto>("POST", prefix + "/redeem",
        { code }, true);
    } catch (e) {
      if (isCapabilityDisabled(e)) {
        return null;
      }
      throw e;
    }
  }
}
