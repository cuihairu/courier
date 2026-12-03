// M2 service-domain DTO (contracts announcement.md / support.md Frozen v1.1).
// wire camelCase and field semantics align one-to-one with gateway responses; nullable = contract optional field omitted.
using System.Collections.Generic;

namespace Courier.Service
{
    /// <summary>Announcement (contract data model; severity is an uppercase enum string).</summary>
    public sealed class AnnouncementDto
    {
        public string Id { get; set; }
        public string Title { get; set; }
        public string Body { get; set; }
        public string Severity { get; set; }
        public string StartAt { get; set; }
        public string EndAt { get; set; }
        public string PublishedAt { get; set; }
        public Dictionary<string, List<string>> Filters { get; set; } // targeting filters (v1.1; omitted = visible to everyone)
        public string Language { get; set; } // language-declaration metadata (F76, RFC 5646; not used for matching, read-back only)
        public string GroupKey { get; set; } // same-content multi-language group key (F76; not interpreted by clients, for dedup-style product logic only)
    }

    /// <summary>List targeting parameters (v1.1): omitted dimensions are not filtered; values must exactly match the published filters dimension values.</summary>
    public sealed class AnnouncementQuery
    {
        public string Platform { get; set; }
        public string AppVersion { get; set; }
        public string Region { get; set; }
        public string Language { get; set; }

        internal string ToQueryString()
        {
            var sb = new System.Text.StringBuilder();
            Append(sb, "platform", Platform);
            Append(sb, "appVersion", AppVersion);
            Append(sb, "region", Region);
            Append(sb, "language", Language);
            return sb.ToString();
        }

        static void Append(System.Text.StringBuilder sb, string key, string value)
        {
            if (string.IsNullOrEmpty(value))
            {
                return;
            }
            sb.Append('&').Append(key).Append('=').Append(System.Uri.EscapeDataString(value));
        }
    }

    /// <summary>Pagination (items + nextCursor; empty string = last page, contract primitives.md).</summary>
    public sealed class PageDto<T>
    {
        public List<T> Items { get; set; }
        public string NextCursor { get; set; }

        public bool IsLastPage { get { return string.IsNullOrEmpty(NextCursor); } }
    }

    /// <summary>Ticket (status OPEN/REPLIED/CLOSED).</summary>
    public sealed class TicketDto
    {
        public string Id { get; set; }
        public string Title { get; set; }
        public string Status { get; set; }
        public string Category { get; set; }
        public string CreatedAt { get; set; }
        public string UpdatedAt { get; set; }
        public Dictionary<string, object> Context { get; set; } // server-side zero-interpretation passthrough (v1.1)
    }

    /// <summary>Ticket message (senderType: PLAYER/AGENT/SYSTEM, createdAt ascending).</summary>
    public sealed class TicketMessageDto
    {
        public string SenderType { get; set; }
        public string Body { get; set; }
        public string CreatedAt { get; set; }
    }

    /// <summary>Ticket attachment (contract support.md v1.1 detail attachments[] item; never returns the server-side storage path).</summary>
    public sealed class TicketAttachmentDto
    {
        public string Id { get; set; }
        public string FileName { get; set; }
        public string ContentType { get; set; }
        public long SizeBytes { get; set; }
        public string Kind { get; set; }        // IMAGE / LOG / OTHER, nullable
        public string CreatedAt { get; set; }
        public string DownloadUrl { get; set; } // presigned, short-lived; storage returns 404 until the direct upload completes
    }

    /// <summary>Ticket detail (ticket + messages + attachments, attachments createdAt ascending).</summary>
    public sealed class TicketDetailDto
    {
        public TicketDto Ticket { get; set; }
        public List<TicketMessageDto> Messages { get; set; }
        public List<TicketAttachmentDto> Attachments { get; set; } // v1.1 additive extension
    }

    /// <summary>FAQ knowledge entry.</summary>
    public sealed class FaqDto
    {
        public string Id { get; set; }
        public string Question { get; set; }
        public string Answer { get; set; }
        public List<string> Keywords { get; set; }
    }

    /// <summary>Create-ticket request (POST /support/tickets; category defaults to OTHER). Context is a v1.1
    /// open-set map: keys 1–32 chars of [a-zA-Z0-9_.], ≤10 keys, values string/number/boolean ≤256 chars,
    /// whole ≤1KiB; passed through with zero server-side interpretation back into ticket.context.</summary>
    /// <summary>Attachment direct-upload request (v1.1; fileName 1–255 chars, contentType must be in the allowlist,
    /// sizeBytes ≤ 10 MiB).</summary>
    public sealed class AttachmentUploadRequest
    {
        public string FileName { get; set; }
        public string ContentType { get; set; }
        public long SizeBytes { get; set; }
        public string Kind { get; set; } // IMAGE / LOG / OTHER, nullable
    }

    /// <summary>Attachment direct-upload response (v1.1): the client uploads straight to storage via uploadUrl, bypassing the gateway.</summary>
    public sealed class AttachmentUploadResult
    {
        public string AttachmentId { get; set; }
        public string UploadUrl { get; set; }
        public string Method { get; set; } // PUT
        public Dictionary<string, string> Headers { get; set; }
        public string ExpiresAt { get; set; }
    }

    /// <summary>Report request (F45): targetType PLAYER/MESSAGE/TICKET (open set), reason
    /// CHEATING/ABUSE/SPAM/INAPPROPRIATE/OTHER; detail ≤1000 chars.</summary>
    public sealed class ReportRequest
    {
        public string TargetType { get; set; }
        public string TargetId { get; set; }
        public string Reason { get; set; }
        public string Detail { get; set; } // nullable; omitted keys are not sent
    }

    /// <summary>Report acceptance response (F45): id only — report progress is never fed back to the reporter (anti-harassment design).</summary>
    public sealed class ReportResult
    {
        public string Id { get; set; }
    }

    /// <summary>Appeal status (F45; the verdict happens on the admin face, results are pull-based).</summary>
    public sealed class AppealDto
    {
        public string State { get; set; } // PENDING / ACCEPTED / REJECTED
        public string SubmittedAt { get; set; }
        public string DecidedAt { get; set; } // nullable
    }

    /// <summary>Penalty projection (F45): type is an open set, clients tolerate unknowns; reason is player-facing
    /// and contains no internal or agent information.</summary>
    public sealed class PenaltyDto
    {
        public string Id { get; set; }
        public string Type { get; set; } // MUTE / SUSPENSION / LEADERBOARD_BAN… open set
        public string Reason { get; set; }
        public string State { get; set; } // ACTIVE / EXPIRED / LIFTED
        public string IssuedAt { get; set; }
        public string ExpiresAt { get; set; } // nullable
        public AppealDto Appeal { get; set; } // nullable
    }

    /// <summary>Create-ticket request (POST /support/tickets; category defaults to OTHER). Context is a v1.1
    /// open-set map: keys 1–32 chars of [a-zA-Z0-9_.], ≤10 keys, values string/number/boolean ≤256 chars,
    /// whole ≤1KiB; passed through with zero server-side interpretation back into ticket.context.</summary>
    public sealed class CreateTicketRequest
    {
        public string Title { get; set; }
        public string Body { get; set; }
        public string Category { get; set; }
        public Dictionary<string, object> Context { get; set; }
    }

    /// <summary>Append-message request (POST /support/tickets/{id}/messages).</summary>
    public sealed class AppendMessageRequest
    {
        public string Body { get; set; }
    }
}
