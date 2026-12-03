// L2 Core: API client (isomorphic with unity ApiClient) — assembles scope headers, sends requests,
// parses the envelope, retries retryable errors with backoff, and on AUTH_TOKEN_EXPIRED
// re-issues via refreshHook then replays once (auto refresh, contract auth.md "access expired").
import { ErrorSpecs, errorCodeOf } from "../contract/errors.ts";
import type { CourierConfig } from "./types.ts";
import { CourierApiError } from "./courierError.ts";
import { TransportError, type Transport, type TransportRequest } from "./transport.ts";

/** Scope headers (contract scope.md: required on every request). */
export const ScopeHeaders = {
  GameId: "X-Courier-Game-Id",
  Env: "X-Courier-Env",
} as const;

/** Backoff policy (only retryable errors retry; Retry-After seconds win, otherwise a fixed interval). */
export interface RetryPolicy {
  readonly maxAttempts: number;
  readonly baseDelayMs: number;
}

export const defaultRetryPolicy: RetryPolicy = { maxAttempts: 3, baseDelayMs: 300 };

export interface ApiClientOptions {
  readonly config: CourierConfig;
  readonly transport: Transport;
  readonly retry?: RetryPolicy;
  /** Fetches the access token fresh on each request (always the new value after rotation); null = anonymous request. */
  readonly accessTokenProvider?: () => string | null;
  /** Attempts refresh on access expiry (AUTH_TOKEN_EXPIRED); replays once only on a strict true (non-boolean counts as failure). */
  readonly refreshHook?: () => Promise<boolean>;
  /** Backoff sleep (injected for tests; defaults to the real setTimeout). */
  readonly sleep?: (ms: number) => Promise<void>;
}

interface Envelope {
  data?: unknown;
  error?: { code?: string; message?: string; retryable?: boolean };
  traceId?: string;
}

const defaultSleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

export class ApiClient {
  private readonly config: CourierConfig;
  private readonly transport: Transport;
  private readonly retry: RetryPolicy;
  private readonly accessTokenProvider?: () => string | null;
  private readonly refreshHook?: () => Promise<boolean>;
  private readonly sleep: (ms: number) => Promise<void>;

  constructor(options: ApiClientOptions) {
    this.config = options.config;
    this.transport = options.transport;
    this.retry = options.retry ?? defaultRetryPolicy;
    this.accessTokenProvider = options.accessTokenProvider;
    this.refreshHook = options.refreshHook;
    this.sleep = options.sleep ?? defaultSleep;
  }

  /** Sends the request and unwraps the envelope, returning data; on failure throws CourierApiError (branch on e.code only). */
  async request<T>(method: string, path: string, body?: unknown, withAuth = true): Promise<T> {
    const headers: Record<string, string> = {
      [ScopeHeaders.GameId]: this.config.gameId,
      [ScopeHeaders.Env]: this.config.env,
    };
    let token = withAuth && this.accessTokenProvider ? this.accessTokenProvider() : null;
    if (withAuth && !token) {
      // Local pre-check: do not send an unauthenticated request (contract COMMON_UNAUTHENTICATED).
      throw new CourierApiError("COMMON_UNAUTHENTICATED", "not authenticated", 401, false);
    }
    if (token) {
      headers["Authorization"] = "Bearer " + token;
    }
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
    }

    const request: TransportRequest = {
      method,
      url: this.config.endpoint.replace(/\/+$/, "") + path,
      headers,
      jsonBody: body === undefined ? undefined : JSON.stringify(body),
      timeoutMs: 10000,
    };

