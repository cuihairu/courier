// Batch 6 acceptance: the SSE frame parser aligned with the messages.md contract -
// frame structure event/data/id, heartbeat comments ignored, unknown fields tolerated, multi-line data joined, Reset reuse.
using Courier.Service;
using Xunit;

namespace Courier.ServiceTests
{
    public class SseParserTests
    {
        static SseEvent Feed(SseParser parser, params string[] lines)
        {
            SseEvent evt = null;
            foreach (var line in lines)
            {
                var result = parser.FeedLine(line);
                if (result != null)
                {
                    evt = result;
                }
            }
            return evt;
        }

        [Fact]
        public void FullFrame_ParsesTypeDataId()
        {
            var parser = new SseParser();
            var evt = Feed(parser,
                "event: announcement.published",
                "id: 7",
                "data: {\"announcement\":{\"id\":\"ann_01J\"}}",
                "");

            Assert.NotNull(evt);
            Assert.Equal("announcement.published", evt.Type); // two-segment lowercase contract
            Assert.Equal("{\"announcement\":{\"id\":\"ann_01J\"}}", evt.Data);
            Assert.Equal("7", evt.Id);
        }

        [Fact]
        public void HeartbeatAndConnected_CommentsIgnored()
        {
            var parser = new SseParser();
            // The ": connected" initial frame + ": ping" heartbeats - none produces a business event.
            Assert.Null(parser.FeedLine(": connected"));
            Assert.Null(parser.FeedLine(""));
            Assert.Null(parser.FeedLine(": ping"));
            Assert.Null(parser.FeedLine(""));
            Assert.Null(parser.FeedLine(": ping"));
            Assert.Null(parser.FeedLine(""));
        }

        [Fact]
        public void BusinessEventAfterHeartbeat_Parses()
        {
            var parser = new SseParser();
            Feed(parser, ": connected", "", ": ping", "");
            var evt = Feed(parser,
                "event: support.ticket_replied",
                "id: 1",
                "data: {\"ticketId\":\"tkt_01J\"}",
                "");

            Assert.NotNull(evt);
            Assert.Equal("support.ticket_replied", evt.Type);
            Assert.Equal("tkt_01J", SseDataTicketId(evt.Data));
        }

        static string SseDataTicketId(string data)
        {
            // Minimal unwrapping: no Newtonsoft dependency; extract ticketId directly to assert the data JSON shape.
            var idx = data.IndexOf("\"ticketId\":\"");
            var rest = data.Substring(idx + "\"ticketId\":\"".Length);
            return rest.Substring(0, rest.IndexOf('"'));
        }

        [Fact]
        public void MultiDataLines_JoinedWithNewline()
        {
            var parser = new SseParser();
            var evt = Feed(parser,
                "event: a.b",
                "data: line1",
                "data: line2",
                "");

            Assert.Equal("line1\nline2", evt.Data); // joined per the SSE spec
        }

        [Fact]
        public void NoSpaceAfterColon_Tolerated()
        {
            var parser = new SseParser();
            var evt = Feed(parser,
                "event:a.b",
                "id:1",
                "data:{\"x\":1}",
                "");

            Assert.Equal("a.b", evt.Type);
            Assert.Equal("{\"x\":1}", evt.Data);
            Assert.Equal("1", evt.Id);
        }

        [Fact]
        public void UnknownField_Tolerated()
        {
            var parser = new SseParser();
            var evt = Feed(parser,
                "retry: 3000",          // an SSE standard field, unused by this contract
                "x-custom: whatever",   // a future extension field
                "event: c.d",
                "data: {}",
                "");

            Assert.NotNull(evt);
            Assert.Equal("c.d", evt.Type);
        }

        [Fact]
        public void ConsecutiveFrames_Independent()
        {
            var parser = new SseParser();
            var first = Feed(parser, "event: a.b", "id: 1", "data: 1", "");
            var second = Feed(parser, "event: c.d", "id: 2", "data: 2", "");

            Assert.Equal("1", first.Data);
            Assert.Equal("2", second.Data); // no cross-talk between frames
            Assert.Equal("2", second.Id);
        }

        [Fact]
        public void Reset_ClearsPartialFrame()
        {
            var parser = new SseParser();
            parser.FeedLine("event: a.b");
            parser.FeedLine("data: half"); // disconnected: the frame was never finalized
            parser.Reset();

            var evt = Feed(parser, "event: c.d", "data: fresh", "");
            Assert.Equal("fresh", evt.Data); // residue is not carried into the new frame
            Assert.Equal("c.d", evt.Type);
        }
    }
}
