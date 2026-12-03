// M3 App/Config domain DTOs (contract app.md, config.md Frozen v1). Wire camelCase mapping is handled
// uniformly by the Core Json resolver; items are arbitrary JSON values (returned as-is as JToken, the SDK does
// no secondary validation - integrator-side structural changes are caller misuse).
using System.Collections.Generic;
using Newtonsoft.Json;
using Newtonsoft.Json.Linq;

namespace Courier.Service
{
    /// <summary>Remote config snapshot: configVersion (hot-reload criterion) + the full key/value set matching the conditions.</summary>
    public sealed class AppConfigDto
    {
        public long ConfigVersion { get; set; }
        public Dictionary<string, JToken> Items { get; set; }
    }

    /// <summary>Branding assets: version (hot-reload criterion) + business fields passed through (ExtensionData
    /// collects the remaining keys, the SDK interprets none of them; fallback rules and consumption all live in the UI package).</summary>
    public sealed class BrandingDto
    {
        public long Version { get; set; }

        [JsonExtensionData]
        public IDictionary<string, JToken> Fields { get; set; }
    }

    /// <summary>Version check: forceUpdate = appVersion &lt; minVersion (decided server-side).</summary>
    public sealed class AppVersionDto
    {
        public string LatestVersion { get; set; }
        public string MinVersion { get; set; }
        public string UpdateUrl { get; set; }
        public bool ForceUpdate { get; set; }
    }

    /// <summary>Maintenance status: estimatedRecoveryAt/message optional (absent means null).</summary>
    public sealed class AppMaintenanceDto
    {
        public bool InMaintenance { get; set; }
        public string EstimatedRecoveryAt { get; set; }
        public string Message { get; set; }
    }

    /// <summary>Environment echo: initialization verification (diagnosing a wrongly-wired environment).</summary>
    public sealed class AppEnvironmentDto
    {
        public string GameId { get; set; }
        public string Env { get; set; }
    }
}
