// L3 platform adapter (WeChat miniprogram): the wx.request implementation of Transport.
// Disconnections/timeouts normalize into TransportError (ApiClient's existing retry rule: mapped to COMMON_UNAVAILABLE
// with backoff retry, Retry-After first) -- reconnect policy belongs to core, the adapter only does
// platform translation. wx parses JSON responses into objects by default: strings pass through, objects are re-serialized.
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
            // Network failure/timeout normalized (ApiClient maps it to COMMON_UNAVAILABLE retry).
            reject(new TransportError(err.errMsg));
          },
        });
      });
    },
  };
}
