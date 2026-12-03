// L2 Core: messages SSE streaming seam (contract messages.md) + the fetch default implementation.
// Isomorphic with unity Core/SseStream.cs: the seam lives in Core (platform wiring does not import
// Service), while reconnect orchestration (which needs SseParser) lives in Service's SseStreamClient —
// no reverse dependency from core. Cancellation goes through AbortSignal (same convention as FetchTransport);
// network failures uniformly throw TransportError. fetch stream reading requires the server to frame the
// response as chunked/streaming (the in-house Go net/http gateway adds chunked automatically when
// Content-Length is absent); lines split on \n with trailing \r stripped; multibyte stays chunk-safe via TextDecoder (stream:true).

import { TransportError } from "./transport.ts";

/** The request for one stream connection attempt. The client has already fetched the current token for this
 *  attempt and placed it in the headers `Authorization` (contract: new connections are validated against the
 *  current token); the source only passes headers through and must not call tokenProvider again — doing so would consume the second token on first connect (as in unity). */
export interface SseStreamRequest {
  readonly url: string;
  readonly headers?: Readonly<Record<string, string>>;
  /** Fetches the token fresh per connection; the orchestrator (SseStreamClient) calls it and assembles the headers. */
  readonly tokenProvider?: () => string | null;
}

/** An established stream connection: status code + headers (keys lowercased) + line-by-line reads (resolve null at stream end).
 *  statusCode/headers are not read-only: on some platforms (WeChat enableChunked) the response headers only arrive in the success
 *  callback, so the wiring implementation must backfill them after connecting (same semantics as unity's settable properties). */
export interface SseStreamConnection {
  statusCode: number;
  headers: Readonly<Record<string, string>>;
  /** Reads one line (without the line terminator); at stream end (server closed) resolves null; on network interruption throws TransportError. */
  readLine(): Promise<string | null>;
  close(): void;
}

/** Platform wiring surface: a single connection attempt (network failure throws TransportError; after connecting, branch on the response code). */
export interface SseSource {
  connect(request: SseStreamRequest, signal?: AbortSignal): Promise<SseStreamConnection>;
}

/** Channel teardown reasons (received via onClosed). */
export const SseCloseReasons = {
  CapabilityDisabled: "capability_disabled",
  Unauthenticated: "unauthenticated",
  Stopped: "stopped",
  Disconnected: "disconnected",
} as const;

/** Reconnect backoff (pure function): base·2^(attempt-1) capped at max; Retry-After (milliseconds) takes precedence. */
export function sseBackoffDelayMs(attempt: number, retryAfterMs: number, baseMs: number, maxMs: number): number {
  if (retryAfterMs > 0) {
    return retryAfterMs; // contract semantic rule 3: the Retry-After header wins
  }
  if (attempt < 1) attempt = 1;
  const cap = Math.max(maxMs, 1);
  let delay = Math.min(Math.max(baseMs, 1), cap);
  for (let i = 0; i < attempt - 1 && delay < cap; i++) {
    delay = Math.min(delay * 2, cap);
  }
  return delay;
}

/** fetch streaming source (the default implementation): the runtime needs WHATWG fetch + ReadableStream stream reading
 *  (Cocos 3.x web/native JSB, WeChat base library 2.10+, and Node 18+ all qualify); platform specializations
 *  (wx.request enableChunked etc.) implement SseSource separately, leaving the orchestration layer untouched. */
export class FetchSseSource implements SseSource {
  private readonly fetchImpl: typeof fetch;

  constructor(fetchImpl?: typeof fetch) {
    this.fetchImpl = fetchImpl ?? globalThis.fetch.bind(globalThis);
  }

  async connect(request: SseStreamRequest, signal?: AbortSignal): Promise<SseStreamConnection> {
    const headers: Record<string, string> = { Accept: "text/event-stream" };
    for (const [key, value] of Object.entries(request.headers ?? {})) {
      headers[key] = value;
    }

    let response: Response;
    try {
      response = await this.fetchImpl(request.url, { method: "GET", headers, signal });
    } catch (e) {
      // Both cancellation and network failure are normalized into TransportError; the client branches clean-stop vs reconnect on signal.aborted.
      throw new TransportError("sse connect failed: " + errorMessage(e));
    }
    if (!response.body) {
      throw new TransportError("sse stream requires a streamable body");
    }

    const responseHeaders: Record<string, string> = {};
    response.headers.forEach((value, key) => {
      responseHeaders[key.toLowerCase()] = value; // keys lowercased (contract transport)
    });
    return new FetchSseConnection(response.status, responseHeaders, response.body.getReader(), signal);
  }
}

class FetchSseConnection implements SseStreamConnection {
  readonly statusCode: number;
  readonly headers: Readonly<Record<string, string>>;

  private readonly reader: ReadableStreamDefaultReader<Uint8Array>;
  private readonly signal?: AbortSignal;
  private readonly decoder = new TextDecoder("utf-8");
  private readonly lines: string[] = [];
  private buffer = "";
  private done = false;
  private failure: TransportError | null = null;

  constructor(statusCode: number, headers: Record<string, string>,
    reader: ReadableStreamDefaultReader<Uint8Array>, signal?: AbortSignal) {
    this.statusCode = statusCode;
    this.headers = headers;
    this.reader = reader;
    this.signal = signal;
  }

  async readLine(): Promise<string | null> {
    for (;;) {
      const line = this.lines.shift();
      if (line !== undefined) {
        return line;
      }
      if (this.failure) {
        throw this.failure;
      }
      if (this.done) {
        if (this.buffer.length > 0) {
          const rest = this.buffer; // flush the trailing partial line at stream end (tolerated by the SSE spec)
          this.buffer = "";
          return rest;
        }
        return null; // stream end = stream closed
      }
      let chunk: ReadableStreamReadResult<Uint8Array>;
      try {
        chunk = await this.reader.read(); // rejects with AbortError on abort; normalized below
      } catch (e) {
        this.failure = new TransportError("sse stream broken: " + errorMessage(e));
        throw this.failure;
      }
      if (chunk.done) {
        this.done = true;
        continue;
      }
      this.buffer += this.decoder.decode(chunk.value, { stream: true });
      let nl = this.buffer.indexOf("\n");
      while (nl >= 0) {
        let line = this.buffer.slice(0, nl);
        if (line.endsWith("\r")) {
          line = line.slice(0, -1); // CRLF tolerance (SSE spec line termination includes \r\n)
        }
        this.lines.push(line);
        this.buffer = this.buffer.slice(nl + 1);
        nl = this.buffer.indexOf("\n");
      }
    }
  }

  close(): void {
    if (this.done) {
      return;
    }
    this.done = true;
    this.reader.cancel().catch(() => {}); // clean stop: pending reads reject; the caller branches via signal.aborted
  }
}

function errorMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}
