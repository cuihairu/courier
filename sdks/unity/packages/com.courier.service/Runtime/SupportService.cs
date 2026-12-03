// M2 customer-support domain client (contract support.md: player-side tickets/messages/FAQ).
// Real-time awareness of agent replies rides the messages channel (see SseParser); when the channel closes, fetching the detail is the fallback.
using System.Threading;
using System.Threading.Tasks;
using Courier.Core;

namespace Courier.Service
{
    public sealed class SupportService
    {
        const string Prefix = "/v1/support/";
        readonly ApiClient _api;

        public SupportService(ApiClient api)
        {
            _api = api;
        }

        /// <summary>Create a ticket (category nullable = OTHER); throttled limits surface as typed RATE_LIMITED.</summary>
        public async Task<TicketDto> CreateTicketAsync(CreateTicketRequest request,
            CancellationToken ct)
        {
            var json = await _api.SendAsync("POST", Prefix + "tickets", request, true, ct)
                .ConfigureAwait(false);
            return Json.Deserialize<TicketDto>(json);
        }

        /// <summary>My ticket list (updatedAt descending).</summary>
        public async Task<PageDto<TicketDto>> ListTicketsAsync(int limit, string cursor,
            CancellationToken ct)
        {
            var path = Prefix + "tickets?limit=" + limit;
            if (!string.IsNullOrEmpty(cursor))
            {
                path += "&cursor=" + cursor;
            }
            var json = await _api.SendAsync("GET", path, null, true, ct)
                .ConfigureAwait(false);
            return Json.Deserialize<PageDto<TicketDto>>(json);
        }

        /// <summary>Ticket detail (ticket + messages ascending); not owned by the caller → typed SUPPORT_TICKET_NOT_FOUND.</summary>
        public async Task<TicketDetailDto> GetTicketAsync(string ticketId, CancellationToken ct)
        {
            var json = await _api.SendAsync("GET", Prefix + "tickets/" + ticketId, null, true, ct)
                .ConfigureAwait(false);
            return Json.Deserialize<TicketDetailDto>(json);
        }

        /// <summary>Append a player message; ticket CLOSED → typed SUPPORT_TICKET_CLOSED (409, not retried).</summary>
        public async Task<TicketMessageDto> AppendMessageAsync(string ticketId, string body,
            CancellationToken ct)
        {
            var json = await _api.SendAsync("POST", Prefix + "tickets/" + ticketId + "/messages",
                new AppendMessageRequest { Body = body }, true, ct).ConfigureAwait(false);
            return Json.Deserialize<TicketMessageDto>(json);
        }

        /// <summary>Request an attachment direct upload (v1.1): returns a short-lived presigned URL; the client PUTs straight to storage;
        /// over limit 409 SUPPORT_ATTACHMENT_LIMIT, oversized 413 SUPPORT_ATTACHMENT_TOO_LARGE,
        /// storage not configured 501 COMMON_CAPABILITY_DISABLED.</summary>
        public async Task<AttachmentUploadResult> RequestAttachmentUploadAsync(string ticketId,
            AttachmentUploadRequest request, CancellationToken ct)
        {
            var json = await _api.SendAsync("POST",
                Prefix + "tickets/" + ticketId + "/attachments", request, true, ct)
                .ConfigureAwait(false);
            return Json.Deserialize<AttachmentUploadResult>(json);
        }

        /// <summary>Submit a report (F45): the id is returned as soon as it is accepted; progress is never fed back to the reporter (anti-harassment design),
        /// and there is no query endpoint.</summary>
        public async Task<ReportResult> CreateReportAsync(ReportRequest request,
            CancellationToken ct)
        {
            var json = await _api.SendAsync("POST", Prefix + "reports", request, true, ct)
                .ConfigureAwait(false);
            return Json.Deserialize<ReportResult>(json);
        }

        /// <summary>My penalty list (F45, issuedAt descending; penalty verdicts and enforcement all happen on the admin face,
        /// this is a read-only projection).</summary>
        public async Task<PageDto<PenaltyDto>> ListPenaltiesAsync(int limit, string cursor,
            CancellationToken ct)
        {
            var path = Prefix + "penalties?limit=" + limit;
            if (!string.IsNullOrEmpty(cursor))
            {
                path += "&cursor=" + cursor;
            }
            var json = await _api.SendAsync("GET", path, null, true, ct).ConfigureAwait(false);
            return Json.Deserialize<PageDto<PenaltyDto>>(json);
        }

        /// <summary>Penalty detail (F45, includes appeal status); not owned by the caller / not found both surface as typed
        /// SUPPORT_PENALTY_NOT_FOUND (404, does not leak existence).</summary>
        public async Task<PenaltyDto> GetPenaltyAsync(string penaltyId, CancellationToken ct)
        {
            var json = await _api.SendAsync("GET", Prefix + "penalties/" + penaltyId, null, true, ct)
                .ConfigureAwait(false);
            return Json.Deserialize<PenaltyDto>(json);
        }

        /// <summary>Submit an appeal (F45): at most one in-flight appeal per penalty, a repeat → typed
        /// SUPPORT_APPEAL_EXISTS (409, not retried); the verdict is obtained by fetching the detail.</summary>
        public async Task<PenaltyDto> AppealPenaltyAsync(string penaltyId, CancellationToken ct)
        {
            var json = await _api.SendAsync("POST",
                Prefix + "penalties/" + penaltyId + "/appeal", null, true, ct)
                .ConfigureAwait(false);
            return Json.Deserialize<PenaltyDto>(json);
        }

        /// <summary>FAQ lookup (an empty keyword hit is the norm, not an error).</summary>
        public async Task<PageDto<FaqDto>> FaqAsync(string keyword, int limit,
            CancellationToken ct)
        {
            var path = Prefix + "faq?limit=" + limit;
            if (!string.IsNullOrEmpty(keyword))
            {
                path += "&keyword=" + System.Uri.EscapeDataString(keyword);
            }
            var json = await _api.SendAsync("GET", path, null, true, ct)
                .ConfigureAwait(false);
            return Json.Deserialize<PageDto<FaqDto>>(json);
        }
    }
}
