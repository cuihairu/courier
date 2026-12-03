// L3 platform adaptation (WeChat minigame): SseSource built on wx.request enableChunked.
// Contract messages.md: GET /v1/messages/stream, Bearer mandatory (header fetched per connection and spliced in by the orchestration layer).
// Platform semantics (structural types, real-device behavior pending verification, tied to the deployment surface):
//   · success fires when the response headers arrive (statusCode/header readable), the body is delivered in chunks via onChunkReceived;
//   · **no "server cleanly closed the stream" callback** — wx presents a broken chunked stream only as fail (or silently), real-device behavior
//     pending verification; the SDK already normalizes fail into stream-break reconnect, and the silent case relies on the heartbeat note and the lifecycle stream-break fallback;
//   · chunked ArrayBuffers must be safe in environments without TextDecoder (minigame base libraries do not all ship it), UTF-8 decoding goes through
//     the hand-written incremental decoder in core/utf8.ts (no multi-byte tearing across chunks).
// Cancellation: AbortSignal -> task.abort() -> wx ends with fail, the orchestration layer branches on signal.aborted.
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
            // abort is normalized: wx will fire fail shortly after, no extra handling needed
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
                conn.breakStream(err.errMsg); // stream broken: normalize into a TransportError and reconnect
              } else {
                cleanupAbort();
                reject(new TransportError(err.errMsg)); // connect failed: reconnect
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

/** One chunked stream connection: line buffering (decode -> split lines) plus blocking reads (woken by chunk callbacks).
 *  settled is public: the connect callback branches on it inside the factory closure (already connected -> stream break, not yet -> connect failure). */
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

  /** Headers arrived (connect success): fill in the status code and headers (keys lowercased), wake any waiting read. */
  setHead(statusCode: number, headers: Readonly<Record<string, string>>): void {
    this.statusCode = statusCode;
    this.headers = headers;
    this.settled = true;
    this.wake();
  }

  /** A chunk received (ArrayBuffer): incrementally decode, enqueue by line, wake the waiter. */
  push(data: ArrayBuffer): void {
    if (this.closed || data.byteLength === 0) {
      return;
    }
    this.tail += this.decoder.decode(new Uint8Array(data));
    let nl = this.tail.indexOf("\n");
    while (nl >= 0) {
      let line = this.tail.slice(0, nl);
      if (line.endsWith("\r")) {
        line = line.slice(0, -1); // tolerate CRLF (SSE line terminators include \r\n)
      }
      this.lines.push(line);
      this.tail = this.tail.slice(nl + 1);
      nl = this.tail.indexOf("\n");
    }
    this.wake();
  }

  /** Server closed the stream (wx fail): recorded as a stream break, wake the waiter. */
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
        return null; // clean stream close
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