    let refreshed = false;
    for (let attempt = 1; ; attempt++) {
      let error: CourierApiError;
      try {
        const response = await this.transport.send(request);
        const result = parseEnvelope(response);
        if (result.error === undefined) {
          return result.data as T;
        }
        error = result.error;
      } catch (e) {
        if (e instanceof CourierApiError) {
          error = e;
        } else {
          // Network failure/timeout: dependency unavailable (retryable).
          error = new CourierApiError("COMMON_UNAVAILABLE",
            "transport failed: " + (e instanceof Error ? e.message : String(e)), 503, true);
        }
      }

      // Access expired: refresh once then replay (not counted toward backoff retries).
      if (error.wire === "AUTH_TOKEN_EXPIRED" && this.refreshHook && !refreshed) {
        refreshed = true;
        // Strict === true: a non-boolean return (e.g. undefined/object) counts as a refresh
        // failure and surfaces the original 401 — matching the Godot-side fail-closed contract.
        if ((await this.refreshHook()) === true) {
          token = this.accessTokenProvider ? this.accessTokenProvider() : null;
          if (token) {
            headers["Authorization"] = "Bearer " + token;
          }
          attempt--;
          continue;
        }
        throw error;
      }

      if (error.retryable && attempt < this.retry.maxAttempts) {
        await this.sleep(retryDelayMs(error, this.retry));
        continue;
      }
      throw error;
    }
  }
}

/** Picks a fallback wire code by HTTP status (conservative mapping when network/gateway errors carry no JSON body). */
function fallbackWire(status: number): { wire: string; retryable: boolean } {
  if (status === 401) return { wire: "COMMON_UNAUTHENTICATED", retryable: false };
  if (status === 403) return { wire: "COMMON_PERMISSION_DENIED", retryable: false };
  if (status === 404) return { wire: "COMMON_NOT_FOUND", retryable: false };
  if (status === 429) return { wire: "RATE_LIMITED", retryable: true };
  if (status === 501) return { wire: "COMMON_CAPABILITY_DISABLED", retryable: false };
  if (status >= 500) return { wire: "COMMON_UNAVAILABLE", retryable: true };
  return { wire: "COMMON_INTERNAL", retryable: status >= 500 || status === 429 };
}

function parseEnvelope(response: { statusCode: number; headers: Readonly<Record<string, string>>; body: string }):
  { data?: unknown; error?: CourierApiError } {
  // Network/gateway errors may carry no JSON body (raw 5xx from the gateway, dropped connection): fall back on status.
  if (!response.body.trim()) {
    const fb = fallbackWire(response.statusCode);
    return {
      error: new CourierApiError(fb.wire,
        "empty response body (HTTP " + response.statusCode + ")",
        response.statusCode, fb.retryable || response.statusCode >= 500),
    };
  }
  let envelope: Envelope;
  try {
    envelope = JSON.parse(response.body) as Envelope;
  } catch {
    const fb = fallbackWire(response.statusCode);
    return {
      error: new CourierApiError(fb.wire, "non-JSON response body (HTTP " + response.statusCode + ")",
        response.statusCode, fb.retryable || response.statusCode >= 500),
    };
  }
  if (envelope.error) {
    const wire = envelope.error.code ?? "";
    // ErrorSpecs is keyed by enum name: wire → code name → spec.
    const code = errorCodeOf(wire);
    const spec = code === undefined ? undefined : ErrorSpecs[code];
    // The envelope's retryable wins; the registered code's frozen mapping fills in any defaulted field.
    return {
      error: new CourierApiError(wire, envelope.error.message ?? "",
        response.statusCode, envelope.error.retryable ?? spec?.retryable ?? false,
        envelope.traceId, retryAfterMs(response.headers)),
    };
  }
  return { data: envelope.data };
}

/** Retry-After header (contract unit: seconds) → milliseconds; missing/invalid = undefined. */
function retryAfterMs(headers: Readonly<Record<string, string>>): number | undefined {
  const raw = headers["retry-after"];
  if (!raw) return undefined;
  const seconds = Number(raw);
  return Number.isFinite(seconds) && seconds >= 0 ? seconds * 1000 : undefined;
}

/** Retry delay: Retry-After (seconds) wins, otherwise baseDelayMs. */
function retryDelayMs(error: CourierApiError, policy: RetryPolicy): number {
  return error.retryAfterMs ?? policy.baseDelayMs;
}

export { parseEnvelope };
