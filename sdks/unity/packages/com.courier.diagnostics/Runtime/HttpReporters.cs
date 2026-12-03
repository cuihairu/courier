// Built-in direct-send implementation to our own endpoints (contract "reporting schema and data scope" wire).
// One request per item, v1 sends directly with no buffering; failures (network error/non-2xx) are dropped
// silently - diagnostics never harms the game (red line 6). Sentry / OTLP adapters are the integrator's.
using System.Collections.Generic;
using System.Text;
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;
using Newtonsoft.Json.Linq;

namespace Courier.Diagnostics
{
    // Common base for the four built-in reporters: fire-and-forget POST.
    abstract class HttpReporter
    {
        protected readonly ITransport Transport;
        protected readonly DiagnosticsResource Resource;
        protected readonly string Endpoint;

        protected HttpReporter(ITransport transport, DiagnosticsResource resource, string endpoint)
        {
            Transport = transport;
            Resource = resource;
            Endpoint = endpoint;
        }

        public static HttpReporter Create(DiagnosticsCategory category, ITransport transport,
            DiagnosticsResource resource, DiagnosticsCategoryOptions options)
        {
            switch (category)
            {
                case DiagnosticsCategory.Crash:
                    return new CrashReporter(transport, resource, options);
                case DiagnosticsCategory.Trace:
                    return new TraceReporter(transport, resource, options);
                case DiagnosticsCategory.Performance:
                    return new PerformanceReporter(transport, resource, options);
                default:
                    return new AnalyticsReporter(transport, resource, options);
            }
        }

        /// <summary>Runtime disable callback (clears the collection context; contract: disabling clears it).</summary>
        public virtual void OnDisabled() { }

        protected void Post(object payload)
        {
            PostRaw(Json.Serialize(payload));
        }

        // Task explicitly discarded: every exception is swallowed internally (network errors and non-2xx never reach the caller).
        protected void PostRaw(string json)
        {
            _ = SendAsync(json);
        }

        async Task SendAsync(string json)
        {
            try
            {
                var req = new TransportRequest
                {
                    Method = "POST",
                    Url = Endpoint,
                    JsonBody = json,
                    Headers = new Dictionary<string, string> { { "Content-Type", "application/json" } },
                    TimeoutMs = 10000,
                };
                await Transport.SendAsync(req, CancellationToken.None).ConfigureAwait(false);
                // 2xx = accepted (response body discarded); anything else drops this item - no retry, no caching (red line 6).
            }
            catch
            {
                // Network-layer exceptions are dropped silently: diagnostic data is expendable, the game is not.
            }
        }
    }

    // Crash / Error: 20-deep ring buffer of breadcrumbs, attached to and cleared with each report.
    sealed class CrashReporter : HttpReporter, ICrashDiagnostics
    {
        const int MaxBreadcrumbs = 20;
        readonly object _gate = new object();
        readonly Queue<string> _breadcrumbs = new Queue<string>();

        public CrashReporter(ITransport transport, DiagnosticsResource resource,
            DiagnosticsCategoryOptions options)
            : base(transport, resource, options.Endpoint) { }

        public void Breadcrumb(string text)
        {
            if (string.IsNullOrEmpty(text))
            {
                return;
            }
            lock (_gate)
            {
                _breadcrumbs.Enqueue(text);
                while (_breadcrumbs.Count > MaxBreadcrumbs)
                {
                    _breadcrumbs.Dequeue();
                }
            }
        }

        public void Report(string message, string stack, string traceId)
        {
            string[] crumbs;
            lock (_gate)
            {
                crumbs = _breadcrumbs.ToArray();
                _breadcrumbs.Clear(); // already sent out with this report
            }
            Post(new
            {
                Resource.SessionId,
                Resource.Platform,
                Resource.AppVersion,
                Resource.EngineVersion,
                Resource.OsVersion,
                Resource.DeviceModel,
                message,
                stack,
                breadcrumbs = crumbs,
                traceId,
            });
        }

        public override void OnDisabled()
        {
            lock (_gate)
            {
                _breadcrumbs.Clear();
            }
        }
    }

    // Trace: URLs record the path only, never the query (contract data scope); a span with an empty name is meaningless and dropped.
    sealed class TraceReporter : HttpReporter, ITraceDiagnostics
    {
        public TraceReporter(ITransport transport, DiagnosticsResource resource,
            DiagnosticsCategoryOptions options)
            : base(transport, resource, options.Endpoint) { }

