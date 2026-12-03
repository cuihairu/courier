// Diagnostics facade (contract diagnostics.md "SDK-side interface semantics").
// Where the zero-overhead philosophy lands: options null / transport null -> return the shared Disabled
// (zero instances, zero threads, zero queues); all-off options -> lightweight hub (no-op behavior, reporters
// still built lazily, endpoints retained for runtime enablement); category disabled -> that property returns the shared no-op.
// Runtime SetEnabled: disabling takes effect immediately (later calls no-op, breadcrumbs cleared); enabling
// requires an endpoint configured, otherwise it stays disabled (contract: an endpoint alone is not enabled).
using System;
using Courier.Core;

namespace Courier.Diagnostics
{
    public sealed class DiagnosticsHub
    {
        /// <summary>Shared all-off instance: every property is a no-op (unconfigured means zero overhead).</summary>
        public static readonly DiagnosticsHub Disabled = new DiagnosticsHub(null, null, null);

        readonly ITransport _transport;
        readonly DiagnosticsResource _resource;
        readonly DiagnosticsCategoryOptions[] _options; // indexed by (int)category, mutable at runtime
        readonly HttpReporter[] _reporters;             // built lazily: not instantiated until enabled

        DiagnosticsHub(ITransport transport, DiagnosticsOptions options, DiagnosticsResource resource)
        {
            _transport = transport;
            _resource = resource ?? new DiagnosticsResource();
            _options = new DiagnosticsCategoryOptions[4];
            _reporters = new HttpReporter[4];
            for (var i = 0; i < 4; i++)
            {
                var o = options != null ? options.Of((DiagnosticsCategory)i) : null;
                // Copy into internal state (mutable at runtime via SetEnabled); the caller's options object is not modified;
                // switch on but no endpoint configured counts as unconfigured (safe-side zeroing).
                _options[i] = new DiagnosticsCategoryOptions
                {
                    Enabled = o != null && o.Enabled && !string.IsNullOrEmpty(o.Endpoint),
                    Endpoint = o != null ? o.Endpoint : null,
                };
            }
        }

        /// <summary>Creates the diagnostics facade: unconfigured (options/transport null) -> the shared Disabled instance;
        /// any other configuration (including all-off) builds a lightweight hub - no-op behavior, reporters lazily built.</summary>
        public static DiagnosticsHub Create(DiagnosticsOptions options, ITransport transport,
            DiagnosticsResource resource)
        {
            if (transport == null || options == null)
            {
                return Disabled;
            }
            return new DiagnosticsHub(transport, options, resource);
        }

        public ICrashDiagnostics Crash { get { return Get<ICrashDiagnostics>(DiagnosticsCategory.Crash); } }
        public ITraceDiagnostics Trace { get { return Get<ITraceDiagnostics>(DiagnosticsCategory.Trace); } }
        public IPerformanceDiagnostics Performance { get { return Get<IPerformanceDiagnostics>(DiagnosticsCategory.Performance); } }
        public IAnalyticsDiagnostics Analytics { get { return Get<IAnalyticsDiagnostics>(DiagnosticsCategory.Analytics); } }

        public bool IsEnabled(DiagnosticsCategory category)
        {
            return Effective(category);
        }

        /// <summary>Runtime switch: disabling takes effect immediately (discards unreported context; v1 has no
        /// unreported buffer); enabling requires an endpoint configured, otherwise it stays disabled.</summary>
        public void SetEnabled(DiagnosticsCategory category, bool enabled)
        {
            var o = _options[(int)category];
            if (!enabled)
            {
                o.Enabled = false;
                var r = _reporters[(int)category];
                if (r != null)
                {
                    r.OnDisabled(); // drop collection context such as breadcrumbs (contract: disabling clears it)
                }
                return;
            }
            if (!string.IsNullOrEmpty(o.Endpoint))
            {
                o.Enabled = true;
            }
        }

        // not enabled -> no-op implementation (shared, zero instance overhead); enabled -> lazily build the Http reporter.
        T Get<T>(DiagnosticsCategory category) where T : class
        {
            if (!Effective(category))
            {
                return Noop(category) as T;
            }
            if (_reporters[(int)category] == null)
            {
                _reporters[(int)category] = HttpReporter.Create(category, _transport, _resource,
                    _options[(int)category]);
            }
            return (T)(object)_reporters[(int)category];
        }

        // Effectively enabled = switch on + endpoint present (all false on the Disabled hub).
        bool Effective(DiagnosticsCategory category)
        {
            var o = _options[(int)category];
            return _transport != null && o.Enabled && !string.IsNullOrEmpty(o.Endpoint);
        }

        static object Noop(DiagnosticsCategory category)
        {
            switch (category)
            {
                case DiagnosticsCategory.Crash: return NoopCrash.Instance;
                case DiagnosticsCategory.Trace: return NoopTrace.Instance;
                case DiagnosticsCategory.Performance: return NoopPerformance.Instance;
                default: return NoopAnalytics.Instance;
            }
        }
    }

    // ---- Unified SDK-side interfaces (contract "SDK-side interface semantics"; all fire-and-forget, non-blocking) ----

    /// <summary>Crash / Error: error reporting + breadcrumbs (attached as context for the next report, 20-deep ring buffer).</summary>
    public interface ICrashDiagnostics
    {
        void Report(string message, string stack, string traceId);
        void Breadcrumb(string text);
    }

    /// <summary>Trace: reports finished spans; URLs record the path only, never the query (contract data scope).</summary>
    public interface ITraceDiagnostics
    {
        void Span(string name, long durationMs, string path);
    }

    /// <summary>Performance: the three registered metrics (startup/frame_jank/network_rtt, in ms).</summary>
    public interface IPerformanceDiagnostics
    {
        void Startup(long ms);
        void Jank(long ms);
        void Rtt(long ms);
    }

    /// <summary>Analytics: tracking events; props are primitive types only, at most 1KB per event (violations throw an argument error; caller misuse).</summary>
    public interface IAnalyticsDiagnostics
    {
        void Track(string eventName, System.Collections.Generic.IDictionary<string, object> props);
    }

    // ---- no-op implementations (shared singletons; zero side effects) ----

    sealed class NoopCrash : ICrashDiagnostics
    {
        public static readonly NoopCrash Instance = new NoopCrash();
        NoopCrash() { }
        public void Report(string message, string stack, string traceId) { }
        public void Breadcrumb(string text) { }
    }

    sealed class NoopTrace : ITraceDiagnostics
    {
        public static readonly NoopTrace Instance = new NoopTrace();
        NoopTrace() { }
        public void Span(string name, long durationMs, string path) { }
    }

    sealed class NoopPerformance : IPerformanceDiagnostics
    {
        public static readonly NoopPerformance Instance = new NoopPerformance();
        NoopPerformance() { }
        public void Startup(long ms) { }
        public void Jank(long ms) { }
        public void Rtt(long ms) { }
    }

    sealed class NoopAnalytics : IAnalyticsDiagnostics
    {
        public static readonly NoopAnalytics Instance = new NoopAnalytics();
        NoopAnalytics() { }
        public void Track(string eventName, System.Collections.Generic.IDictionary<string, object> props) { }
    }
}
