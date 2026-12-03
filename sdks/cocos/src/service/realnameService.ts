// M2 latter-phase real-name domain client (contract realname.md Frozen v1; consent group v1.1, F31).
// Red line implemented: name/ID number travel only once, through submitAsync; the SDK does not cache, persist, or log them;
// the consent birth date carries the same red line (sent only once via declareAge; UI shows the year only);
// playtime-report and consent/s2s/* are S2S endpoints (F30/v1.1), not wrapped by the SDK — the integrator's server calls them directly.
import type { ApiClient } from "../core/apiClient.ts";
import { isCapabilityDisabled } from "../core/courierError.ts";

const prefix = "/v1/realname";

/** Real-name status (UNVERIFIED/PENDING_REVIEW/VERIFIED/REJECTED; isMinor is sent only after VERIFIED). */
export interface RealNameStatusDto {
  readonly state: string;
  readonly isMinor?: boolean;
  readonly verifiedAt?: string;
}

/** Playable-window query (F28): when playable=false, nextWindowAt gives the next window. */
export interface RealNameCurfewDto {
  readonly playable: boolean;
  readonly nextWindowAt?: string;
}

/** Charge limit check (F29): a limit field of 0 = not delivered. */
export interface RealNameChargeDto {
  readonly allowed: boolean;
  readonly singleLimitCents?: number;
  readonly monthlyLimitCents?: number;
  readonly monthlyUsedCents?: number;
}

/** Consent status (consent v1.1 six states: UNDECLARED/ADULT/PENDING_PARENT/GRANTED/DENIED/REVOKED;
 *  timestamp fields are sent only in their corresponding state; the decision is delivered by the server and clients must not infer it themselves). */
export interface ConsentStatusDto {
  readonly state: string;
  readonly declaredAt?: string;
  readonly grantedAt?: string;
  readonly revokedAt?: string;
  readonly requestExpiresAt?: string;
}

/** VPC parent verification request receipt (idempotent while PENDING_PARENT: the same requestId while unexpired). */
export interface ConsentRequestDto {
  readonly requestId: string;
  readonly requestExpiresAt: string;
}

// consent-domain-specific degradation: 501 capability off is mapped per contract to "not enabled" (null), never an exception path.
async function consentOrDisabled<T>(api: ApiClient, method: string, path: string, body?: unknown):
  Promise<T | null> {
  try {
    return await api.request<T>(method, path, body, true);
  } catch (e) {
    if (isCapabilityDisabled(e)) {
      return null;
    }
    throw e; // other errors (parameter / rate limit / network) are still thrown for caller-side branching
  }
}

/** RealName.Consent age gate / parental consent (contract v1.1, F31; mounted at /v1/realname/consent/*).
 *  Off by default: 501 → null, the integrator hides the age gate UI, not an error path (same as real-name domain v1).
 *  OnConsentChanged callback reserved: consumes the SSE realname.consent.updated event (same frame shape as
 *  config.updated); event dispatch belongs to the integrator and the SDK has no built-in subscription; the
 *  diagnostics suspend-delivery linkage after REVOKED arrives is a slot reserved in diagnostics.md. */
export class ConsentService {
  private readonly api: ApiClient;

  constructor(api: ApiClient) {
    this.api = api;
  }

  /** Consent status query. Capability not enabled → null. */
  async statusAsync(): Promise<ConsentStatusDto | null> {
    return await consentOrDisabled<ConsentStatusDto>(this.api, "GET", prefix + "/consent/status");
  }

  /** Declare age (the response is the decision; anti-rollback: repeated declarations only take effect when stricter).
   *  Red line: birthDate travels only once in this call; the SDK does not cache, persist, or feed it into diagnostics collection. */
  async declareAgeAsync(birthDate: string): Promise<ConsentStatusDto | null> {
    return await consentOrDisabled<ConsentStatusDto>(this.api, "POST",
      prefix + "/consent/declare-age", { birthDate });
  }

  /** Start a VPC parent consent request (only allowed in the PENDING_PARENT state; idempotent while the request is live). */
  async requestParentConsentAsync(): Promise<ConsentRequestDto | null> {
    return await consentOrDisabled<ConsentRequestDto>(this.api, "POST",
      prefix + "/consent/parent-consent/request", {});
  }
}

export class RealNameService {
  private readonly api: ApiClient;

  /** Nested consent surface (contract v1.1 projection RealName.Consent). */
  readonly consent: ConsentService;

  constructor(api: ApiClient) {
    this.api = api;
    this.consent = new ConsentService(api);
  }

  /** Submit verification (F27). REJECTED/PENDING_REVIEW are valid submission outcomes too, not exceptions.
   *  Capability not enabled (501) → null; the caller hides the real-name UI, not an error path. */
  async submitAsync(name: string, idNumber: string): Promise<RealNameStatusDto | null> {
    return await this.sendOrDisabled<RealNameStatusDto>("POST", prefix + "/verify",
      { name, idNumber });
  }

  /** Status query (F27). Capability not enabled → null. */
  async statusAsync(): Promise<RealNameStatusDto | null> {
    return await this.sendOrDisabled<RealNameStatusDto>("GET", prefix + "/status");
  }

  /** Playable-window query (F28). Capability not enabled → null (the integrator decides whether to restrict). */
  async curfewAsync(): Promise<RealNameCurfewDto | null> {
    return await this.sendOrDisabled<RealNameCurfewDto>("GET", prefix + "/curfew");
  }

  /** Charge limit check (F29): a precondition check before placing a payment order; capability not enabled → null (does not block payments; the integrator decides). */
  async chargeCheckAsync(amountCents: number): Promise<RealNameChargeDto | null> {
    return await this.sendOrDisabled<RealNameChargeDto>("POST", prefix + "/charge-check",
      { amountCents });
  }

  // real-name-domain-specific degradation: 501 capability off is mapped per contract to "not enabled" (null), never an exception path.
  private async sendOrDisabled<T>(method: string, path: string, body?: unknown):
    Promise<T | null> {
    try {
      return await this.api.request<T>(method, path, body, true);
    } catch (e) {
      if (isCapabilityDisabled(e)) {
        return null;
      }
      throw e; // other errors (parameter / rate limit / network) are still thrown for caller-side branching
    }
  }
}
