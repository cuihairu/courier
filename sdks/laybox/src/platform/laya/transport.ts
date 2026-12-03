// L3 platform adaptation (Layabox): XMLHttpRequest implementation of Transport. Request headers pass through, response headers
// are lowercase-normalized, timeouts go through xhr.timeout, and network failures normalize to TransportError following core's existing
// retry stance — reconnection policy belongs to core.
import type { Transport, TransportRequest, TransportResponse } from "../../core/transport.ts";
import { TransportError } from "../../core/transport.ts";
import type { XhrFactory } from "./layaApi.ts";

export function createLayaboxTransport(factory: XhrFactory): Transport {
  return {
    send(request: TransportRequest): Promise<TransportResponse> {
      const xhr = factory();
      return new Promise<TransportResponse>((resolve, reject) => {
        xhr.open(request.method, request.url);
        for (const name of Object.keys(request.headers)) {
          xhr.setRequestHeader(name, request.headers[name]);
        }
        xhr.timeout = request.timeoutMs > 0 ? request.timeoutMs : 0; // 0 = no timeout
        xhr.onload = () => {
          resolve({
            statusCode: xhr.status,
            headers: parseHeaders(xhr.getAllResponseHeaders()),
            body: xhr.responseText ?? "",
          });
        };
        xhr.onerror = () => reject(new TransportError("xhr network error"));
        xhr.ontimeout = () => reject(new TransportError("xhr timeout"));
        xhr.send(request.jsonBody ?? null);
      });
    },
  };
}

/** Raw response headers ("\r\n"-separated "name: value") -> lowercase-key mapping. */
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
