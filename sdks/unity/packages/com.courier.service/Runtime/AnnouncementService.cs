// M2 announcement-domain client (contract announcement.md: read-only projection for players).
// List/detail go through ApiClient (scope header, Bearer, envelope and retry all belong to L2).
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;

namespace Courier.Service
{
    public sealed class AnnouncementService
    {
        const string Prefix = "/v1/announcements";
        readonly ApiClient _api;
        readonly string _defaultLanguage;

        public AnnouncementService(ApiClient api, string defaultLanguage = null)
        {
            _api = api;
            _defaultLanguage = defaultLanguage;
        }

        /// <summary>List of visible announcements (paged; limit defaults to 20 and maxes at 100, cursor echoed back as nextCursor).</summary>
        public Task<PageDto<AnnouncementDto>> ListAsync(int limit, string cursor,
            CancellationToken ct)
        {
            return ListAsync(limit, cursor, null, ct);
        }

        /// <summary>List of visible announcements (v1.1 targeting): omitted query dimensions are not filtered; a detail
        /// filtered out -> typed ANNOUNCEMENT_NOT_FOUND.</summary>
        public async Task<PageDto<AnnouncementDto>> ListAsync(int limit, string cursor,
            AnnouncementQuery query, CancellationToken ct)
        {
            var path = "?limit=" + limit;
            if (!string.IsNullOrEmpty(cursor))
            {
                path += "&cursor=" + cursor;
            }
            if (query != null)
            {
                path += query.ToQueryString();
            }
            // F76 multilingual content: a configured locale is attached automatically as language (list only); an explicit
            // query.Language overrides it, and no configured locale attaches nothing (v1 behavior). Row language metadata does not match.
            if (string.IsNullOrEmpty(query?.Language) && !string.IsNullOrEmpty(_defaultLanguage))
            {
                path += "&language=" + _defaultLanguage;
            }
            var json = await _api.SendAsync("GET", Prefix + path, null, true, ct)
                .ConfigureAwait(false);
            return Json.Deserialize<PageDto<AnnouncementDto>>(json);
        }

        /// <summary>Announcement detail; invisible/absent -> typed ANNOUNCEMENT_NOT_FOUND (404, no retry).</summary>
        public async Task<AnnouncementDto> GetAsync(string announcementId, CancellationToken ct)
        {
            var json = await _api.SendAsync("GET", Prefix + "/" + announcementId, null, true, ct)
                .ConfigureAwait(false);
            return Json.Deserialize<AnnouncementDto>(json);
        }
    }
}
