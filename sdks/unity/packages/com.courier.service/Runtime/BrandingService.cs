// M3 branding client (contract branding.md Frozen v1). The SDK passes raw JSON through -- no interpretation,
// no rendering, no cache policy (caching belongs to the host/platform adapter); fallback rules and consumption all live in the UI package.
// 501 capability not wired → null (UI all defaults, Courier's own mark as fallback).
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;

namespace Courier.Service
{
    public sealed class BrandingService
    {
        const string Path = "/v1/app/branding";
        const string CodeCapabilityDisabled = "COMMON_CAPABILITY_DISABLED";

        readonly ApiClient _api;

        public BrandingService(ApiClient api)
        {
            _api = api;
        }

        /// <summary>Last successful fetch; null = never fetched.</summary>
        public BrandingDto Cached { get; private set; }

        /// <summary>Fetch branding assets (anonymous access is allowed: the login page must show branding; version + business fields).</summary>
        public async Task<BrandingDto> FetchAsync(CancellationToken ct)
        {
            try
            {
                var json = await _api.SendAsync("GET", Path, null, false, ct)
                    .ConfigureAwait(false);
                var dto = Json.Deserialize<BrandingDto>(json);
                Cached = dto;
                return dto;
            }
            catch (CourierException ex)
            {
                if (ex.Error.WireCode == CodeCapabilityDisabled)
                {
                    return null; // contract: not-enabled state, UI all defaults
                }
                throw;
            }
        }

        /// <summary>Refetch predicate after the branding.updated event arrives: refetch only when the event version differs
        /// from the cached one (same → ignore, no re-render); never fetched → always refetch.</summary>
        public bool NeedsRefetch(long eventVersion)
        {
            return Cached == null || Cached.Version != eventVersion;
        }
    }
}
