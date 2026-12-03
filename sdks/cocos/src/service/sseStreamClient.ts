// L2 messages streaming orchestration (pure logic, no platform references): the
// GET /v1/messages/stream long-lived client of contract messages.md. Isomorphic with
// unity SseStreamClient / godot CourierSseStream. Platform network details live in the SseSource implementation (default FetchSseSource);
// this file handles reconnect orchestration: 501 → capability_disabled (degrade to pure pull, no retry),
// 401 → unauthenticated; both terminal states finish via onClosed; disconnects reconnect with exponential backoff
// (starting at 1s, capped at 60s, the Retry-After seconds header takes precedence); a connection that received events resets backoff on disconnect
// (a healthy connection ≠ a failed one); clean stop via AbortSignal; Authorization is taken fresh per attempt
// from tokenProvider (contract: new connections are validated against the current token); lines are fed to SseParser, unknown events tolerated.
import { SseCloseReasons, sseBackoffDelayMs,
  type SseStreamConnection, type SseStreamRequest, type SseSource } from "../core/sseStream.ts";
import { TransportError } from "../core/transport.ts";
import { SseParser, type SseEvent } from "./sseParser.ts";

export interface SseStreamClientOptions {
  readonly source: SseSource;
  readonly backoffBaseMs?: number;
  readonly backoffMaxMs?: number;
  /** Backoff sleep (test injection; defaults to real setTimeout, abort rejects). */
  readonly sleep?: (ms: number, signal?: AbortSignal) => Promise<void>;
}

/** Outcome of one connection attempt: reason is the close reason / healthy means events were received (resets backoff) / retryAfterMs. */
interface SseAttemptOutcome {
  reason: string;
  healthy: boolean;
  retryAfterMs: number;
}

export class SseStreamClient {
  private readonly source: SseSource;
  private readonly backoffBaseMs: number;
  private readonly backoffMaxMs: number;
  private readonly sleep: (ms: number, signal?: AbortSignal) => Promise<void>;

  /** Backoff milliseconds computed before the last reconnect (diagnostic/test observation surface; includes the Retry-After-preferred value). */
  lastDelayMs = 0;

  constructor(options: SseStreamClientOptions) {
    if (!options.source) {
      throw new TypeError("SseStreamClient: source required");
    }
    this.source = options.source;
    this.backoffBaseMs = options.backoffBaseMs ?? 1000;
    this.backoffMaxMs = options.backoffMaxMs ?? 60000;
    this.sleep = options.sleep ?? defaultSleep;
  }

  /** Long-lived connection loop: until the signal cancels or a terminal state (501/401). onEvent receives parsed frames, onClosed receives the close reason. */
  async run(request: SseStreamRequest, onEvent: (evt: SseEvent) => void,
    onClosed: (reason: string) => void, signal?: AbortSignal): Promise<void> {
    if (!request) {
      throw new TypeError("SseStreamClient: request required");
    }
    let attempt = 0;
    while (!signal?.aborted) {
      const outcome = await this.attemptOnce(request, onEvent, signal);
      if (outcome.reason === SseCloseReasons.Stopped) {
        return;
      }
      if (outcome.reason === SseCloseReasons.CapabilityDisabled ||
        outcome.reason === SseCloseReasons.Unauthenticated) {
        onClosed?.(outcome.reason);
        return;
      }
      attempt = outcome.healthy ? 0 : attempt + 1;
      this.lastDelayMs = sseBackoffDelayMs(attempt, outcome.retryAfterMs, this.backoffBaseMs, this.backoffMaxMs);
      if (this.lastDelayMs > 0) {
        try {
          await this.sleep(this.lastDelayMs, signal);
        } catch {
          return; // canceled during backoff: clean stop
        }
      }
    }
  }

  private async attemptOnce(request: SseStreamRequest, onEvent: (evt: SseEvent) => void,
    signal?: AbortSignal): Promise<SseAttemptOutcome> {
    const conn = await this.connectSafe(request, signal);
    if (conn === null) {
      return signal?.aborted
        ? { reason: SseCloseReasons.Stopped, healthy: false, retryAfterMs: 0 }
        : { reason: SseCloseReasons.Disconnected, healthy: false, retryAfterMs: 0 };
    }
    const retryAfterMs = parseRetryAfterMs(lowerKeys(conn.headers));
    if (conn.statusCode === 501) {
      conn.close();
      return terminal(SseCloseReasons.CapabilityDisabled);
    }
    if (conn.statusCode === 401) {
      conn.close();
      return terminal(SseCloseReasons.Unauthenticated);
    }
    let healthy = false;
    if (conn.statusCode === 200) {
      const parser = new SseParser();
      try {
        for (;;) {
          if (signal?.aborted) {
            conn.close();
            return { reason: SseCloseReasons.Stopped, healthy: false, retryAfterMs: 0 };
          }
          const line = await conn.readLine();
          if (line === null) {
            break; // end of stream = disconnect, go to reconnect
          }
          const evt = parser.feedLine(line);
          if (evt !== null) {
            healthy = true;
            onEvent?.(evt);
          }
        }
      } catch (e) {
        conn.close();
        if (signal?.aborted) {
          return { reason: SseCloseReasons.Stopped, healthy: false, retryAfterMs: 0 };
        }
        if (e instanceof TransportError) {
          // Mid-stream disconnect: go to reconnect
        } else {
          throw e;
        }
      }
    }
    conn.close();
    return { reason: SseCloseReasons.Disconnected, healthy, retryAfterMs };
  }

  private async connectSafe(request: SseStreamRequest,
    signal?: AbortSignal): Promise<SseStreamConnection | null> {
    const headers: Record<string, string> = {};
    for (const [key, value] of Object.entries(request.headers ?? {})) {
      headers[key] = value;
    }
    const token = request.tokenProvider?.() ?? null;
    if (token) {
      headers["Authorization"] = "Bearer " + token; // taken fresh per connection (contract: new connections are validated against the current token)
    }
    const attemptRequest: SseStreamRequest = {
      url: request.url,
      headers,
      tokenProvider: request.tokenProvider,
    };
    try {
      return await this.source.connect(attemptRequest, signal);
    } catch (e) {
      if (signal?.aborted) {
        return null; // canceled: clean stop
      }
      if (e instanceof TransportError) {
        return null; // network failure = disconnect semantics, go to backoff reconnect
      }
      throw e;
    }
  }
}

function terminal(reason: string): SseAttemptOutcome {
  return { reason, healthy: false, retryAfterMs: 0 };
}

function parseRetryAfterMs(headers: Readonly<Record<string, string>>): number {
  const raw = headers["retry-after"];
  if (!raw) {
    return 0;
  }
  const seconds = Number(raw);
  return Number.isFinite(seconds) && seconds > 0 ? seconds * 1000 : 0;
}

/** Lowercase normalization of header keys (contract transport key spec; isomorphic with unity SseStreamClient.Lowercased). */
function lowerKeys(headers: Readonly<Record<string, string>>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [key, value] of Object.entries(headers ?? {})) {
    out[key.toLowerCase()] = value;
  }
  return out;
}

function defaultSleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise<void>((resolve, reject) => {
    if (signal?.aborted) {
      reject(new TransportError("aborted"));
      return;
    }
    const timer = setTimeout(resolve, ms);
    signal?.addEventListener("abort", () => {
      clearTimeout(timer);
      reject(new TransportError("aborted"));
    }, { once: true });
  });
}
