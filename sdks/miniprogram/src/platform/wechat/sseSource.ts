// L3 platform adapter (WeChat miniprogram): the wx.request enableChunked implementation of SseSource.
// Contract messages.md: GET /v1/messages/stream, Bearer required (the orchestration layer composes the header per connection).
// Platform semantics (structural types to be verified on a real device, along with the deployment surface):
//   · success fires when response headers arrive (statusCode/header available); the body is delivered chunk by chunk via onChunkReceived;
//   · **no "server closed the stream cleanly" callback** -- wx surfaces a broken chunked stream only as
//     fail (or silently), real-device behavior to be verified; the SDK already normalizes fail into a
//     reconnect, and the silent case relies on heartbeat notes plus the lifecycle stream-drop fallback;
//   · chunked ArrayBuffer is safe without TextDecoder (not every base library has it), and UTF-8 decoding uses the incremental decoder in core/utf8.ts.
// Cancellation: AbortSignal -> task.abort() -> wx ends with fail; the orchestration layer splits via signal.aborted.
import { TransportError } from "../../core/transport.ts";
import { IncrementalUtf8Decoder } from "../../core/utf8.ts";
import type { SseStreamConnection, SseStreamRequest, SseSource } from "../../core/sseStream.ts";
import type { WxChunkedRequestTask, WxChunkedRequester } from "./wxApi.ts";

export function createWechatSseSource(wx: WxChunkedRequester): SseSource {
  return {
    connect(request: SseStreamRequest, signal?: AbortSignal): Promise<SseStreamConnection> {
      return new Promise<SseStreamConnection>((resolve, reject) => {
        if (signal?.aborted) {
          reject(new TransportError("aborted"));
          return;
        }
        const conn = new WxChunkedConnection();
        let task: WxChunkedRequestTask | undefined;
        const onAbort = () => {
          try {
            task?.abort();
          } catch {
            // abort normalized: wx will then trigger fail, no extra handling needed
          }
        };
        const cleanupAbort = () => {
          signal?.removeEventListener("abort", onAbort);
        };
        signal?.addEventListener("abort", onAbort, { once: true });
        try {
          task = wx.request({
            url: request.url,
            method: "GET",
            header: { Accept: "text/event-stream", ...request.headers },
            enableChunked: true,
            success(res) {
              if (conn.settled) {
                return;
              }
              conn.setHead(res.statusCode, lowercased(res.header));
              resolve(conn);
            },
            fail(err) {
              if (conn.settled) {
                conn.breakStream(err.errMsg); // stream broken: normalized into TransportError for reconnect
              } else {
                cleanupAbort();
                reject(new TransportError(err.errMsg)); // connect failed: goes to reconnect
              }
            },
          });
        } catch (e) {
          cleanupAbort();
          reject(new TransportError(errorMessage(e)));
          return;
        }
        task.onChunkReceived((res) => conn.push(res.data));
      });
    },
  };
}

/** One chunked stream connection: line buffer (decode -> split lines) + blocking reads (woken by the chunk callback).
 *  settled is public: the factory closure's connect callbacks branch on it (connected -> stream break, else connect failed). */
class WxChunkedConnection implements SseStreamConnection {
  statusCode = 0;
  headers: Readonly<Record<string, string>> = {};
  settled = false;
  private closed = false;
  private failure: TransportError | null = null;
  private readonly decoder = new IncrementalUtf8Decoder();
  private readonly lines: string[] = [];
  private tail = "";
  private waiter: (() => void) | null = null;

  /** Headers arrived (connect success): back-fill the status code and headers (keys lowercased), wake waiting reads. */
  setHead(statusCode: number, headers: Readonly<Record<string, string>>): void {
    this.statusCode = statusCode;
    this.headers = headers;
    this.settled = true;
    this.wake();
  }

  /** Receives one chunk (ArrayBuffer): incremental decode then enqueue lines, wake waiters. */
  push(data: ArrayBuffer): void {
    if (this.closed || data.byteLength === 0) {
      return;
    }
    this.tail += this.decoder.decode(new Uint8Array(data));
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

  /** Server closed the stream (wx fail): recorded as a stream break, wake waiters. */
  breakStream(message: string): void {
    if (this.closed) {
      return;
    }
    this.closed = true;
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
      if (this.closed) {
        return null; // clean end of stream
      }
      await this.wait();
    }
  }

  close(): void {
    if (this.closed) {
      return;
    }
    this.closed = true;
    this.wake();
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

function lowercased(headers: Record<string, string> | undefined): Record<string, string> {
  const out: Record<string, string> = {};
  for (const [key, value] of Object.entries(headers ?? {})) {
    out[key.toLowerCase()] = value;
  }
  return out;
}

function errorMessage(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}
