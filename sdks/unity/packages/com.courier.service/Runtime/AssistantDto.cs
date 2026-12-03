// M4 assistant-domain DTOs (contract assistant.md Frozen v1). answer exists only on a match;
// transferTicket is a reserved field (transfer-to-human guidance when nothing matched, absent in v1).
using System.Collections.Generic;

namespace Courier.Service
{
    /// <summary>Knowledge-entry snapshot (returned as-is on a match; contract: no rewriting).</summary>
    public sealed class AssistantAnswerDto
    {
        public string Id { get; set; }
        public string Question { get; set; }
        public string Answer { get; set; }
        public List<string> Keywords { get; set; }
    }

    /// <summary>Query result: when matched=false, answer is null and suggestTransfer=true
    /// (no match is not an error; the UI shows transfer-to-human guidance).</summary>
    public sealed class AssistantQueryDto
    {
        public bool Matched { get; set; }
        public AssistantAnswerDto Answer { get; set; }
        public bool SuggestTransfer { get; set; }
    }
}
