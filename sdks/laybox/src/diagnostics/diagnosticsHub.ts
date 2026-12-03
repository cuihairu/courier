// Diagnostics facade (contract diagnostics.md "SDK-side interface semantics"; isomorphic to unity DiagnosticsHub).
// Where the zero-overhead philosophy lands: options null / transport null -> shared Disabled
// (zero instances, zero threads, zero queues); all-disabled options -> lightweight hub (behaves no-op, reporters lazily built,
// endpoint reserved for runtime enable); a category not enabled -> its property returns a shared no-op impl, no instance built.
// Runtime setEnabled: disable takes effect immediately (subsequent calls no-op, breadcrumbs cleared); enable requires the endpoint configured,
// without endpoint it stays no-op (contract: enabling the switch without an endpoint = off, enabling must configure the endpoint too).
import type { Transport } from "../core/transport.ts";
import {
  categoryOptionsOf,
  type DiagnosticsCategory,
  type DiagnosticsOptions,
  type DiagnosticsResource,
  newDiagnosticsOptions,
} from "./diagnosticsTypes.ts";
import { AnalyticsReporter, CrashReporter, PerformanceReporter, TraceReporter } from "./httpReporters.ts";

// ---- Unified SDK-side interfaces (contract "SDK-side interface semantics"; all fire-and-forget, non-blocking) ----

/** Crash / Error: error reporting + breadcrumbs (attached as context to the next report, ring of 20). */
export interface CrashDiagnostics {
  report(message: string, stack: string | null, traceId: string | null): void;
  breadcrumb(text: string): void;
}

/** Trace: reports finished spans; URL records only the path, never the query (contract data scope). */
export interface TraceDiagnostics {
  span(name: string, durationMs: number, path: string): void;
}

/** Performance: three registered metrics (startup/frame_jank/network_rtt, ms). */
export interface PerformanceDiagnostics {
  startup(ms: number): void;
  jank(ms: number): void;
  rtt(ms: number): void;
}

/** Analytics: event tracking; props are primitives only, ≤1KB per event (violations throw a parameter error, a caller bug). */
export interface AnalyticsDiagnostics {
  track(eventName: string, props: Record<string, string | number | boolean> | null): void;
}

// ---- no-op implementations (shared singletons; zero side effects) ----

const noopCrash: CrashDiagnostics = { report() {}, breadcrumb() {} };
const noopTrace: TraceDiagnostics = { span() {} };
const noopPerformance: PerformanceDiagnostics = { startup() {}, jank() {}, rtt() {} };
const noopAnalytics: AnalyticsDiagnostics = { track() {} };

function noopOf(category: DiagnosticsCategory): CrashDiagnostics | TraceDiagnostics | PerformanceDiagnostics | AnalyticsDiagnostics {
  switch (category) {
    case "crash": return noopCrash;
    case "trace": return noopTrace;
    case "performance": return noopPerformance;
    default: return noopAnalytics;
  }
}

type AnyReporter = CrashReporter | TraceReporter | PerformanceReporter | AnalyticsReporter;

export class DiagnosticsHub {
  /** All-disabled shared instance: every property is no-op (unconfigured means zero overhead). */
  static readonly Disabled: DiagnosticsHub = new DiagnosticsHub(null, null, null);

  private readonly transport: Transport | null;
  private readonly resource: DiagnosticsResource;
  private readonly options: DiagnosticsOptions; // copied as internal state (mutable at runtime)
  private readonly reporters: Record<string, AnyReporter | null> = {};

  private constructor(transport: Transport | null, options: DiagnosticsOptions | null, resource: DiagnosticsResource | null) {
    this.transport = transport;
    this.resource = resource ?? {};
    this.options = newDiagnosticsOptions();
    if (options != null) {
      // Copy as internal state (mutable via runtime setEnabled), never mutating the caller's config object;
      // a switch turned on without an endpoint = unconfigured (fails safe to zero).
      for (const category of Object.keys(this.options) as DiagnosticsCategory[]) {
        const o = categoryOptionsOf(options, category);
        const mine = categoryOptionsOf(this.options, category);
        mine.enabled = o.enabled && o.endpoint != null && o.endpoint !== "";
        mine.endpoint = o.endpoint;
      }
    }
  }

  /** Creates the diagnostics facade: unconfigured (options/transport null) -> shared Disabled instance;
   *  any other config (including all-disabled) builds a lightweight hub — behaves no-op, reporters lazily built at zero instances. */
  static create(options: DiagnosticsOptions | null, transport: Transport | null,
    resource: DiagnosticsResource | null): DiagnosticsHub {
    if (transport == null || options == null) {
      return DiagnosticsHub.Disabled;
    }
    return new DiagnosticsHub(transport, options, resource);
  }

  get crash(): CrashDiagnostics {
    return this.get("crash") as CrashDiagnostics;
  }

  get trace(): TraceDiagnostics {
    return this.get("trace") as TraceDiagnostics;
  }

  get performance(): PerformanceDiagnostics {
    return this.get("performance") as PerformanceDiagnostics;
  }

  get analytics(): AnalyticsDiagnostics {
    return this.get("analytics") as AnalyticsDiagnostics;
  }

  isEnabled(category: DiagnosticsCategory): boolean {
    return this.effective(category);
  }

  /** Runtime switch: disabling takes effect immediately (drops unsent context, v1 has no unsent buffer);
   *  enabling requires the endpoint configured, otherwise it stays off. */
  setEnabled(category: DiagnosticsCategory, enabled: boolean): void {
    const o = categoryOptionsOf(this.options, category);
    if (!enabled) {
      o.enabled = false;
      const reporter = this.reporters[category];
      if (reporter != null) {
        reporter.onDisabled(); // clears breadcrumbs and other collection context (contract: disabling clears everything)
      }
      return;
    }
    if (o.endpoint != null && o.endpoint !== "") {
      o.enabled = true;
    }
  }

  // Not enabled -> no-op implementation (shared, zero instance overhead); enabled -> lazily build the Http reporter.
  private get(category: DiagnosticsCategory): CrashDiagnostics | TraceDiagnostics | PerformanceDiagnostics | AnalyticsDiagnostics {
    if (!this.effective(category)) {
      return noopOf(category);
    }
    if (this.reporters[category] == null) {
      this.reporters[category] = this.buildReporter(category);
    }
    return this.reporters[category]!;
  }

  private buildReporter(category: DiagnosticsCategory): AnyReporter {
    const endpoint = categoryOptionsOf(this.options, category).endpoint as string;
    switch (category) {
      case "crash": return new CrashReporter(this.transport as Transport, this.resource, endpoint);
      case "trace": return new TraceReporter(this.transport as Transport, this.resource, endpoint);
      case "performance": return new PerformanceReporter(this.transport as Transport, this.resource, endpoint);
      default: return new AnalyticsReporter(this.transport as Transport, this.resource, endpoint);
    }
  }

  // Effectively enabled = switch on + endpoint present (Disabled hub is all false).
  private effective(category: DiagnosticsCategory): boolean {
    const o = categoryOptionsOf(this.options, category);
    return this.transport != null && o.enabled && o.endpoint != null && o.endpoint !== "";
  }
}