        public void Span(string name, long durationMs, string path)
        {
            if (string.IsNullOrEmpty(name))
            {
                return;
            }
            Post(new
            {
                // fixed attribute set for resource; uncollected fields are not sent (contract: an absent field means unset).
                @resource = ResourceAttrs(),
                name,
                durationMs,
                path = StripQuery(path),
            });
        }

        static string StripQuery(string path)
        {
            if (string.IsNullOrEmpty(path))
            {
                return path;
            }
            var i = path.IndexOf('?');
            return i < 0 ? path : path.Substring(0, i);
        }

        // Fill the fixed set item by item (null fields stay off the wire).
        Dictionary<string, string> ResourceAttrs()
        {
            var attrs = new Dictionary<string, string> { { "service.name", "courier.sdk" } };
            if (Resource.GameId != null) attrs["courier.game_id"] = Resource.GameId;
            if (Resource.Env != null) attrs["courier.env"] = Resource.Env;
            if (Resource.Platform != null) attrs["platform"] = Resource.Platform;
            if (Resource.AppVersion != null) attrs["app.version"] = Resource.AppVersion;
            if (Resource.EngineVersion != null) attrs["engine.version"] = Resource.EngineVersion;
            return attrs;
        }
    }

    // Performance: the three registered metrics (contract metric-name registry), dimensions platform + app.version.
    sealed class PerformanceReporter : HttpReporter, IPerformanceDiagnostics
    {
        public PerformanceReporter(ITransport transport, DiagnosticsResource resource,
            DiagnosticsCategoryOptions options)
            : base(transport, resource, options.Endpoint) { }

        public void Startup(long ms) { Post(Metric("startup_duration_ms", ms)); }
        public void Jank(long ms) { Post(Metric("frame_jank_ms", ms)); }
        public void Rtt(long ms) { Post(Metric("network_rtt_ms", ms)); }

        object Metric(string metric, long value)
        {
            return new
            {
                metric,
                value,
                dims = new { Resource.Platform, Resource.AppVersion },
            };
        }
    }

    // Analytics: props are flattened, primitive types, at most 1KB per event; violations = caller misuse (throws argument error).
    // Property key names are registered by the integrator; the JObject is flattened as-is (no camelCase resolver, integrator keys untouched).
    sealed class AnalyticsReporter : HttpReporter, IAnalyticsDiagnostics
    {
        const int MaxEventName = 64;
        const int MaxBodyBytes = 1024;

        public AnalyticsReporter(ITransport transport, DiagnosticsResource resource,
            DiagnosticsCategoryOptions options)
            : base(transport, resource, options.Endpoint) { }

        public void Track(string eventName, IDictionary<string, object> props)
        {
            var name = eventName == null ? "" : eventName.Trim();
            if (name.Length < 1 || name.Length > MaxEventName)
            {
                throw new System.ArgumentException(
                    "eventName 须为 1-64 字符(修剪后),契约 diagnostics.md");
            }
            var body = new JObject { { "eventName", name } };
            if (!string.IsNullOrEmpty(Resource.SessionId))
            {
                body["sessionId"] = Resource.SessionId;
            }
            if (props != null)
            {
                foreach (var kv in props)
                {
                    if (string.IsNullOrEmpty(kv.Key))
                    {
                        throw new System.ArgumentException("props 键须非空,契约 diagnostics.md");
                    }
                    body[kv.Key] = ToToken(kv.Key, kv.Value);
                }
            }
            var json = body.ToString(Newtonsoft.Json.Formatting.None);
            if (Encoding.UTF8.GetByteCount(json) > MaxBodyBytes)
            {
                throw new System.ArgumentException(
                    "埋点单条总大小须 ≤ 1KB(含 eventName/sessionId/props),契约 diagnostics.md");
            }
            PostRaw(json); // already the finalized wire format (JObject keys as-is), no further resolver pass
        }

        // Primitive-type allowlist (string/bool/integer/float); anything else = caller misuse.
        static JToken ToToken(string key, object value)
        {
            if (value is string s) return new JValue(s);
            if (value is bool b) return new JValue(b);
            if (value is int || value is long || value is short || value is byte
                || value is uint || value is ulong || value is ushort || value is sbyte)
            {
                return new JValue(System.Convert.ToInt64(value));
            }
            if (value is double || value is float || value is decimal)
            {
                return new JValue(System.Convert.ToDouble(value));
            }
            throw new System.ArgumentException(
                "props 值仅原始类型(string/number/bool):键 " + key);
        }
    }
}
