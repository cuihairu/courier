// L2 Core transport abstraction (isomorphic with unity ITransport): each platform implements its own; the
// rest of the SDK holds zero platform references. Cocos Creator / miniprogram / Node swap in Transport
// implementations; FetchTransport is the default (requires WHATWG fetch: Cocos 3.x web/native JSB, WeChat base lib 2.10+).

export interface TransportRequest {
  readonly method: string;
  readonly url: string;
  readonly headers: Readonly<Record<string, string>>;
  readonly jsonBody?: string;
  readonly timeoutMs: number;
}

export interface TransportResponse {
  readonly statusCode: number;
  readonly headers: Readonly<Record<string, string>>;
  readonly body: string;
}

export interface Transport {
  send(request: TransportRequest): Promise<TransportResponse>;
}

const defaultTimeoutMs = 10000;

/** fetch adapter (the default implementation); timeouts via AbortSignal, network failures uniformly thrown as TypeError-shaped errors. */
export class FetchTransport implements Transport {
  private readonly fetchImpl: typeof fetch;

  constructor(fetchImpl?: typeof fetch) {
    this.fetchImpl = fetchImpl ?? globalThis.fetch.bind(globalThis);
  }

  async send(request: TransportRequest): Promise<TransportResponse> {
    const timeoutMs = request.timeoutMs > 0 ? request.timeoutMs : defaultTimeoutMs;
    let resp: Response;
    try {
      resp = await this.fetchImpl(request.url, {
        method: request.method,
        headers: request.headers,
        body: request.jsonBody,
        signal: AbortSignal.timeout(timeoutMs),
      });
    } catch (e) {
      // Network failure/timeout is normalized into TransportError (ApiClient maps it to COMMON_UNAVAILABLE and retries).
      throw new TransportError(e instanceof Error ? e.message : String(e));
    }
    const headers: Record<string, string> = {};
    resp.headers.forEach((v, k) => {
      headers[k.toLowerCase()] = v;
    });
    return { statusCode: resp.status, headers, body: await resp.text() };
  }
}

export class TransportError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "TransportError";
  }
}
