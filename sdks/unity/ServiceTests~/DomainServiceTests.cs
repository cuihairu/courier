// Batch 6 acceptance: the service package's domain services aligned with the announcement/support contract wire.
// Through a real CourierClient (session state) -> CourierServices facade -> FakeTransport asserts
// method/path/header/body/response parsing/typed errors, one-to-one with the gateway herald/croupier routes.
using System.Linq;
using System.Threading;
using System.Threading.Tasks;
using Courier;
using Courier.Core;
using Courier.Identity;
using Courier.Service;
using Courier.CoreTests;
using Xunit;

namespace Courier.ServiceTests
{
    public class DomainServiceTests
    {
        static (CourierServices, FakeTransport) NewServices(CourierConfig config = null)
        {
            var transport = new FakeTransport();
            var client = new CourierClient(config ?? Fixtures.Config(), transport, new FakeTokenStore(),
                new FixedClock(Fixtures.BaseTime));
            transport.EnqueueJson(200, Fixtures.Success(Fixtures.SessionJson()));
            client.InitAsync(CancellationToken.None).Wait();
            client.GuestAsync(new GuestRequest { DeviceId = "device-1", Platform = "ios" },
                CancellationToken.None).Wait();
            return (new CourierServices(client), transport);
        }

        static string AnnouncementJson(string id = "ann_01J") =>
            "{\"id\":\"" + id + "\",\"title\":\"维护公告\",\"body\":\"10 月 9 日 02:00-04:00 停机维护\"," +
            "\"severity\":\"WARNING\",\"startAt\":\"2026-10-08T00:00:00.000Z\"," +
            "\"endAt\":\"2026-10-09T00:00:00.000Z\",\"publishedAt\":\"2026-10-08T00:00:00.000Z\"}";

        // --- Announcement domain (herald routes: GET /v1/announcements, GET /v1/announcements/{id}) ---

