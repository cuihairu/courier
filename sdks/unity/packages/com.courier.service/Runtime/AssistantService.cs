// M4 assistant client (contract assistant.md Frozen v1). POST /v1/assistant/query (always Bearer).
// No match is not an error: a matched=false result object is returned and the UI steers to a human agent;
// a 501 capability-not-wired response -> null (hide the assistant entry, the capability quietly does not exist); no local cache (ad-hoc query).
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;

namespace Courier.Service
{
    public sealed class AssistantService
    {
        const string Prefix = "/v1/assistant";
        const string CodeCapabilityDisabled = "COMMON_CAPABILITY_DISABLED";

        readonly ApiClient _api;

        public AssistantService(ApiClient api)
        {
            _api = api;
        }

        /// <summary>Ask a question (1-500 characters; empty/overlong = caller misuse, server returns 400).
        /// No match -> Matched=false + SuggestTransfer=true; the UI uses this to call the Support domain and file a human-agent ticket.</summary>
        public async Task<AssistantQueryDto> QueryAsync(string text, CancellationToken ct)
        {
            try
            {
                var json = await _api.SendAsync("POST", Prefix + "/query",
                    new QueryRequest { Text = text }, true, ct).ConfigureAwait(false);
                return Json.Deserialize<AssistantQueryDto>(json);
            }
            catch (CourierException ex)
            {
                if (ex.Error.WireCode == CodeCapabilityDisabled)
                {
                    return null; // contract: capability not wired -> hide the assistant entry
                }
                throw; // argument/rate-limit/network errors propagate to the caller as usual
            }
        }

        sealed class QueryRequest
        {
            public string Text { get; set; }
        }
    }
}
