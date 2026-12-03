// M2 push-channel frame parsing (contract messages.md: SSE text/event-stream).
// Pure logic, platform-independent: feed in the lines as they stream in; a complete frame yields one event.
// Heartbeat comments (: ping) are ignored; unknown event types pass through verbatim - callers tolerate unknowns per contract.
using System.Text;

namespace Courier.Service
{
    /// <summary>Single SSE event (two-part lowercase type, single-line JSON data, sequence id).</summary>
    public sealed class SseEvent
    {
        public string Type { get; set; }
        public string Data { get; set; }
        public string Id { get; set; }
    }

    /// <summary>SSE frame parser (incremental): fed line by line, an empty line settles a frame.
    /// Multi-line data is joined with \n per the SSE spec (the contract's data is single-line JSON; this is for robustness).</summary>
    public sealed class SseParser
    {
        StringBuilder _data = new StringBuilder();
        string _type;
        string _id;
        bool _inFrame;

        /// <summary>Feed in one line (without the newline). Returns the settled event; otherwise null.</summary>
        public SseEvent FeedLine(string line)
        {
            if (line == null)
            {
                line = "";
            }
            if (line.Length == 0)
            {
                // empty line = frame end.
                if (!_inFrame)
                {
                    return null; // empty line with no content after a heartbeat/connection init (: connected)
                }
                var evt = new SseEvent
                {
                    Type = _type ?? "",
                    Data = _data.ToString(),
                    Id = _id
                };
                _type = null;
                _id = null;
                _data.Length = 0;
                _inFrame = false;
                // A pure comment frame (heartbeat) emits no event: comment lines do not set _inFrame.
                return evt.Data.Length == 0 && evt.Type.Length == 0 ? null : evt;
            }
            if (line[0] == ':')
            {
                return null; // comment frame (: ping / : connected) - keep-alive semantics, no business payload
            }
            _inFrame = true;
            var colon = line.IndexOf(':');
            var field = colon < 0 ? line : line.Substring(0, colon);
            var value = colon < 0 ? "" : line.Substring(colon + 1);
            if (value.Length > 0 && value[0] == ' ')
            {
                value = value.Substring(1); // SSE spec: strip the single leading space after the colon
            }
            switch (field)
            {
                case "event":
                    _type = value;
                    break;
                case "data":
                    if (_data.Length > 0)
                    {
                        _data.Append('\n');
                    }
                    _data.Append(value);
                    break;
                case "id":
                    _id = value;
                    break;
                default:
                    break; // tolerate unknown fields (contract versioning.md)
            }
            return null;
        }

        /// <summary>Reset (reused after a reconnect).</summary>
        public void Reset()
        {
            _type = null;
            _id = null;
            _data.Length = 0;
            _inFrame = false;
        }
    }
}
