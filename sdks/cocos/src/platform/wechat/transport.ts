// L3 platform adaptation (WeChat minigame): Transport built on wx.request.
// Disconnects/timeouts are normalized into TransportError (per ApiClient's existing retry policy: mapped to COMMON_UNAVAILABLE
// with backoff retry, Retry-After takes precedence) — the reconnect strategy belongs to core, the adapter only does platform translation.
// wx parses JSON responses into objects by default: strings pass through as-is, objects are re-serialized (envelope parsing semantics unchanged).
import type { Transport, TransportRequest, TransportResponse } from "../../core/transport.ts";
import { TransportError } from "../../core/transport.ts";
import type { WxRequester } from "./wxApi.ts";

const defaultTimeoutMs = 10000;

export function createWechatTransport(wx: WxRequester): Transport {
  return {
    send(request: TransportRequest): Promise<TransportResponse> {
      const timeoutMs = request.timeoutMs > 0 ? request.timeoutMs : defaultTimeoutMs;
      return new Promise<TransportResponse>((resolve, reject) => {
        wx.request({
          url: request.url,
          method: request.method,
          header: { ...request.headers },
          data: request.jsonBody,
          timeout: timeoutMs,
          success(res) {
            const headers: Record<string, string> = {};
            for (const [k, v] of Object.entries(res.header ?? {})) {
              headers[k.toLowerCase()] = String(v);
            }
            const body = typeof res.data === "string"
              ? res.data
              : res.data === undefined || res.data === null ? "" : JSON.stringify(res.data);
            resolve({ statusCode: res.statusCode, headers, body });
          },
          fail(err) {
            // Network failure / timeout normalized (ApiClient maps it to COMMON_UNAVAILABLE for retry).
            reject(new TransportError(err.errMsg));
          },
        });
      });
    },
  };
}
