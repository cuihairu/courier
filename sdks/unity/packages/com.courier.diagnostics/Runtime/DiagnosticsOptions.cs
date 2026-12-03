// Optional diagnostics package configuration (contract diagnostics.md "configuration shape"). The four
// categories are isomorphic: enabled + endpoint; all off by default (zero-overhead: unconfigured = no-op).
namespace Courier.Diagnostics
{
    /// <summary>The four diagnostics capabilities (contract "four capabilities and the Provider ecosystem").</summary>
    public enum DiagnosticsCategory
    {
        Crash = 0,
        Trace = 1,
        Performance = 2,
        Analytics = 3,
    }

    /// <summary>Per-category switch: an empty endpoint is treated as unconfigured (contract: enabling always requires configuring the endpoint too).</summary>
    public sealed class DiagnosticsCategoryOptions
    {
        public bool Enabled;
        public string Endpoint;
    }

    /// <summary>Four independent switches, all off by default.</summary>
    public sealed class DiagnosticsOptions
    {
        public DiagnosticsCategoryOptions Crash = new DiagnosticsCategoryOptions();
        public DiagnosticsCategoryOptions Trace = new DiagnosticsCategoryOptions();
        public DiagnosticsCategoryOptions Performance = new DiagnosticsCategoryOptions();
        public DiagnosticsCategoryOptions Analytics = new DiagnosticsCategoryOptions();

        public DiagnosticsCategoryOptions Of(DiagnosticsCategory category)
        {
            switch (category)
            {
                case DiagnosticsCategory.Crash: return Crash;
                case DiagnosticsCategory.Trace: return Trace;
                case DiagnosticsCategory.Performance: return Performance;
                default: return Analytics;
            }
        }

        /// <summary>True when any category is effectively enabled (switch on and endpoint configured), i.e. instances must be created; otherwise all no-op.</summary>
        public bool AnyEnabled
        {
            get
            {
                for (var cat = DiagnosticsCategory.Crash; cat <= DiagnosticsCategory.Analytics; cat++)
                {
                    var o = Of(cat);
                    if (o.Enabled && !string.IsNullOrEmpty(o.Endpoint))
                    {
                        return true;
                    }
                }
                return false;
            }
        }
    }

    /// <summary>Resource context (injected by the host; uncollected fields stay null and are not serialized out).
    /// Sensitive API payloads never enter diagnostics collection (contract red line 5; this package has no such data path).</summary>
    public sealed class DiagnosticsResource
    {
        public string GameId;
        public string Env;
        public string Platform;
        public string AppVersion;
        public string EngineVersion;
        public string SessionId;
        public string OsVersion;
        public string DeviceModel;
    }
}
