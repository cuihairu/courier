// Built-in direct-send implementation to first-party endpoints (contract "reporting schema and data scope" wire; isomorphic to unity HttpReporters).
// One request per event, v1 sends directly without buffering; failures (network error / non-2xx) are silently dropped — diagnostics never bite back into the game (red line 6).
// Sentry / OTLP adapters are wired by integrators against the same interface with their ecosystem SDKs, not here.
import type { Transport, TransportRequest } from "../core/transport.ts";
import type { DiagnosticsResource } from "./diagnosticsTypes.ts";

/** One request per event, fire-and-forget: request tracing lives in transport, every exception is swallowed locally. */
export class HttpReporterBase {
  protected readonly transport: Transport;
  protected readonly resource: DiagnosticsResource;
  protected readonly endpoint: string;

  constructor(transport: Transport, resource: DiagnosticsResource, endpoint: string) {
    this.transport = transport;
    this.resource = resource;
    this.endpoint = endpoint;
  }

  /** Runtime-disable callback (clears collection context; contract: disabling clears everything). */
  onDisabled(): void {}

  protected post(payload: Record<string, unknown>): void {
    this.postRaw(JSON.stringify(payload));
  }

  // Explicitly discarded task: swallows every exception internally (network error / non-2xx never bite the caller).
  protected postRaw(json: string): void {
    void this.sendAsync(json).catch(() => {});
  }

  private async sendAsync(json: string): Promise<void> {
    const request: TransportRequest = {
      method: "POST",
      url: this.endpoint,
      headers: { "Content-Type": "application/json" },
      jsonBody: json,
      timeoutMs: 10000,
    };
    await this.transport.send(request);
    // 2xx = accepted (response body discarded); anything else drops the event — no retry, no cache (red line 6).
  }
}

// Crash / Error: breadcrumb ring of 20, attached with each report and then cleared.
export class CrashReporter extends HttpReporterBase {
  static readonly MaxBreadcrumbs = 20;
  private breadcrumbs: string[] = [];

  breadcrumb(text: string): void {
    if (text == null || text === "") {
      return;
    }
    this.breadcrumbs.push(text);
    while (this.breadcrumbs.length > CrashReporter.MaxBreadcrumbs) {
      this.breadcrumbs.shift();
    }
  }

  report(message: string, stack: string | null, traceId: string | null): void {
    const crumbs = this.breadcrumbs;
    this.breadcrumbs = []; // already sent with this report
    // Defaulted fields are simply not sent (contract "nulls and enums").
    const payload: Record<string, unknown> = { message, stack, breadcrumbs: crumbs };
    if (this.resource.sessionId != null) payload.sessionId = this.resource.sessionId;
    if (this.resource.platform != null) payload.platform = this.resource.platform;
    if (this.resource.appVersion != null) payload.appVersion = this.resource.appVersion;
    if (this.resource.engineVersion != null) payload.engineVersion = this.resource.engineVersion;
    if (this.resource.osVersion != null) payload.osVersion = this.resource.osVersion;
    if (this.resource.deviceModel != null) payload.deviceModel = this.resource.deviceModel;
    if (traceId != null) payload.traceId = traceId;
    this.post(payload);
  }

  override onDisabled(): void {
    this.breadcrumbs = []; // cleared on disable (contract red line 4)
  }
}

// Trace: URL records only the path, never the query (contract data scope); empty span names are meaningless, dropped.
export class TraceReporter extends HttpReporterBase {
  span(name: string, durationMs: number, path: string): void {
    if (name == null || name === "") {
      return;
    }
    this.post({
      // Fixed resource attribute set; uncollected fields stay off the wire (contract: absent field means unset).
      resource: resourceAttrs(this.resource),
      name,
      durationMs,
      path: stripQuery(path),
    });
  }
}

function stripQuery(path: string): string {
  if (path == null || path === "") {
    return path;
  }
  const i = path.indexOf("?");
  return i < 0 ? path : path.slice(0, i);
}

// Fill each field of the fixed set (null fields stay off the wire).
function resourceAttrs(resource: DiagnosticsResource): Record<string, string> {
  const attrs: Record<string, string> = { "service.name": "courier.sdk" };
  if (resource.gameId != null) attrs["courier.game_id"] = resource.gameId;
  if (resource.env != null) attrs["courier.env"] = resource.env;
  if (resource.platform != null) attrs["platform"] = resource.platform;
  if (resource.appVersion != null) attrs["app.version"] = resource.appVersion;
  if (resource.engineVersion != null) attrs["engine.version"] = resource.engineVersion;
  return attrs;
}

// Performance: three registered metrics (contract metric-name registry), dimensions platform + appVersion.
export class PerformanceReporter extends HttpReporterBase {
  startup(ms: number): void {
    this.post(metric("startup_duration_ms", ms, this.resource));
  }

  jank(ms: number): void {
    this.post(metric("frame_jank_ms", ms, this.resource));
  }

  rtt(ms: number): void {
    this.post(metric("network_rtt_ms", ms, this.resource));
  }
}

function metric(name: string, value: number, resource: DiagnosticsResource): Record<string, unknown> {
  const dims: Record<string, string> = {};
  if (resource.platform != null) dims.platform = resource.platform;
  if (resource.appVersion != null) dims.appVersion = resource.appVersion;
  return { metric: name, value, dims };
}

const MaxEventName = 64;
const MaxBodyBytes = 1024;
const encoder = new TextEncoder();

// Analytics: props flattened, primitive types (string/number/bool), ≤1KB per event;
// violations = caller bug (throw a parameter error, no silent truncation). Prop keys are registered by the integrator and flattened as-is, never rewritten.
export class AnalyticsReporter extends HttpReporterBase {
  track(eventName: string, props: Record<string, string | number | boolean> | null): void {
    const name = eventName == null ? "" : eventName.trim();
    if (name.length < 1 || name.length > MaxEventName) {
      throw new Error("eventName 须为 1-64 字符(修剪后),契约 diagnostics.md");
    }
    const payload: Record<string, unknown> = { eventName: name };
    if (this.resource.sessionId != null) {
      payload.sessionId = this.resource.sessionId;
    }
    if (props != null) {
      for (const key of Object.keys(props)) {
        if (key === "") {
          throw new Error("props 键须非空,契约 diagnostics.md");
        }
        const value = props[key];
        // Runtime type check on values: TS types are erased under erasable syntax, so contract constraints must land at runtime.
        if (typeof value !== "string" && typeof value !== "number" && typeof value !== "boolean") {
          throw new Error("props 值须为 string/number/boolean,契约 diagnostics.md");
        }
        payload[key] = value; // flatten with the original key (no camelCase rewriting)
      }
    }
    const json = JSON.stringify(payload);
    if (encoder.encode(json).length > MaxBodyBytes) {
      throw new Error("埋点单条总大小须 ≤ 1KB(含 eventName/sessionId/props),契约 diagnostics.md");
    }
    this.postRaw(json);
  }
}
