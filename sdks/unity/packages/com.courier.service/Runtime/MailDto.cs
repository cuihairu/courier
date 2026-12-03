// F62 mail domain DTO (contract mail.md Frozen v1). Mail is only an attachment carrier; grants belong to the integrator hook.
using System.Collections.Generic;

namespace Courier.Service
{
    /// <summary>Attachment (opaque item description; no second value unit).</summary>
    public sealed class MailAttachmentDto
    {
        public string Id { get; set; }
        public string Type { get; set; }
        public long Amount { get; set; }
        public string Currency { get; set; }
    }

    /// <summary>Mail (list/detail; createdAt descending).</summary>
    public sealed class MailDto
    {
        public string Id { get; set; }
        public string Title { get; set; }
        public string Body { get; set; }
        public List<MailAttachmentDto> Attachments { get; set; }
        public string CreatedAt { get; set; }
        public string ExpiresAt { get; set; }
    }

    public sealed class MailPageDto
    {
        public List<MailDto> Items { get; set; }
        public string NextCursor { get; set; }
    }
}