        [Fact]
        public async Task Announcement_List_WireAndParse()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"items\":[" + AnnouncementJson() + "],\"nextCursor\":\"\"}"));

            var page = await svc.Announcements.ListAsync(2, null, CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("GET", req.Method);
            Assert.Equal("https://api.example.com/v1/announcements?limit=2", req.Url);
            Assert.Equal("Bearer access-1", req.Headers["Authorization"]);
            Assert.Equal("game_demo", req.Headers[ScopeHeaders.GameId]);
            // Parsing aligns field by field with announcement.md.
            var item = Assert.Single(page.Items);
            Assert.Equal("ann_01J", item.Id);
            Assert.Equal("维护公告", item.Title);
            Assert.Equal("WARNING", item.Severity);
            Assert.Equal("2026-10-08T00:00:00.000Z", item.PublishedAt);
            Assert.True(page.IsLastPage); // empty nextCursor = last page
        }

        [Fact]
        public async Task Announcement_List_CursorPaged()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"items\":[" + AnnouncementJson("ann_02") + "],\"nextCursor\":\"2\"}"));

            var page = await svc.Announcements.ListAsync(1, "2", CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("https://api.example.com/v1/announcements?limit=1&cursor=2", req.Url);
            Assert.False(page.IsLastPage);
            Assert.Equal("2", page.NextCursor);
        }

        [Fact]
        public async Task Announcement_Detail_Parses()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(AnnouncementJson("ann_09")));

            var dto = await svc.Announcements.GetAsync("ann_09", CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("https://api.example.com/v1/announcements/ann_09", req.Url);
            Assert.Equal("ann_09", dto.Id);
            Assert.Equal("2026-10-09T00:00:00.000Z", dto.EndAt); // the field passes through verbatim, no local processing
        }

        [Fact]
        public async Task Announcement_NotFound_TypedError_NoRetry()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(404, Fixtures.Failure("ANNOUNCEMENT_NOT_FOUND", "gone", false));

            var ex = await Assert.ThrowsAsync<CourierException>(
                () => svc.Announcements.GetAsync("ann_x", CancellationToken.None));

            Assert.Equal("ANNOUNCEMENT_NOT_FOUND", ex.Error.WireCode);
            Assert.False(ex.Error.Retryable);
            Assert.Equal(2, transport.Requests.Count); // 404 does not retry (1 = session creation + 1 = detail)
        }

        [Fact]
        public async Task Announcement_List_ConfigLanguageAutoAttachAndOverride()
        {
            // F76: a configured locale auto-appends language (list only); an explicit query.Language overrides it;
            // when the config is absent nothing is appended (consistent with v1 behavior, see the URL assert in WireAndParse above).
            var cfg = new CourierConfig("game_demo", "prod", "https://api.example.com", "zh-CN");
            var (svc, transport) = NewServices(cfg);
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"items\":[],\"nextCursor\":\"\"}"));

            await svc.Announcements.ListAsync(2, null, CancellationToken.None);
            Assert.Equal("https://api.example.com/v1/announcements?limit=2&language=zh-CN",
                transport.Requests.Last().Url);

            transport.EnqueueJson(200, Fixtures.Success(
                "{\"items\":[],\"nextCursor\":\"\"}"));
            await svc.Announcements.ListAsync(2, null,
                new AnnouncementQuery { Language = "en" }, CancellationToken.None);
            Assert.Equal("https://api.example.com/v1/announcements?limit=2&language=en",
                transport.Requests.Last().Url);
        }

        [Fact]
        public async Task Announcement_Detail_LanguageGroupKeyMetadata()
        {
            // F76: the inline language/groupKey are language-declaration metadata, echoed read-only and not used for matching.
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"id\":\"ann_f76\",\"title\":\"维护公告\",\"body\":\"停机\"," +
                "\"severity\":\"INFO\",\"publishedAt\":\"2026-10-13T00:00:00.000Z\"," +
                "\"language\":\"zh-CN\",\"groupKey\":\"maint\"}"));

            var dto = await svc.Announcements.GetAsync("ann_f76", CancellationToken.None);

            Assert.Equal("zh-CN", dto.Language);
            Assert.Equal("maint", dto.GroupKey);
        }

        // --- Support domain (croupier routes: POST/GET tickets, detail, messages, faq) ---

        [Fact]
        public async Task Support_CreateTicket_WireAndParse()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"id\":\"tkt_01J\",\"title\":\"闪退\",\"status\":\"OPEN\"," +
                "\"category\":\"BUG\",\"createdAt\":\"2026-10-08T00:00:00.000Z\"," +
                "\"updatedAt\":\"2026-10-08T00:00:00.000Z\"}"));

            var ticket = await svc.Support.CreateTicketAsync(
                new CreateTicketRequest { Title = "闪退", Body = "进副本必闪退", Category = "BUG" },
                CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("POST", req.Method);
            Assert.Equal("https://api.example.com/v1/support/tickets", req.Url);
            Assert.Equal("{\"title\":\"闪退\",\"body\":\"进副本必闪退\",\"category\":\"BUG\"}",
                req.JsonBody);
            Assert.Equal("tkt_01J", ticket.Id);
            Assert.Equal("OPEN", ticket.Status);
        }

        [Fact]
        public async Task Support_Detail_MessagesAscending()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"ticket\":{\"id\":\"tkt_01J\",\"title\":\"闪退\",\"status\":\"REPLIED\"," +
                "\"category\":\"BUG\",\"createdAt\":\"2026-10-08T00:00:00.000Z\"," +
                "\"updatedAt\":\"2026-10-08T00:05:00.000Z\"}," +
                "\"messages\":[" +
                "{\"senderType\":\"PLAYER\",\"body\":\"进副本必闪退\",\"createdAt\":\"2026-10-08T00:00:00.000Z\"}," +
                "{\"senderType\":\"AGENT\",\"body\":\"已定位,请更新包体\",\"createdAt\":\"2026-10-08T00:05:00.000Z\"}]}"));

            var detail = await svc.Support.GetTicketAsync("tkt_01J", CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("https://api.example.com/v1/support/tickets/tkt_01J", req.Url);
            Assert.Equal("REPLIED", detail.Ticket.Status);
            Assert.Equal(2, detail.Messages.Count);
            Assert.Equal("PLAYER", detail.Messages[0].SenderType);
            Assert.Equal("AGENT", detail.Messages[1].SenderType); // ascending: player first, agent after
        }

        [Fact]
        public async Task Support_AttachmentUpload_WireShape_And_DetailAdditive()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"attachmentId\":\"att_01J\",\"uploadUrl\":\"https://storage.local/support/uploads/a1\"," +
                "\"method\":\"PUT\",\"headers\":{\"X-Storage-Signature\":\"sig-1\"}," +
                "\"expiresAt\":\"2026-10-08T00:10:00.000Z\"}"));

            var up = await svc.Support.RequestAttachmentUploadAsync("tkt_01J",
                new AttachmentUploadRequest
                {
                    FileName = "crash.log", ContentType = "text/plain",
                    SizeBytes = 1200, Kind = "LOG",
                }, CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("POST", req.Method);
            Assert.Equal("https://api.example.com/v1/support/tickets/tkt_01J/attachments", req.Url);
            Assert.Equal("{\"fileName\":\"crash.log\",\"contentType\":\"text/plain\"," +
                "\"sizeBytes\":1200,\"kind\":\"LOG\"}", req.JsonBody);
            Assert.Equal("att_01J", up.AttachmentId);
            Assert.Equal("PUT", up.Method);
            Assert.Equal("sig-1", up.Headers["X-Storage-Signature"]);

            transport.EnqueueJson(200, Fixtures.Success(
                "{\"ticket\":{\"id\":\"tkt_01J\",\"title\":\"闪退\",\"status\":\"OPEN\"," +
                "\"createdAt\":\"2026-10-08T00:00:00.000Z\",\"updatedAt\":\"2026-10-08T00:00:00.000Z\"}," +
                "\"messages\":[],\"attachments\":[{" +
                "\"id\":\"att_01J\",\"fileName\":\"crash.log\",\"contentType\":\"text/plain\"," +
                "\"sizeBytes\":1200,\"kind\":\"LOG\",\"createdAt\":\"2026-10-08T00:00:00.000Z\"," +
                "\"downloadUrl\":\"https://storage.local/d1\"}]}"));

            var detail = await svc.Support.GetTicketAsync("tkt_01J", CancellationToken.None);
            Assert.Equal(1, detail.Attachments.Count);
            Assert.Equal("LOG", detail.Attachments[0].Kind);
            Assert.Equal(1200, detail.Attachments[0].SizeBytes);

            transport.EnqueueJson(413,
                Fixtures.Failure("SUPPORT_ATTACHMENT_TOO_LARGE", "too large", false));
            var ex = await Assert.ThrowsAsync<CourierException>(
                () => svc.Support.RequestAttachmentUploadAsync("tkt_01J",
                    new AttachmentUploadRequest
                    {
                        FileName = "big.bin", ContentType = "application/zip", SizeBytes = 10485761,
                    }, CancellationToken.None));
            Assert.Equal("SUPPORT_ATTACHMENT_TOO_LARGE", ex.Error.WireCode);
            Assert.False(ex.Error.Retryable);
            Assert.Equal(4, transport.Requests.Count); // the first request is initialization; 413 does not retry
        }

        [Fact]
        public async Task Support_Append_Closed_TypedError()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(409, Fixtures.Failure("SUPPORT_TICKET_CLOSED", "closed", false));

            var ex = await Assert.ThrowsAsync<CourierException>(
                () => svc.Support.AppendMessageAsync("tkt_01J", "还在闪退", CancellationToken.None));

            Assert.Equal("SUPPORT_TICKET_CLOSED", ex.Error.WireCode);
            Assert.False(ex.Error.Retryable);
            Assert.Equal(2, transport.Requests.Count); // 409 does not retry
        }

        // --- v1.1 F45: reports and penalty appeals (croupier routes: reports, penalties) ---

        [Fact]
        public async Task Support_Report_AcceptsAndReturnsIdOnly()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success("{\"id\":\"rpt_01J\"}"));

            var rep = await svc.Support.CreateReportAsync(new ReportRequest
            {
                TargetType = "PLAYER", TargetId = "acc_evil", Reason = "CHEATING", Detail = "自瞄",
            }, CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("POST", req.Method);
            Assert.Equal("https://api.example.com/v1/support/reports", req.Url);
            Assert.Equal("{\"targetType\":\"PLAYER\",\"targetId\":\"acc_evil\"," +
                "\"reason\":\"CHEATING\",\"detail\":\"自瞄\"}", req.JsonBody);
            Assert.Equal("rpt_01J", rep.Id);

            // absent detail: the key is not sent (NullValueHandling.Ignore).
            transport.EnqueueJson(200, Fixtures.Success("{\"id\":\"rpt_02\"}"));
            await svc.Support.CreateReportAsync(new ReportRequest
            {
                TargetType = "TICKET", TargetId = "tkt_01J", Reason = "SPAM",
            }, CancellationToken.None);
            Assert.Equal("{\"targetType\":\"TICKET\",\"targetId\":\"tkt_01J\",\"reason\":\"SPAM\"}",
                transport.Requests.Last().JsonBody);
        }

        [Fact]
        public async Task Support_Penalties_ListDetailAppeal_TypedErrors()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"items\":[{\"id\":\"pen_02\",\"type\":\"SUSPENSION\",\"reason\":\"停权 30 天\"," +
                "\"state\":\"ACTIVE\",\"issuedAt\":\"2026-10-13T10:00:00.000Z\"," +
                "\"expiresAt\":\"2026-11-12T10:00:00.000Z\"}],\"nextCursor\":\"2\"}"));

            var page = await svc.Support.ListPenaltiesAsync(10, "2", CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("GET", req.Method);
            Assert.Equal("https://api.example.com/v1/support/penalties?limit=10&cursor=2", req.Url);
            Assert.Equal("pen_02", page.Items[0].Id);
            Assert.Equal("SUSPENSION", page.Items[0].Type);
            Assert.Null(page.Items[0].Appeal); // no appeal = field absent
            Assert.Equal("2", page.NextCursor);

            transport.EnqueueJson(200, Fixtures.Success(
                "{\"id\":\"pen_02\",\"type\":\"SUSPENSION\",\"reason\":\"停权 30 天\"," +
                "\"state\":\"ACTIVE\",\"issuedAt\":\"2026-10-13T10:00:00.000Z\"," +
                "\"appeal\":{\"state\":\"PENDING\",\"submittedAt\":\"2026-10-13T11:00:00.000Z\"}}"));
            var pen = await svc.Support.GetPenaltyAsync("pen_02", CancellationToken.None);
            Assert.Equal("https://api.example.com/v1/support/penalties/pen_02",
                transport.Requests.Last().Url);
            Assert.Equal("PENDING", pen.Appeal.State);
            Assert.Null(pen.Appeal.DecidedAt); // undecided = field absent

            transport.EnqueueJson(200, Fixtures.Success(
                "{\"id\":\"pen_02\",\"type\":\"SUSPENSION\",\"reason\":\"停权 30 天\"," +
                "\"state\":\"ACTIVE\",\"issuedAt\":\"2026-10-13T10:00:00.000Z\"," +
                "\"appeal\":{\"state\":\"PENDING\",\"submittedAt\":\"2026-10-13T11:00:00.000Z\"}}"));
            var appealed = await svc.Support.AppealPenaltyAsync("pen_02", CancellationToken.None);
            var ap = transport.Requests.Last();
            Assert.Equal("POST", ap.Method);
            Assert.Equal("https://api.example.com/v1/support/penalties/pen_02/appeal", ap.Url);
            Assert.Null(ap.JsonBody); // an appeal has no request body
            Assert.Equal("PENDING", appealed.Appeal.State);

            transport.EnqueueJson(409, Fixtures.Failure("SUPPORT_APPEAL_EXISTS", "已有申诉", false));
            var dup = await Assert.ThrowsAsync<CourierException>(
                () => svc.Support.AppealPenaltyAsync("pen_02", CancellationToken.None));
            Assert.Equal("SUPPORT_APPEAL_EXISTS", dup.Error.WireCode);
            Assert.False(dup.Error.Retryable);

            transport.EnqueueJson(404,
                Fixtures.Failure("SUPPORT_PENALTY_NOT_FOUND", "不存在", false));
            var miss = await Assert.ThrowsAsync<CourierException>(
                () => svc.Support.GetPenaltyAsync("pen_nope", CancellationToken.None));
            Assert.Equal("SUPPORT_PENALTY_NOT_FOUND", miss.Error.WireCode);
            Assert.False(miss.Error.Retryable);
            Assert.Equal(6, transport.Requests.Count); // 409/404 do not retry
        }

        [Fact]
        public async Task Support_Faq_KeywordUrlEncoded()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"items\":[{\"id\":\"faq_01J\",\"question\":\"如何充值?\"," +
                "\"answer\":\"游戏内商城\",\"keywords\":[\"充值\",\"支付\"]}],\"nextCursor\":\"\"}"));

            var page = await svc.Support.FaqAsync("充值", 10, CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("https://api.example.com/v1/support/faq?limit=10&keyword=" +
                System.Uri.EscapeDataString("充值"), req.Url);
            Assert.Equal("如何充值?", page.Items[0].Question);
            Assert.Equal(2, page.Items[0].Keywords.Count);
        }

        [Fact]
        public async Task Support_RateLimited_TypedError()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(429, Fixtures.Failure("RATE_LIMITED", "too many", false),
                retryAfter: "30");

            var ex = await Assert.ThrowsAsync<CourierException>(
                () => svc.Support.CreateTicketAsync(
                    new CreateTicketRequest { Title = "t", Body = "b" }, CancellationToken.None));

            Assert.Equal("RATE_LIMITED", ex.Error.WireCode);
            Assert.Equal(30, ex.Error.RetryAfterSeconds);
        }

        // --- v1.1: announcement targeting filters + ticket context ---

        [Fact]
        public async Task Announcement_List_V11Query()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success("{\"items\":[],\"nextCursor\":\"\"}"));

            await svc.Announcements.ListAsync(20, "cur-1",
                new AnnouncementQuery { Platform = "ios", Region = "CN" }, CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal(
                "https://api.example.com/v1/announcements?limit=20&cursor=cur-1&platform=ios&region=CN",
                req.Url);
        }

        [Fact]
        public async Task Announcement_List_V11QueryEmpty_SendsNothing()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success("{\"items\":[],\"nextCursor\":\"\"}"));

            await svc.Announcements.ListAsync(20, null, new AnnouncementQuery(), CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Equal("https://api.example.com/v1/announcements?limit=20", req.Url);
        }

        [Fact]
        public async Task Ticket_Create_V11Context()
        {
            var (svc, transport) = NewServices();
            transport.EnqueueJson(200, Fixtures.Success(
                "{\"id\":\"tkt_1\",\"title\":\"t\",\"status\":\"OPEN\",\"createdAt\":\"t\",\"updatedAt\":\"t\"," +
                "\"context\":{\"orderId\":\"o-1\",\"vip\":true,\"level\":42}}"));

            var ticket = await svc.Support.CreateTicketAsync(new CreateTicketRequest
            {
                Title = "t",
                Body = "b",
                Context = new System.Collections.Generic.Dictionary<string, object>
                {
                    ["orderId"] = "o-1",
                    ["vip"] = true,
                    ["level"] = 42,
                },
            }, CancellationToken.None);

            var req = transport.Requests.Last();
            Assert.Contains("\"context\":{\"orderId\":\"o-1\",\"vip\":true,\"level\":42}", req.JsonBody);
            Assert.Equal("o-1", ticket.Context["orderId"]);
            Assert.Equal(42L, ticket.Context["level"]);
        }
    }
}
