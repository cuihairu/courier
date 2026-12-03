// M3 remote config client (contract config.md Frozen v1).
// Client requirements: fetch on startup/foreground; on a config.updated event decide via NeedsRefetch
// whether to refetch (same version = ignore); a failed refetch keeps the cache (config is an accelerator, not a dependency).
using System;
using System.Collections.Generic;
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;
using Newtonsoft.Json.Linq;

namespace Courier.Service
{
    public sealed class AppConfigService
    {
        const string Path = "/v1/app/config";
        const string CodeCapabilityDisabled = "COMMON_CAPABILITY_DISABLED";

        readonly ApiClient _api;

        public AppConfigService(ApiClient api)
        {
            _api = api;
        }

        /// <summary>Last successful fetch (cache); null = never fetched.</summary>
        public AppConfigDto Cached { get; private set; }

        /// <summary>Fetches the full key/value set matching the current conditions (platform/appVersion/region optional;
        /// omitted dimensions do not filter). A 501 capability-not-wired response -> empty result (v0 + empty items, so the
        /// integrator falls back to built-in defaults instead of entering an error path).</summary>
        public async Task<AppConfigDto> FetchAsync(string platform, string appVersion,
            string region, CancellationToken ct)
        {
            var query = "";
            if (!string.IsNullOrEmpty(platform))
            {
                query += "&platform=" + UriEscape(platform);
            }
            if (!string.IsNullOrEmpty(appVersion))
            {
                query += "&appVersion=" + UriEscape(appVersion);
            }
            if (!string.IsNullOrEmpty(region))
            {
                query += "&region=" + UriEscape(region);
            }
            if (query.Length > 0)
            {
                query = "?" + query.Substring(1);
            }
            try
            {
                var json = await _api.SendAsync("GET", Path + query, null, true, ct)
                    .ConfigureAwait(false);
                var snapshot = Json.Deserialize<AppConfigDto>(json);
                Cached = snapshot;
                return snapshot;
            }
            catch (CourierException ex)
            {
                if (ex.Error.WireCode == CodeCapabilityDisabled)
                {
                    return new AppConfigDto
                    {
                        ConfigVersion = 0,
                        Items = new Dictionary<string, JToken>(),
                    };
                }
                throw; // other errors (auth/rate limit/network) propagate as usual
            }
        }

        /// <summary>Refetch criterion after a config.updated event: refetch only when the event version differs from
        /// the cache (same = ignore, no re-render); never fetched before -> always refetch.</summary>
        public bool NeedsRefetch(long eventConfigVersion)
        {
            return Cached == null || Cached.ConfigVersion != eventConfigVersion;
        }

        /// <summary>Gets a value and converts it to the target type; missing key -> false. A type mismatch throws a
        /// Newtonsoft exception (caller misuse: the SDK returns raw JSON values without re-validating).</summary>
        public bool TryGet<T>(string key, out T value)
        {
            value = default;
            if (Cached == null || Cached.Items == null ||
                !Cached.Items.TryGetValue(key, out var token))
            {
                return false;
            }
            value = token.ToObject<T>();
            return true;
        }

        static string UriEscape(string v)
        {
            return Uri.EscapeDataString(v);
        }
    }
}
