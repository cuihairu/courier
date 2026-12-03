// Contract error (error body code/message/retryable + traceId, errors.md Frozen v1).
// Branch on the wire code only (errors.md: message is human-readable and mutable, never for branching);
// unregistered codes are tolerated into the fallback (contract versioning.md: tolerate unknown).
import { errorCodeOf, type ErrorCode } from "../contract/errors.ts";

export class CourierApiError extends Error {
  /** Verbatim wire code (unregistered codes are kept as-is — tolerating unknowns is the caller's fallback). */
  readonly wire: string;
  /** Registered codes map to the enum; unregistered = undefined. */
  readonly code: ErrorCode | undefined;
  readonly http: number;
  readonly retryable: boolean;
  readonly traceId: string | undefined;
  /** Retry-After header (milliseconds; contract errors.md: pairs with backoff retry). */
  readonly retryAfterMs: number | undefined;

  constructor(wire: string, message: string, http: number, retryable: boolean,
    traceId?: string, retryAfterMs?: number) {
    super(message);
    this.name = "CourierApiError";
    this.wire = wire;
    this.code = errorCodeOf(wire);
    this.http = http;
    this.retryable = retryable;
    this.traceId = traceId;
    this.retryAfterMs = retryAfterMs;
  }
}

/** Degradation signal check: 501 COMMON_CAPABILITY_DISABLED (capability not wired up; caller hides the entry point). */
export function isCapabilityDisabled(e: unknown): boolean {
  return e instanceof CourierApiError && e.wire === "COMMON_CAPABILITY_DISABLED";
}
