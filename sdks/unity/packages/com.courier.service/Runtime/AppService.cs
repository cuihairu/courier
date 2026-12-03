// M3 app-status client (contract app.md Frozen v1). All three endpoints allow anonymous access (the status must
// stay queryable during maintenance); a 501 capability-not-wired response -> null (skip the version/maintenance
// checks and log in directly; the capability quietly does not exist). 503 APP_MAINTENANCE / 426
// APP_VERSION_UNSUPPORTED are thrown typed by ApiClient (envelope-registered); caller routes to the maintenance/update page.
using System;
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;

namespace Courier.Service
{
    public sealed class AppService
    {
        const string Prefix = "/v1/app";
        const string CodeCapabilityDisabled = "COMMON_CAPABILITY_DISABLED";

        readonly ApiClient _api;

        public AppService(ApiClient api)
        {
            _api = api;
        }

        /// <summary>Version check: reporting appVersion participates in the forceUpdate decision (omitted = not judged);
        /// platform optional. forceUpdate=true directs the user to update (protected operations are blocked server-side with 426).</summary>
        public async Task<AppVersionDto> CheckUpdateAsync(string appVersion, string platform,
            CancellationToken ct)
        {
            var query = "";
            if (!string.IsNullOrEmpty(appVersion))
            {
                query += "&appVersion=" + Uri.EscapeDataString(appVersion);
            }
            if (!string.IsNullOrEmpty(platform))
            {
                query += "&platform=" + Uri.EscapeDataString(platform);
            }
            if (query.Length > 0)
            {
                query = "?" + query.Substring(1);
            }
            return await SendOrDisabled<AppVersionDto>("GET", Prefix + "/version" + query, ct)
                .ConfigureAwait(false);
        }

        /// <summary>Maintenance status query: the data source for the maintenance page; estimatedRecoveryAt drives the polling cadence.</summary>
        public async Task<AppMaintenanceDto> CheckMaintenanceAsync(CancellationToken ct)
        {
            return await SendOrDisabled<AppMaintenanceDto>("GET", Prefix + "/maintenance", ct)
                .ConfigureAwait(false);
        }

        /// <summary>Environment echo: after initialization, verifies the scope matches the gateway (diagnosing a wrongly-wired environment).</summary>
        public async Task<AppEnvironmentDto> GetEnvironmentAsync(CancellationToken ct)
        {
            return await SendOrDisabled<AppEnvironmentDto>("GET", Prefix + "/environment", ct)
                .ConfigureAwait(false);
        }

        // App-domain degradation: a 501 capability-off response -> null (not-enabled state, skip the checks and log in directly).
        async Task<T> SendOrDisabled<T>(string method, string path, CancellationToken ct)
            where T : class
        {
            try
            {
                var json = await _api.SendAsync(method, path, null, false, ct)
                    .ConfigureAwait(false);
                return Json.Deserialize<T>(json);
            }
            catch (CourierException ex)
            {
                if (ex.Error.WireCode == CodeCapabilityDisabled)
                {
                    return null;
                }
                throw;
            }
        }
    }
}
