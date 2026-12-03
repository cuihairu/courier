// L2 Service unit tests (isomorphic to cocos service.test.ts): SSE frame parsing + announcement/support wire shapes and
// typed errors. Run:
//   cd sdks/ue/service
//   g++ -std=c++17 -Wall -Wextra -I. -I../core -I../contract -o /tmp/courier_ue_service_test service_test.cpp && /tmp/courier_ue_service_test
#include <deque>
#include <memory>
#include <string>
#include <vector>

#include "../core/courier_client.hpp"
#include "announcement_service.hpp"
#include "service_dto.hpp"
#include "sse_parser.hpp"
#include "support_service.hpp"

#include <cstdio>

static int gFailed = 0;

#define CHECK(cond, msg)                                     \
    do {                                                     \
        if (!(cond)) {                                       \
            std::printf("FAIL: %s\n", msg);                  \
            gFailed++;                                       \
        }                                                    \
    } while (0)

using namespace courier;

static const char* kSessionJson =
    "{\"account\":{\"id\":\"acc_1\",\"type\":\"GUEST\",\"status\":\"ACTIVE\",\"createdAt\":\"t\"},\"accessToken\":\"access-1\",\"accessExpiresAt\":\"t\","
    "\"refreshToken\":\"refresh-1\",\"refreshExpiresAt\":\"t\",\"deviceId\":\"device-1\"}";

class FakeTransport : public Transport {
public:
    std::vector<TransportRequest> requests;
    std::deque<TransportResult> script;

    void enqueue(int status, const std::string& body,
                 std::map<std::string, std::string> headers = {}) {
        TransportResult r;
        r.ok = true;
        r.response.status_code = status;
        r.response.headers = std::move(headers);
        r.response.body = body;
        script.push_back(std::move(r));
    }

    TransportResult send(const TransportRequest& request) override {
        requests.push_back(request);
        if (script.empty()) {
            TransportResult r;
            r.ok = false;
            r.error.message = "script exhausted";
            return r;
        }
        TransportResult next = script.front();
        script.pop_front();
        return next;
    }
};

static std::string data_envelope(const std::string& raw) {
    return "{\"data\":" + raw + "}";
}

static std::string error_envelope(const std::string& code, const std::string& message) {
    return "{\"error\":{\"code\":\"" + code + "\",\"message\":\"" + message + "\",\"retryable\":false}}";
}

struct Harness {
    FakeTransport transport;
    std::unique_ptr<CourierClient> client;

    explicit Harness(const std::string& language = std::string()) {
        CourierClientOptions options;
        options.config = {"https://api.example.com", "game_demo", "prod"};
        if (!language.empty()) {
            options.config.language = language;
        }
        options.transport = &transport;
        options.sleep = [](int) {};
        client = std::make_unique<CourierClient>(std::move(options));
    }

    /// Sign in (guest) to the authenticated state.
    void sign_in() {
        transport.enqueue(200, data_envelope(kSessionJson));
        client->init();
        client->guest_login(GuestRequest{"device-1", std::nullopt});
    }
};

