// L3 platform adaptation (Layabox): XMLHttpRequest streaming implementation of SseSource (LayaAir
// Web / mini-game shells). Contract messages.md: GET /v1/messages/stream, Bearer required (the
// header is built by the orchestration layer, fetched fresh per connection). Semantics (vs WeChat
// enableChunked):
//   - Body increments in the XHR LOADING state are visible through onprogress — responseText already
//     holds every received byte (the browser's built-in streaming decode keeps multi-byte sequences
//     intact across chunks), and the source slices increments by the consumed offset;
//   - there IS a clean-close callback: onload = the server closed the stream (DONE), normalized to
//     end-of-stream (readLine -> null) driving the reconnect; onerror/ontimeout = a broken stream;
//     onabort = the cancellation path; headers and status are backfilled on the first snapshot;
//   - timeout stays 0 (long-lived connections); a timeout = broken stream. Cancel: AbortSignal -> xhr.abort() -> onabort; the orchestration layer branches on signal.aborted.
import { TransportError } from "../../core/transport.ts";
import type { SseStreamConnection, SseStreamRequest, SseSource } from "../../core/sseStream.ts";
import type { XhrFactory } from "./layaApi.ts";

export function createLayaSseSource(factory: XhrFactory): SseSource {
  return {
    connect(request: SseStreamRequest, signal?: AbortSignal): Promise<SseStreamConnection> {
      return new Promise<SseStreamConnection>((resolve, reject) => {
        if (signal?.aborted) {
          reject(new TransportError("aborted"));
          return;
        }
        const conn = new LayaXhrConnection();
        let xhr: XhrStreamLike;
        try {
          xhr = factory() as XhrStreamLike;
        } catch (e) {
          reject(new TransportError(errorMessage(e)));
          return;
        }
        const onAbort = () => {
          try {
            xhr.abort();
          } catch {
            // normalize the abort: xhr will fire onabort right after, nothing else to do
          }
        };
        const cleanupAbort = () => {
          signal?.removeEventListener("abort", onAbort);
        };
        signal?.addEventListener("abort", onAbort, { once: true });

        const settleFail = (message: string) => {
          if (!conn.settled) {
            cleanupAbort();
            reject(new TransportError(message)); // connect failed: goes through reconnect
          } else {
            conn.breakStream(message); // stream broken: normalized to TransportError, goes through reconnect
          }
        };
        xhr.onprogress = () => {
          if (conn.settleIfNeed(xhr)) {
            resolve(conn); // first snapshot: connection established (status/headers backfilled)
          }
          conn.absorb(xhr.responseText);
          if (xhr.readyState === 4) {
            conn.endStream(); // progress carried DONE: the body is exhausted
          }
        };
        xhr.onload = () => {
          if (conn.settleIfNeed(xhr)) {
            resolve(conn); // finished with no body: still connect first, then signal end-of-stream
          }
          conn.absorb(xhr.responseText);
          conn.endStream(); // clean stream close: end-of-stream -> reconnect
        };
        xhr.onerror = () => settleFail("xhr network error");
        xhr.ontimeout = () => settleFail("xhr timeout");
        xhr.onabort = () => settleFail("aborted");

        try {
          conn.bind(xhr);
          xhr.open("GET", request.url);
          xhr.setRequestHeader("Accept", "text/event-stream");
          for (const [key, value] of Object.entries(request.headers ?? {})) {
            xhr.setRequestHeader(key, value);
          }
          xhr.timeout = 0; // no timeout on a long-lived connection
          xhr.send(null);
        } catch (e) {
          cleanupAbort();
          reject(new TransportError(errorMessage(e)));
          return;
        }
      });
    },
  };
}

/** The XHR face used by the streaming source (XhrLike + abort; a real XHR satisfies it naturally). */
interface XhrStreamLike {
  open(method: string, url: string): void;
  setRequestHeader(name: string, value: string): void;
  send(body?: string | null): void;
  abort(): void;
  timeout: number;
  status: number;
  readyState: number;
  responseText: string;
  onprogress: (() => void) | null;
  onload: (() => void) | null;
  onerror: (() => void) | null;
  ontimeout: (() => void) | null;
  onabort: (() => void) | null;
}

/** One XHR stream connection: status/headers backfilled late (settleIfNeed) + responseText increment line buffering. settled is public: the connect callback
  * in the factory closure branches on it (already connected -> broken stream, not yet connected -> connect failure). */
class LayaXhrConnection implements SseStreamConnection {
  statusCode = 0;
  headers: Readonly<Record<string, string>> = {};
  settled = false;

  private ended = false;
  private failure: TransportError | null = null;
  private consumed = 0;
  private readonly lines: string[] = [];
  private tail = "";
  private waiter: (() => void) | null = null;
  private xhr: XhrStreamLike | null = null;

  /** Backfills headers/status on the first snapshot (fired by onprogress/onload; keys lowercased). Returns true on the first snapshot. */
  settleIfNeed(xhr: XhrStreamLike): boolean {
    if (this.settled) {
      return false;
    }
    this.settled = true;
    this.statusCode = xhr.status;
    this.headers = parseHeaders(xhr.getAllResponseHeaders());
    return true;
  }

  /** Absorbs the newly added segment of responseText: splits lines into the queue and wakes the waiter. */
  absorb(responseText: string): void {
    if (this.ended || responseText.length <= this.consumed) {
      return;
    }
    this.tail += responseText.slice(this.consumed);
    this.consumed = responseText.length;
    let nl = this.tail.indexOf("\n");
    while (nl >= 0) {
      let line = this.tail.slice(0, nl);
      if (line.endsWith("\r")) {
        line = line.slice(0, -1); // CRLF tolerance (SSE spec line terminators include \r\n)
      }
      this.lines.push(line);
      this.tail = this.tail.slice(nl + 1);
      nl = this.tail.indexOf("\n");
    }
    this.wake();
  }

  /** End of stream (onload/DONE): marks the stream cleanly finished and wakes the waiter (readLine -> null -> orchestration reconnect). */
  endStream(): void {
    if (this.ended) {
      return;
    }
    this.ended = true;
    this.wake();
  }

  /** Broken stream (onerror/ontimeout/onabort): recorded as a failure, wakes the waiter. */
  breakStream(message: string): void {
    if (this.ended) {
      return;
    }
    this.ended = true;
    this.failure = new TransportError(message);
    this.wake();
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
      if (this.ended) {
        return null; // clean stream close
      }
      await this.wait();
    }
  }

  close(): void {
    this.endStream();
    try {
      this.xhr?.abort(); // clean stop: the following onabort lands in breakStream, idempotent once ended
    } catch {
      // normalize the abort
    }
  }

  bind(xhr: XhrStreamLike): void {
    this.xhr = xhr;
  }

  private wait(): Promise<void> {
    return new Promise<void>((resolve) => {
      this.waiter = resolve;
    });
  }

  private wake(): void {
    const waiter = this.waiter;
    this.waiter = null;
    waiter?.();
  }
}

/** Raw response headers ("\r\n"-separated "name: value") -> lowercase-key mapping (same stance as transport). */
function parseHeaders(raw: string): Record<string, string> {
  const headers: Record<string, string> = {};
  for (const line of raw.split("\r\n")) {
    const idx = line.indexOf(":");
    if (idx > 0) {
      headers[line.slice(0, idx).trim().toLowerCase()] = line.slice(idx + 1).trim();
    }
  }
  return headers;
}

function errorMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}
