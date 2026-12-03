// F62 mail client (contract mail.md Frozen v1). All three player-side endpoints use Bearer;
// the mail.updated push is a hint, the list is authoritative.
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;

namespace Courier.Service
{
    public sealed class MailService
    {
        const string Prefix = "/v1/mail";
        const string CodeCapabilityDisabled = "COMMON_CAPABILITY_DISABLED";

        readonly ApiClient _api;

        public MailService(ApiClient api) { _api = api; }

        /// <summary>My mail list (personal + global, newest first; 501 → null).</summary>
        public async Task<MailPageDto> ListAsync(int limit, string cursor, CancellationToken ct)
        {
            var path = Prefix + "?limit=" + limit;
            if (!string.IsNullOrEmpty(cursor)) { path += "&cursor=" + cursor; }
            return await SendOrDisabled<MailPageDto>("GET", path, null, ct).ConfigureAwait(false);
        }

        /// <summary>Mail detail; missing / not owned by this player → typed MAIL_NOT_FOUND.</summary>
        public async Task<MailDto> GetAsync(string mailId, CancellationToken ct)
        {
            return await SendOrDisabled<MailDto>("GET", Prefix + "/" + mailId, null, ct)
                .ConfigureAwait(false);
        }

        /// <summary>Claim the attachments (idempotent: claiming twice yields the same result, no double grant).</summary>
        public async Task<MailDto> ClaimAsync(string mailId, CancellationToken ct)
        {
            return await SendOrDisabled<MailDto>("POST", Prefix + "/" + mailId + "/claim",
                new object(), ct).ConfigureAwait(false);
        }

        async Task<T> SendOrDisabled<T>(string method, string path, object body,
            CancellationToken ct) where T : class
        {
            try
            {
                var json = await _api.SendAsync(method, path, body, true, ct).ConfigureAwait(false);
                return Json.Deserialize<T>(json);
            }
            catch (CourierException ex)
            {
                if (ex.Error.WireCode == CodeCapabilityDisabled) { return null; }
                throw;
            }
        }
    }
}