int main() {
    // ---- SSE frame parsing (contract messages.md) ----
    {
        SseParser p;
        CHECK(!p.feed_line(": connected"), "comment ignored");
        CHECK(!p.feed_line(""), "empty after comment: no frame");
        CHECK(!p.feed_line(": ping"), "ping ignored");

        CHECK(!p.feed_line("event: announcement.published"), "event field no settle");
        CHECK(!p.feed_line("id: 7"), "id field no settle");
        CHECK(!p.feed_line("data: {\"id\":\"ann_1\"}"), "data field no settle");
        const std::optional<SseEvent> evt = p.feed_line("");
        CHECK(evt.has_value(), "frame settled on empty line");
        CHECK(evt->type == "announcement.published", "event type");
        CHECK(evt->id == "7", "event id");
        CHECK(evt->data == "{\"id\":\"ann_1\"}", "event data");

        CHECK(!p.feed_line(": ping"), "ping after frame ignored");
        CHECK(!p.feed_line(""), "empty after ping: no frame");
    }
    {
        // Multi-line data is joined with \n per the spec; a colon without a space also parses
        SseParser p;
        p.feed_line("event: x.y");
        p.feed_line("data:line1");
        p.feed_line("data: line2");
        const std::optional<SseEvent> evt = p.feed_line("");
        CHECK(evt.has_value(), "multi-line frame settled");
        CHECK(evt->data == "line1\nline2", "multi-line data joined with newline");
    }
    {
        // Unknown fields tolerated; reset allows reuse after a reconnect
        SseParser p;
        p.feed_line("event: a.b");
        p.feed_line("retry: 3000");
        p.feed_line("data: 1");
        p.feed_line("");
        p.reset();
        p.feed_line("data: leftover-from-old-frame");
        const std::optional<SseEvent> evt = p.feed_line("");
        CHECK(evt.has_value(), "frame after reset settled");
        CHECK(evt->type.empty(), "type empty after reset");
        CHECK(evt->data == "leftover-from-old-frame", "data after reset");
    }

    // ---- Announcement domain (contract announcement.md) ----
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"items\":[{\"id\":\"ann_1\",\"title\":\"维护公告\",\"body\":\"今晚维护\","
            "\"severity\":\"INFO\",\"startAt\":\"2026-10-09T00:00:00.000Z\","
            "\"endAt\":\"2026-10-10T00:00:00.000Z\",\"publishedAt\":\"2026-10-09T08:00:00.000Z\"}],"
            "\"nextCursor\":\"cur-2\"}"));

        AnnouncementService svc(&h.client->api());
        const ServiceOutcome<Page<AnnouncementDto>> page = svc.list(20, "cur-1");

        CHECK(page.ok, "announcement list ok");
        const TransportRequest& req = h.transport.requests[1];
        CHECK(req.method == "GET", "announcement list method");
        CHECK(req.url == "https://api.example.com/v1/announcements?limit=20&cursor=cur-1",
              "announcement list url with cursor");
        CHECK(req.headers.at("Authorization") == "Bearer access-1", "announcement list Bearer");
        CHECK(page.data.items.size() == 1, "announcement list size");
        CHECK(page.data.items[0].title == "维护公告", "announcement title");
        CHECK(page.data.items[0].startAt.has_value(), "announcement startAt present");
        CHECK(page.data.nextCursor == "cur-2", "announcement nextCursor");
    }
    {
        // Announcement detail: typed ANNOUNCEMENT_NOT_FOUND (404, no retry)
        Harness h;
        h.sign_in();
        h.transport.enqueue(404, error_envelope("ANNOUNCEMENT_NOT_FOUND", "不可见"));

        AnnouncementService svc(&h.client->api());
        const ServiceOutcome<AnnouncementDto> out = svc.get("ann_x");

        CHECK(!out.ok, "announcement get fails");
        CHECK(out.error.wire == "ANNOUNCEMENT_NOT_FOUND", "typed wire code");
        CHECK(out.error.http == 404, "typed http status");
        CHECK(!out.error.retryable, "not retryable");
        CHECK(h.transport.requests.size() == 2, "no retry on 404");
    }

    // ---- Support domain (contract support.md) ----
    {
        // Create ticket: wire shape (category omitted when unset) + ticket parsing
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"id\":\"tkt_1\",\"title\":\"充值没到账\",\"status\":\"OPEN\",\"category\":\"PAYMENT\","
            "\"createdAt\":\"2026-10-09T12:00:00.000Z\",\"updatedAt\":\"2026-10-09T12:00:00.000Z\"}"));

        SupportService svc(&h.client->api());
        const ServiceOutcome<TicketDto> ticket =
            svc.create_ticket(CreateTicketRequest{"充值没到账", "订单未发货", std::string("PAYMENT"), {}});

        CHECK(ticket.ok, "create ticket ok");
        const TransportRequest& req = h.transport.requests[1];
        CHECK(req.method == "POST", "create ticket method");
        CHECK(req.url == "https://api.example.com/v1/support/tickets", "create ticket url");
        CHECK(req.json_body ==
                  "{\"title\":\"充值没到账\",\"body\":\"订单未发货\",\"category\":\"PAYMENT\"}",
              "create ticket body with category");
        CHECK(ticket.data.status == "OPEN", "ticket status OPEN");

        // category unset: the key is not sent
        h.transport.enqueue(200, data_envelope(
            "{\"id\":\"tkt_2\",\"title\":\"t\",\"status\":\"OPEN\",\"createdAt\":\"t\",\"updatedAt\":\"t\"}"));
        const ServiceOutcome<TicketDto> t2 =
            svc.create_ticket(CreateTicketRequest{"t", "b", std::nullopt, {}});
        CHECK(t2.ok, "create ticket without category ok");
        CHECK(h.transport.requests[2].json_body == "{\"title\":\"t\",\"body\":\"b\"}",
              "category omitted when empty");
    }
    {
        // Ticket detail: ticket + messages parsing; appending to a CLOSED ticket → typed 409, no retry
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"ticket\":{\"id\":\"tkt_1\",\"title\":\"问题\",\"status\":\"REPLIED\",\"category\":\"OTHER\","
            "\"createdAt\":\"2026-10-09T12:00:00.000Z\",\"updatedAt\":\"2026-10-09T12:01:00.000Z\"},"
            "\"messages\":[{\"senderType\":\"PLAYER\",\"body\":\"充值没到账\","
            "\"createdAt\":\"2026-10-09T12:00:00.000Z\"},{\"senderType\":\"AGENT\",\"body\":\"已补发\","
            "\"createdAt\":\"2026-10-09T12:01:00.000Z\"}]}"));

        SupportService svc(&h.client->api());
        const ServiceOutcome<TicketDetailDto> detail = svc.get_ticket("tkt_1");

        CHECK(detail.ok, "ticket detail ok");
        CHECK(h.transport.requests[1].url == "https://api.example.com/v1/support/tickets/tkt_1",
              "ticket detail url");
        CHECK(detail.data.ticket.status == "REPLIED", "ticket status REPLIED");
        CHECK(detail.data.messages.size() == 2, "messages count");
        CHECK(detail.data.messages[1].senderType == "AGENT", "second message sender");

        // CLOSED → 409, no retry
        h.transport.enqueue(409, error_envelope("SUPPORT_TICKET_CLOSED", "已关单"));
        const ServiceOutcome<TicketMessageDto> append = svc.append_message("tkt_1", "再问一句");
        CHECK(!append.ok, "append message fails");
        CHECK(append.error.wire == "SUPPORT_TICKET_CLOSED", "typed wire code CLOSED");
        CHECK(append.error.http == 409, "typed http status CLOSED");
        CHECK(!append.error.retryable, "not retryable CLOSED");
        CHECK(h.transport.requests.size() == 3, "no retry on 409");
        CHECK(h.transport.requests[2].url ==
                  "https://api.example.com/v1/support/tickets/tkt_1/messages",
              "append message url");
        CHECK(h.transport.requests[2].json_body == "{\"body\":\"再问一句\"}", "append message body");
    }
    {
        // Attachment direct upload (v1.1): request response wire shape + the additive detail attachments field + typed 413
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"attachmentId\":\"att_1\",\"uploadUrl\":\"https://storage.local/support/uploads/acc_1/att_1\","
            "\"method\":\"PUT\",\"headers\":{\"X-Storage-Signature\":\"sig-acc_1/att_1\"},"
            "\"expiresAt\":\"2026-10-12T00:10:00.000Z\"}"));

        SupportService svc(&h.client->api());
        const ServiceOutcome<AttachmentUploadResult> up = svc.request_attachment_upload(
            "tkt_1", AttachmentUploadRequest{"crash.log", "text/plain", 1200, std::nullopt});

        CHECK(up.ok, "attachment upload ok");
        const TransportRequest& req = h.transport.requests[1];
        CHECK(req.method == "POST", "attachment upload method");
        CHECK(req.url == "https://api.example.com/v1/support/tickets/tkt_1/attachments",
              "attachment upload url");
        CHECK(req.json_body ==
                  "{\"fileName\":\"crash.log\",\"contentType\":\"text/plain\",\"sizeBytes\":1200}",
              "attachment upload body without kind");
        CHECK(up.data.attachmentId == "att_1", "attachment id");
        CHECK(up.data.method == "PUT", "upload method PUT");
        CHECK(up.data.headers.at("X-Storage-Signature") == "sig-acc_1/att_1", "upload headers");
        CHECK(up.data.expiresAt == "2026-10-12T00:10:00.000Z", "expiresAt");

        // kind not unset: the key is sent
        h.transport.enqueue(200, data_envelope(
            "{\"attachmentId\":\"att_2\",\"uploadUrl\":\"u\",\"method\":\"PUT\",\"headers\":{},"
            "\"expiresAt\":\"t\"}"));
        const ServiceOutcome<AttachmentUploadResult> up2 = svc.request_attachment_upload(
            "tkt_1", AttachmentUploadRequest{"a.png", "image/png", 100, std::string("IMAGE")});
        CHECK(up2.ok, "attachment upload with kind ok");
        CHECK(h.transport.requests[2].json_body ==
                  "{\"fileName\":\"a.png\",\"contentType\":\"image/png\",\"sizeBytes\":100,\"kind\":\"IMAGE\"}",
              "attachment upload body with kind");

        // The additive detail attachments[] field
        h.transport.enqueue(200, data_envelope(
            "{\"ticket\":{\"id\":\"tkt_1\",\"title\":\"问题\",\"status\":\"OPEN\",\"createdAt\":\"t\","
            "\"updatedAt\":\"t\"},\"messages\":[],\"attachments\":[{\"id\":\"att_1\","
            "\"fileName\":\"crash.log\",\"contentType\":\"text/plain\",\"sizeBytes\":1200,"
            "\"kind\":\"LOG\",\"createdAt\":\"2026-10-12T00:00:00.000Z\","
            "\"downloadUrl\":\"https://storage.local/d\"}]}"));
        const ServiceOutcome<TicketDetailDto> detail = svc.get_ticket("tkt_1");
        CHECK(detail.ok, "detail with attachments ok");
        CHECK(detail.data.attachments.size() == 1, "attachments count");
        CHECK(detail.data.attachments[0].id == "att_1", "attachment id");
        CHECK(detail.data.attachments[0].sizeBytes == 1200, "attachment sizeBytes");
        CHECK(detail.data.attachments[0].kind == "LOG", "attachment kind");
        CHECK(detail.data.attachments[0].downloadUrl.has_value() &&
                  *detail.data.attachments[0].downloadUrl == "https://storage.local/d",
              "attachment downloadUrl");

        // Over the limit → 413, no retry
        h.transport.enqueue(413, error_envelope("SUPPORT_ATTACHMENT_TOO_LARGE", "超限"));
        const ServiceOutcome<AttachmentUploadResult> big = svc.request_attachment_upload(
            "tkt_1", AttachmentUploadRequest{"big.zip", "application/zip", 10485761, std::nullopt});
        CHECK(!big.ok, "attachment too large fails");
        CHECK(big.error.wire == "SUPPORT_ATTACHMENT_TOO_LARGE", "typed wire code TOO_LARGE");
        CHECK(big.error.http == 413, "typed http status TOO_LARGE");
        CHECK(!big.error.retryable, "not retryable TOO_LARGE");
        CHECK(h.transport.requests.size() == 5, "no retry on 413");
    }
    {
        // FAQ lookup: the keyword is URL-encoded; an empty keyword carries no parameter
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"items\":[{\"id\":\"faq_1\",\"question\":\"怎么找回账号\",\"answer\":\"点忘记密码\"}],"
            "\"nextCursor\":\"\"}"));

        SupportService svc(&h.client->api());
        const ServiceOutcome<Page<FaqDto>> page = svc.faq("找回 账号", 20);

        CHECK(page.ok, "faq ok");
        CHECK(h.transport.requests[1].url ==
                  "https://api.example.com/v1/support/faq?limit=20&keyword="
                  "%E6%89%BE%E5%9B%9E%20%E8%B4%A6%E5%8F%B7",
              "faq keyword url-encoded");
        CHECK(page.data.items.size() == 1, "faq items count");
        CHECK(page.data.items[0].id == "faq_1", "faq item id");

        // An empty keyword carries no parameter
        h.transport.enqueue(200, data_envelope("{\"items\":[],\"nextCursor\":\"\"}"));
        const ServiceOutcome<Page<FaqDto>> empty = svc.faq("", 20);
        CHECK(empty.ok, "faq empty keyword ok");
        CHECK(h.transport.requests[2].url == "https://api.example.com/v1/support/faq?limit=20",
              "faq empty keyword no param");
    }

    // ---- v1.1 F45: reports and penalty appeals ----
    {
        // Report: acceptance returns a rpt_ id; an unset detail key is not sent
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope("{\"id\":\"rpt_1\"}"));

        SupportService svc(&h.client->api());
        ReportRequest report;
        report.targetType = "PLAYER";
        report.targetId = "acc_evil";
        report.reason = "CHEATING";
        report.detail = std::string("自瞄");
        const ServiceOutcome<ReportResult> rep = svc.create_report(report);

        CHECK(rep.ok, "report ok");
        const TransportRequest& req = h.transport.requests[1];
        CHECK(req.method == "POST", "report method");
        CHECK(req.url == "https://api.example.com/v1/support/reports", "report url");
        CHECK(req.json_body ==
                  "{\"targetType\":\"PLAYER\",\"targetId\":\"acc_evil\",\"reason\":\"CHEATING\","
                  "\"detail\":\"自瞄\"}",
              "report body with detail");
        CHECK(rep.data.id == "rpt_1", "report id");

        ReportRequest bare;
        bare.targetType = "TICKET";
        bare.targetId = "tkt_1";
        bare.reason = "SPAM";
        h.transport.enqueue(200, data_envelope("{\"id\":\"rpt_2\"}"));
        const ServiceOutcome<ReportResult> rep2 = svc.create_report(bare);
        CHECK(rep2.ok, "report without detail ok");
        CHECK(h.transport.requests[2].json_body ==
                  "{\"targetType\":\"TICKET\",\"targetId\":\"tkt_1\",\"reason\":\"SPAM\"}",
              "detail omitted when empty");
    }
    {
        // Penalties: list paging + detail appeal field + appeal 409/404 typed, no retry
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"items\":[{\"id\":\"pen_2\",\"type\":\"SUSPENSION\",\"reason\":\"停权 30 天\","
            "\"state\":\"ACTIVE\",\"issuedAt\":\"2026-10-13T10:00:00.000Z\","
            "\"expiresAt\":\"2026-11-12T10:00:00.000Z\"}],\"nextCursor\":\"2\"}"));

        SupportService svc(&h.client->api());
        const ServiceOutcome<Page<PenaltyDto>> page = svc.list_penalties(10, "2");
        CHECK(page.ok, "penalty list ok");
        CHECK(h.transport.requests[1].url ==
                  "https://api.example.com/v1/support/penalties?limit=10&cursor=2",
              "penalty list url with cursor");
        CHECK(page.data.items.size() == 1, "penalty list size");
        CHECK(page.data.items[0].id == "pen_2", "penalty id");
        CHECK(!page.data.items[0].appeal.has_value(), "no appeal by default");
        CHECK(page.data.nextCursor == "2", "penalty nextCursor");

        h.transport.enqueue(200, data_envelope(
            "{\"id\":\"pen_2\",\"type\":\"SUSPENSION\",\"reason\":\"停权 30 天\",\"state\":\"ACTIVE\","
            "\"issuedAt\":\"2026-10-13T10:00:00.000Z\","
            "\"appeal\":{\"state\":\"PENDING\",\"submittedAt\":\"2026-10-13T11:00:00.000Z\"}}"));
        const ServiceOutcome<PenaltyDto> pen = svc.get_penalty("pen_2");
        CHECK(pen.ok, "penalty detail ok");
        CHECK(h.transport.requests[2].url == "https://api.example.com/v1/support/penalties/pen_2",
              "penalty detail url");
        CHECK(pen.data.appeal.has_value() && pen.data.appeal->state == "PENDING",
              "appeal pending");
        CHECK(!pen.data.appeal->decidedAt.has_value(), "no decidedAt before ruling");

        h.transport.enqueue(200, data_envelope(
            "{\"id\":\"pen_2\",\"type\":\"SUSPENSION\",\"reason\":\"停权 30 天\",\"state\":\"ACTIVE\","
            "\"issuedAt\":\"2026-10-13T10:00:00.000Z\","
            "\"appeal\":{\"state\":\"PENDING\",\"submittedAt\":\"2026-10-13T11:00:00.000Z\"}}"));
        const ServiceOutcome<PenaltyDto> appealed = svc.appeal_penalty("pen_2");
        CHECK(appealed.ok, "appeal ok");
        const TransportRequest& ap = h.transport.requests[3];
        CHECK(ap.method == "POST", "appeal method");
        CHECK(ap.url == "https://api.example.com/v1/support/penalties/pen_2/appeal",
              "appeal url");
        CHECK(ap.json_body.empty(), "appeal has no body");
        CHECK(appealed.data.appeal.has_value() && appealed.data.appeal->state == "PENDING",
              "appeal state echoed");

        h.transport.enqueue(409, error_envelope("SUPPORT_APPEAL_EXISTS", "已有申诉"));
        const ServiceOutcome<PenaltyDto> dup = svc.appeal_penalty("pen_2");
        CHECK(!dup.ok, "duplicate appeal fails");
        CHECK(dup.error.wire == "SUPPORT_APPEAL_EXISTS", "typed wire code APPEAL_EXISTS");
        CHECK(dup.error.http == 409, "typed http status APPEAL_EXISTS");
        CHECK(!dup.error.retryable, "not retryable APPEAL_EXISTS");

        h.transport.enqueue(404, error_envelope("SUPPORT_PENALTY_NOT_FOUND", "不存在"));
        const ServiceOutcome<PenaltyDto> miss = svc.get_penalty("pen_nope");
        CHECK(!miss.ok, "absent penalty fails");
        CHECK(miss.error.wire == "SUPPORT_PENALTY_NOT_FOUND", "typed wire code PENALTY_NOT_FOUND");
        CHECK(miss.error.http == 404, "typed http status PENALTY_NOT_FOUND");
        CHECK(!miss.error.retryable, "not retryable PENALTY_NOT_FOUND");
        CHECK(h.transport.requests.size() == 6, "no retry on 409/404");
    }

    // ---- v1.1: announcement targeted filtering + ticket context ----
    {
        // Targeting parameters join the query string; unset dimensions carry no parameters
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope("{\"items\":[],\"nextCursor\":\"\"}"));

        AnnouncementQuery q;
        q.platform = "ios";
        q.region = "CN";
        AnnouncementService svc(&h.client->api());
        const ServiceOutcome<Page<AnnouncementDto>> page = svc.list(20, "cur-1", q);

        CHECK(page.ok, "v1.1 announcement list ok");
        CHECK(h.transport.requests[1].url ==
                  "https://api.example.com/v1/announcements?limit=20&cursor=cur-1&platform=ios&region=CN",
              "announcement list v1.1 filter query");

        h.transport.enqueue(200, data_envelope("{\"items\":[],\"nextCursor\":\"\"}"));
        const ServiceOutcome<Page<AnnouncementDto>> plain = svc.list(20);
        CHECK(plain.ok, "v1.1 list default ok");
        CHECK(h.transport.requests[2].url == "https://api.example.com/v1/announcements?limit=20",
              "announcement list default no filter params");
    }
    {
        // The response filters decode to dimension → set of values
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"items\":[{\"id\":\"ann_2\",\"title\":\"t\",\"body\":\"b\",\"severity\":\"INFO\","
            "\"publishedAt\":\"t\",\"filters\":{\"platform\":[\"ios\",\"android\"],\"region\":[\"CN\"]}}],"
            "\"nextCursor\":\"\"}"));

        AnnouncementService svc(&h.client->api());
        const ServiceOutcome<Page<AnnouncementDto>> page = svc.list(20);

        CHECK(page.ok, "filters parse ok");
        CHECK(page.data.items.size() == 1, "filters item count");
        CHECK(page.data.items[0].filters.has_value(), "filters present");
        CHECK(page.data.items[0].filters->at("platform").size() == 2, "filters platform size");
        CHECK(page.data.items[0].filters->at("region").at(0) == "CN", "filters region value");
    }
    {
        // F76 multilingual content: the configured locale auto-attaches language (list only); an explicit query.language overrides it
        Harness h("zh-CN");
        h.sign_in();
        h.transport.enqueue(200, data_envelope("{\"items\":[],\"nextCursor\":\"\"}"));

        AnnouncementService svc(&h.client->api(), h.client->config().language);
        const ServiceOutcome<Page<AnnouncementDto>> page = svc.list(20);

        CHECK(page.ok, "f76 list ok");
        CHECK(h.transport.requests[1].url ==
                  "https://api.example.com/v1/announcements?limit=20&language=zh-CN",
              "f76 config language auto attach");

        AnnouncementQuery q;
        q.language = "en";
        h.transport.enqueue(200, data_envelope("{\"items\":[],\"nextCursor\":\"\"}"));
        const ServiceOutcome<Page<AnnouncementDto>> overridden = svc.list(20, "", q);
        CHECK(h.transport.requests[2].url ==
                  "https://api.example.com/v1/announcements?limit=20&language=en",
              "f76 explicit query language wins");
    }
    {
        // F76: inline language/groupKey language-declaration metadata, read-only echo
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"id\":\"ann_f76\",\"title\":\"维护公告\",\"body\":\"停机\","
            "\"severity\":\"INFO\",\"publishedAt\":\"t\","
            "\"language\":\"zh-CN\",\"groupKey\":\"maint\"}"));

        AnnouncementService svc(&h.client->api());
        const ServiceOutcome<AnnouncementDto> out = svc.get("ann_f76");

        CHECK(out.ok, "f76 detail ok");
        CHECK(out.data.language.has_value() && *out.data.language == "zh-CN", "f76 language meta");
        CHECK(out.data.groupKey.has_value() && *out.data.groupKey == "maint", "f76 groupKey meta");
    }
    {
        // Ticket context encoded into the request + echoed back with zero-interpretation passthrough
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"id\":\"tkt_3\",\"title\":\"t\",\"status\":\"OPEN\",\"createdAt\":\"t\",\"updatedAt\":\"t\","
            "\"context\":{\"orderId\":\"o-1\",\"vip\":true,\"level\":42}}"));

        CreateTicketRequest req;
        req.title = "t";
        req.body = "b";
        req.context["orderId"] = json::Value::str("o-1");
        req.context["vip"] = json::Value::boolean(true);
        req.context["level"] = json::Value::integer(42);
        SupportService svc(&h.client->api());
        const ServiceOutcome<TicketDto> ticket = svc.create_ticket(req);

        CHECK(ticket.ok, "v1.1 create ticket context ok");
        // map ordering is lexicographic by key (level < orderId < vip); zero-interpretation = sent as-is.
        CHECK(h.transport.requests[1].json_body.find(
                  "\"context\":{\"level\":42,\"orderId\":\"o-1\",\"vip\":true}") != std::string::npos,
              "context encoded in body");
        CHECK(ticket.data.context.has_value(), "context echoed");
        CHECK(ticket.data.context->find("orderId")->as_string() == "o-1", "context orderId echoed");
        CHECK(ticket.data.context->find("vip")->as_bool(), "context vip echoed");
        CHECK(ticket.data.context->find("level")->as_int() == 42, "context level echoed");
    }

    // ---- Error surface per endpoint: typed codes surface as-is, the SDK neither rewrites locally nor retries ----
    {
        Harness h;
        h.sign_in();
        SupportService svc(&h.client->api());
        AnnouncementService ann(&h.client->api());

        h.transport.enqueue(404, error_envelope("ANNOUNCEMENT_NOT_FOUND", "gone"));
        const auto a_missing = ann.get("a_gone");
        CHECK(!a_missing.ok && a_missing.error.wire == "ANNOUNCEMENT_NOT_FOUND",
              "announcement 404 typed wire");
        CHECK(h.transport.requests.size() == 2, "no retry on announcement 404");

        h.transport.enqueue(400, error_envelope("COMMON_INVALID_ARGUMENT", "bad id"));
        CHECK(svc.get_ticket("t_gone").error.wire == "COMMON_INVALID_ARGUMENT",
              "support get_ticket typed wire");
        h.transport.enqueue(400, error_envelope("COMMON_INVALID_ARGUMENT", "bad title"));
        CHECK(svc.create_ticket(CreateTicketRequest{"", "", std::nullopt, {}}).error.wire ==
                  "COMMON_INVALID_ARGUMENT", "support create_ticket typed wire");
        h.transport.enqueue(400, error_envelope("COMMON_INVALID_ARGUMENT", "bad limit"));
        CHECK(svc.list_tickets(0).error.wire == "COMMON_INVALID_ARGUMENT",
              "support list_tickets typed wire");
        h.transport.enqueue(500, error_envelope("COMMON_UNAVAILABLE", "boom"));
        CHECK(svc.faq("kw", 5).error.wire == "COMMON_UNAVAILABLE", "support faq typed wire");
        h.transport.enqueue(409, error_envelope("SUPPORT_TICKET_CLOSED", "closed"));
        CHECK(svc.append_message("t1", "hi").error.wire == "SUPPORT_TICKET_CLOSED",
              "support append_message typed wire");
        h.transport.enqueue(409, error_envelope("SUPPORT_APPEAL_EXISTS", "already"));
        CHECK(svc.appeal_penalty("pen_1").error.wire == "SUPPORT_APPEAL_EXISTS",
              "support appeal typed wire");
        h.transport.enqueue(404, error_envelope("SUPPORT_PENALTY_NOT_FOUND", "gone"));
        CHECK(svc.get_penalty("pen_x").error.wire == "SUPPORT_PENALTY_NOT_FOUND",
              "support penalty typed wire");
        h.transport.enqueue(400, error_envelope("COMMON_INVALID_ARGUMENT", "bad target"));
        CHECK(svc.create_report(ReportRequest{"PLAYER", "p1", "CHEATING", std::nullopt}).error.wire ==
                  "COMMON_INVALID_ARGUMENT", "support report typed wire");
        h.transport.enqueue(413, error_envelope("SUPPORT_ATTACHMENT_TOO_LARGE", "too big"));
        CHECK(svc.request_attachment_upload("t1",
                                             AttachmentUploadRequest{"a.png", "image/png", 12,
                                                                      std::nullopt})
                  .error.wire == "SUPPORT_ATTACHMENT_TOO_LARGE",
              "support attachment typed wire");
    }

    // ---- Penalty/report/attachment successful decode ----
    {
        Harness h;
        h.sign_in();
        SupportService svc(&h.client->api());

        h.transport.enqueue(200, data_envelope(
            "{\"id\":\"pen_1\",\"type\":\"MUTE\",\"reason\":\"辱骂\",\"state\":\"ACTIVE\","
            "\"issuedAt\":\"2026-10-01T00:00:00.000Z\",\"expiresAt\":\"2026-10-08T00:00:00.000Z\"}"));
        const auto pen = svc.get_penalty("pen_1");
        CHECK(pen.ok && pen.data.id == "pen_1" && pen.data.type == "MUTE", "penalty detail decoded");
        CHECK(pen.data.expiresAt.has_value(), "penalty expiresAt decoded");

        h.transport.enqueue(200, data_envelope(
            "{\"id\":\"pen_1\",\"type\":\"MUTE\",\"state\":\"ACTIVE\",\"issuedAt\":\"t\","
            "\"appeal\":{\"state\":\"PENDING\",\"submittedAt\":\"t2\"}}"));
        const auto appealed = svc.appeal_penalty("pen_1");
        CHECK(appealed.ok && appealed.data.appeal.has_value() &&
                  appealed.data.appeal->state == "PENDING", "appeal state echoed");
        CHECK(!appealed.data.appeal->decidedAt.has_value(), "pending appeal has no decision time");

        h.transport.enqueue(200, data_envelope("{\"items\":[{\"id\":\"pen_2\"}],\"nextCursor\":\"\"}"));
        const auto list = svc.list_penalties(10, "c1");
        CHECK(list.ok && list.data.items.size() == 1 && list.data.items[0].id == "pen_2",
              "penalty list decoded");
        CHECK(h.transport.requests[3].url ==
                  "https://api.example.com/v1/support/penalties?limit=10&cursor=c1",
              "penalty list url with cursor");

        h.transport.enqueue(200, data_envelope("{\"id\":\"rep_1\"}"));
        const auto report =
            svc.create_report(ReportRequest{"PLAYER", "p1", "CHEATING", std::nullopt});
        CHECK(report.ok && report.data.id == "rep_1", "report accepted (id only)");

        h.transport.enqueue(200, data_envelope(
            "{\"attachmentId\":\"att_1\",\"uploadUrl\":\"https://oss/put\",\"method\":\"PUT\","
            "\"headers\":{\"X-Tick\":\"1\"},\"expiresAt\":\"t\"}"));
        const auto upload = svc.request_attachment_upload(
            "t1", AttachmentUploadRequest{"a.png", "image/png", 12, std::nullopt});
        CHECK(upload.ok && upload.data.uploadUrl == "https://oss/put", "attachment upload ok");
        CHECK(upload.data.headers.at("X-Tick") == "1", "attachment headers echoed");
    }

    // ---- FAQ keywords decode (non-string elements skipped) + announcement filters skips non-array members ----
    {
        Harness h;
        h.sign_in();
        SupportService svc(&h.client->api());
        AnnouncementService ann(&h.client->api());

        h.transport.enqueue(200, data_envelope(
            "{\"items\":[{\"id\":\"faq_1\",\"question\":\"q\",\"answer\":\"a\","
            "\"keywords\":[\"找回\",7,\"passwd\"]}],\"nextCursor\":\"\"}"));
        const auto faq = svc.faq("找回", 5);
        CHECK(faq.ok && faq.data.items.size() == 1, "faq page ok");
        CHECK(faq.data.items[0].keywords.has_value() && faq.data.items[0].keywords->size() == 2,
              "non-string keyword skipped");
        CHECK((*faq.data.items[0].keywords)[0] == "找回" &&
                  (*faq.data.items[0].keywords)[1] == "passwd",
              "keywords decoded in order");
        CHECK(h.transport.requests[1].url ==
                  "https://api.example.com/v1/support/faq?limit=5&keyword=%E6%89%BE%E5%9B%9E",
              "faq url encodes keyword");

        h.transport.enqueue(200, data_envelope(
            "{\"items\":[{\"id\":\"a_1\",\"title\":\"t\",\"body\":\"b\",\"severity\":\"INFO\","
            "\"publishedAt\":\"p\",\"filters\":{\"platform\":[\"android\"],\"region\":\"cn\"}}],"
            "\"nextCursor\":\"\"}"));
        const auto list = ann.list(5, "", AnnouncementQuery{});
        CHECK(list.ok && list.data.items.size() == 1, "announcement list ok");
        CHECK(list.data.items[0].filters.has_value() && list.data.items[0].filters->size() == 1,
              "non-array filter member skipped");
        CHECK(list.data.items[0].filters->count("platform") == 1, "array filter member kept");
    }

    // ---- Ticket list (with cursor) / player append message successful decode + list and penalty-list error surfaces ----
    {
        Harness h;
        h.sign_in();
        SupportService svc(&h.client->api());
        AnnouncementService ann(&h.client->api());

        h.transport.enqueue(200, data_envelope(
            "{\"items\":[{\"id\":\"t_1\",\"status\":\"OPEN\",\"category\":\"OTHER\","
            "\"subject\":\"s\",\"createdAt\":\"t1\",\"updatedAt\":\"t2\"}],\"nextCursor\":\"c2\"}"));
        const auto tickets = svc.list_tickets(20, "c1");
        CHECK(tickets.ok && tickets.data.items.size() == 1, "ticket list decoded");
        CHECK(tickets.data.items[0].id == "t_1" && tickets.data.nextCursor == "c2",
              "ticket list fields");
        CHECK(h.transport.requests[1].url ==
                  "https://api.example.com/v1/support/tickets?limit=20&cursor=c1",
              "ticket list url with cursor");

        h.transport.enqueue(200, data_envelope(
            "{\"senderType\":\"PLAYER\",\"body\":\"hi\",\"createdAt\":\"t\"}"));
        const auto msg = svc.append_message("t_1", "hi");
        CHECK(msg.ok && msg.data.senderType == "PLAYER" && msg.data.body == "hi",
              "append message ok");
        CHECK(h.transport.requests[2].json_body == "{\"body\":\"hi\"}", "append message body");

        h.transport.enqueue(503, error_envelope("COMMON_UNAVAILABLE", "down"));
        CHECK(svc.list_tickets(20).error.wire == "COMMON_UNAVAILABLE", "ticket list error");
        h.transport.enqueue(503, error_envelope("COMMON_UNAVAILABLE", "down"));
        CHECK(svc.list_penalties(5).error.wire == "COMMON_UNAVAILABLE", "penalty list error");
        h.transport.enqueue(400, error_envelope("COMMON_INVALID_ARGUMENT", "bad ann query"));
        CHECK(ann.list(0, "", AnnouncementQuery{}).error.wire == "COMMON_INVALID_ARGUMENT",
              "announcement list typed wire");
    }

    if (gFailed == 0) {
        std::printf("ue service tests: all green\n");
        return 0;
    }
    std::printf("ue service tests: %d FAILED\n", gFailed);
    return 1;
}
