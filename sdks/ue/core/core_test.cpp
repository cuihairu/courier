// L2 Core unit tests (isomorphic to cocos core.test.ts): transport wire shapes, anonymous pre-check, envelope parsing and
// status-code fallbacks, backoff retry (Retry-After priority), TOKEN_EXPIRED refresh replay, security-event wipe,
// best-effort logout, bind keeps the session, unknown wire codes tolerated.
// Run:
//   cd sdks/ue/core
//   g++ -std=c++17 -Wall -Wextra -I. -I../contract -o /tmp/courier_ue_core_test core_test.cpp && /tmp/courier_ue_core_test
#include <deque>
#include <functional>
#include <string>
#include <vector>

#include "courier_client.hpp"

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
    "{\"account\":{\"id\":\"acc_1\",\"type\":\"GUEST\",\"status\":\"ACTIVE\",\"createdAt\":\"t\"},"
    "\"accessToken\":\"access-1\",\"accessExpiresAt\":\"t\","
    "\"refreshToken\":\"refresh-1\",\"refreshExpiresAt\":\"t\",\"deviceId\":\"device-1\"}";

class FakeTransport : public Transport {
public:
    std::vector<TransportRequest> requests;
    std::deque<TransportResult> script;
    std::function<void(const TransportRequest&)> on_send;  // test hook: invoked on send (for re-entry guarding)

    void enqueue(int status, const std::string& body,
                 std::map<std::string, std::string> headers = {}) {
        TransportResult r;
        r.ok = true;
        r.response.status_code = status;
        r.response.headers = std::move(headers);
        r.response.body = body;
        script.push_back(std::move(r));
    }

    void enqueue_fail(const std::string& message) {
        TransportResult r;
        r.ok = false;
        r.error.message = message;
        script.push_back(std::move(r));
    }

    TransportResult send(const TransportRequest& request) override {
        requests.push_back(request);
        if (on_send) {
            on_send(request);
        }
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

static std::string error_envelope(const std::string& code, const std::string& message,
                                  const char* retryable = nullptr) {
    std::string body = "{\"error\":{\"code\":\"" + code + "\",\"message\":\"" + message + "\"";
    if (retryable != nullptr) {
        body += std::string(",\"retryable\":") + retryable;
    }
    body += "}}";
    return body;
}

struct Harness {
    FakeTransport transport;
    std::vector<int> sleeps;
    std::unique_ptr<CourierClient> client;

    Harness() {
        CourierClientOptions options;
        options.config = {"https://api.example.com", "game_demo", "prod"};
        options.transport = &transport;
        options.sleep = [this](int ms) { sleeps.push_back(ms); };
        client = std::make_unique<CourierClient>(std::move(options));
    }

    /// Sign in (guest) into the authenticated state.
    void sign_in() {
        transport.enqueue(200, data_envelope(kSessionJson));
        client->init();
        client->guest_login(GuestRequest{"device-1", std::nullopt});
    }
};

int main() {
    // ---- guest login wire shape: scope headers, no Bearer, JSON body, session persisted ----
    {
        Harness h;
        h.transport.enqueue(200, data_envelope(kSessionJson));
        CHECK(h.client->init(), "init ok");
        const RequestOutcome out = h.client->guest_login(GuestRequest{"device-1", std::string("android")});

        CHECK(out.ok, "guest ok");
        const TransportRequest& req = h.transport.requests[0];
        CHECK(req.method == "POST", "guest method POST");
        CHECK(req.url == "https://api.example.com/v1/identity/guest", "guest url");
        CHECK(req.headers.at("X-Courier-Game-Id") == "game_demo", "scope gameId");
        CHECK(req.headers.at("X-Courier-Env") == "prod", "scope env");
        CHECK(req.headers.find("Authorization") == req.headers.end(), "guest anonymous (no Bearer)");
        CHECK(req.headers.at("Content-Type") == "application/json", "guest content-type");
        CHECK(req.json_body == "{\"deviceId\":\"device-1\",\"platform\":\"android\"}", "guest body");
        CHECK(h.client->session().access_token() == "access-1", "session adopted");
        CHECK(h.client->session().current()->refresh_token == "refresh-1", "session persisted");
    }

    // ---- Bearer attachment vs anonymous requests ----
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope("{}"));
        h.client->api().request("GET", "/v1/app/environment", nullptr, false);  // anonymous
        CHECK(h.transport.requests[1].headers.find("Authorization") == h.transport.requests[1].headers.end(),
              "anonymous request has no Bearer");

        h.transport.enqueue(200, data_envelope("{}"));
        h.client->api().request("GET", "/v1/player/profile", nullptr, true);
        CHECK(h.transport.requests[2].headers.at("Authorization") == "Bearer access-1",
              "authenticated request has Bearer");
    }

    // ---- unauthenticated local pre-check: no packet sent ----
    {
        Harness h;
        h.client->init();
        const RequestOutcome out = h.client->api().request("GET", "/v1/player/profile", nullptr, true);
        CHECK(!out.ok && out.error.wire == "COMMON_UNAUTHENTICATED", "precheck wire");
        CHECK(out.error.http == 401 && !out.error.retryable, "precheck 401 non-retryable");
        CHECK(h.transport.requests.empty(), "precheck sends no packet");
    }

    // ---- typed error envelope: wire/enum/http/retryable/traceId ----
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(409, "{\"error\":{\"code\":\"SUPPORT_TICKET_CLOSED\",\"message\":\"closed\","
                                 "\"retryable\":false},\"traceId\":\"tr-9\"}");
        const RequestOutcome out = h.client->api().request("POST", "/v1/support/tickets/t1/messages",
                                                           nullptr, true);
        CHECK(!out.ok, "typed error fails");
        CHECK(out.error.wire == "SUPPORT_TICKET_CLOSED", "typed wire");
        CHECK(out.error.registered && out.error.code == ErrorCode::SupportTicketClosed, "typed enum");
        CHECK(out.error.http == 409 && !out.error.retryable, "typed http/retryable");
        CHECK(out.error.trace_id == "tr-9", "typed traceId");
        CHECK(h.transport.requests.size() == 2, "non-retryable single call");
    }

    // ---- empty body / non-JSON body: status-code fallback ----
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(503, "");
        const RequestOutcome empty = h.client->api().request("GET", "/v1/x", nullptr, true);
        CHECK(!empty.ok && empty.error.wire == "COMMON_UNAVAILABLE" && empty.error.retryable,
              "empty body 503 → UNAVAILABLE retryable");

        h.transport.enqueue(200, "<html>gateway</html>");
        const RequestOutcome nonjson = h.client->api().request("GET", "/v1/x", nullptr, true);
        CHECK(!nonjson.ok && nonjson.error.wire == "COMMON_INTERNAL", "non-JSON 200 → fallback INTERNAL");

        h.transport.enqueue(404, "not found");
        const RequestOutcome nf = h.client->api().request("GET", "/v1/x", nullptr, true);
        CHECK(!nf.ok && nf.error.wire == "COMMON_NOT_FOUND" && !nf.error.retryable, "404 fallback");
    }

    // ---- retry: Retry-After (seconds) takes priority over baseDelay ----
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(503, error_envelope("COMMON_UNAVAILABLE", "busy"),
                            {{"retry-after", "2"}});
        h.transport.enqueue(200, data_envelope("{\"ok\":true}"));
        const RequestOutcome out = h.client->api().request("GET", "/v1/x", nullptr, true);
        CHECK(out.ok, "retry then success");
        CHECK(h.sleeps.size() == 1 && h.sleeps[0] == 2000, "Retry-After 2s → sleep 2000ms");
    }

    // ---- retry exhaustion: 3 attempts, 2 sleeps ----
    {
        Harness h;
        h.sign_in();
        for (int i = 0; i < 3; i++) {
            h.transport.enqueue(503, error_envelope("COMMON_UNAVAILABLE", "busy"));
        }
        const RequestOutcome out = h.client->api().request("GET", "/v1/x", nullptr, true);
        CHECK(!out.ok && out.error.wire == "COMMON_UNAVAILABLE", "retry exhaustion error");
        CHECK(h.transport.requests.size() == 4, "3 attempts (1 login + 3)");
        CHECK(h.sleeps.size() == 2 && h.sleeps[0] == 300 && h.sleeps[1] == 300, "base delay sleeps");
    }

    // ---- network failure normalized to retryable UNAVAILABLE ----
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue_fail("connection reset");
        h.transport.enqueue(200, data_envelope("{\"ok\":true}"));
        const RequestOutcome out = h.client->api().request("GET", "/v1/x", nullptr, true);
        CHECK(out.ok, "transport failure retried then success");
        CHECK(h.sleeps.size() == 1, "one backoff sleep");
    }

    // ---- TOKEN_EXPIRED: refresh and replay once (new Bearer + rotation persisted) ----
    {
        Harness h;
        h.sign_in();
        const std::string rotated =
            "{\"account\":{\"id\":\"acc_1\",\"type\":\"GUEST\",\"status\":\"ACTIVE\",\"createdAt\":\"t\"},\"accessToken\":\"access-2\",\"accessExpiresAt\":\"t\","
            "\"refreshToken\":\"refresh-2\",\"refreshExpiresAt\":\"t\",\"deviceId\":\"device-1\"}";
        h.transport.enqueue(401, error_envelope("AUTH_TOKEN_EXPIRED", "expired"));
        h.transport.enqueue(200, data_envelope(rotated));            // refresh
        h.transport.enqueue(200, data_envelope("{\"ok\":true}"));    // replay
        const RequestOutcome out = h.client->api().request("GET", "/v1/x", nullptr, true);

        CHECK(out.ok, "replay after refresh ok");
        // [0]=guest login, [1]=original request (401), [2]=refresh (anonymous), [3]=replay.
        CHECK(h.transport.requests[1].url == "https://api.example.com/v1/x", "original request first");
        CHECK(h.transport.requests[2].url == "https://api.example.com/v1/identity/refresh", "refresh url");
        CHECK(h.transport.requests[2].headers.find("Authorization") == h.transport.requests[2].headers.end(),
              "refresh anonymous");
        CHECK(h.transport.requests[3].headers.at("Authorization") == "Bearer access-2",
              "replay carries rotated Bearer");
        CHECK(h.sleeps.empty(), "refresh replay not counted as retry (no sleep)");
        CHECK(h.client->session().access_token() == "access-2", "rotation persisted");
    }

    // ---- refresh failure: the original 401 is returned as-is (no replay) ----
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(401, error_envelope("AUTH_TOKEN_EXPIRED", "expired"));
        h.transport.enqueue(503, error_envelope("COMMON_UNAVAILABLE", "down"));
        const RequestOutcome out = h.client->api().request("GET", "/v1/x", nullptr, true);
        CHECK(!out.ok && out.error.wire == "AUTH_TOKEN_EXPIRED", "refresh failure returns original 401");
        CHECK(h.client->session().access_token() == "access-1", "session kept on transient refresh failure");
    }

    // ---- refresh re-entry guard (phase B cross-engine parity: the synchronous core's counterpart of "single-flight") ----
    // The async ends (TS/Unity/Godot) share one rotation concurrently; the synchronous core has no concurrency, so the corresponding
    // semantics = re-entry during a rotation is refused, and one rotation sends exactly one request.
    {
        Harness h;
        h.sign_in();
        int entered = 0;
        h.transport.on_send = [&](const TransportRequest& req) {
            if (entered == 0 && req.url.find("/identity/refresh") != std::string::npos) {
                entered = 1;
                const bool reentered = h.client->session().refresh();
                CHECK(!reentered, "reentrant refresh rejected");
            }
        };
        const std::string rotated =
            "{\"account\":{\"id\":\"acc_1\",\"type\":\"GUEST\",\"status\":\"ACTIVE\",\"createdAt\":\"t\"},\"accessToken\":\"access-2\",\"accessExpiresAt\":\"t\","
            "\"refreshToken\":\"refresh-2\",\"refreshExpiresAt\":\"t\",\"deviceId\":\"device-1\"}";
        h.transport.enqueue(200, data_envelope(rotated));
        const bool ok = h.client->session().refresh();
        CHECK(ok, "outer refresh ok");
        CHECK(h.transport.requests.size() == 2, "one rotation only (guest + refresh)");
        CHECK(h.client->session().access_token() == "access-2", "rotated token adopted");
    }

    // ---- security event REUSED: wipe + signed_out ----
    {
        Harness h;
        h.sign_in();
        std::vector<std::string> events;
        h.client->lifecycle().add_listener([&](const LifecycleEvent& e) { events.push_back(e.type); });
        h.transport.enqueue(401, error_envelope("AUTH_TOKEN_EXPIRED", "expired"));
        h.transport.enqueue(401, error_envelope("AUTH_REFRESH_REUSED", "reused"));
        h.client->api().request("GET", "/v1/x", nullptr, true);

        CHECK(!h.client->session().current().has_value(), "session cleared on REUSED");
        CHECK(events.size() == 2 && events[0] == "lifecycle.token_expired" &&
                  events[1] == "lifecycle.signed_out",
              "token_expired then signed_out");
        CHECK(h.client->lifecycle().current() == LifecycleState::kSignedOut, "signed out");
    }

    // ---- best-effort logout: a server failure still wipes the local store ----
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue_fail("network down");
        h.client->session().logout();
        CHECK(!h.client->session().current().has_value(), "logout clears locally on failure");
        CHECK(h.client->lifecycle().current() == LifecycleState::kSignedOut, "logout → SignedOut");
    }

    // ---- bind: Bearer, returns the account without changing the session ----
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"id\":\"acc_1\",\"type\":\"EMAIL\",\"email\":\"a@b.c\",\"status\":\"ACTIVE\","
            "\"createdAt\":\"t\"}"));
        const RequestOutcome out = h.client->identity().bind(BindRequest{"a@b.c", "pw"});

        CHECK(out.ok, "bind ok");
        const TransportRequest& req = h.transport.requests[1];
        CHECK(req.url == "https://api.example.com/v1/identity/bind", "bind url");
        CHECK(req.headers.at("Authorization") == "Bearer access-1", "bind Bearer");
        CHECK(decode_account(out.data).email.value_or("") == "a@b.c", "bind returns account");
        CHECK(h.client->session().access_token() == "access-1", "bind does not overwrite session");
    }

    // ---- unknown wire code tolerated (registered=false, the wire kept as-is) ----
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(418, error_envelope("FUTURE_CODE_X", "teapot"));
        const RequestOutcome out = h.client->api().request("GET", "/v1/x", nullptr, true);
        CHECK(!out.ok && out.error.wire == "FUTURE_CODE_X" && !out.error.registered, "unknown wire tolerated");
        CHECK(out.error.code == ErrorCode::kCount, "unknown code sentinel");
    }

    // ---- trailing-slash normalization of the endpoint + config validation ----
    {
        FakeTransport transport;
        CourierClientOptions options;
        options.config = {"https://api.example.com///", "game_demo", "prod"};
        options.transport = &transport;
        options.sleep = [](int) {};
        CourierClient client(std::move(options));
        transport.enqueue(200, data_envelope(kSessionJson));
        CHECK(client.init(), "init with slash endpoint");
        client.guest_login(GuestRequest{"device-1", std::nullopt});
        CHECK(transport.requests[0].url == "https://api.example.com/v1/identity/guest",
              "trailing slashes trimmed");
    }
    {
        FakeTransport transport;
        CourierClientOptions options;
        options.config = {"https://api.example.com", "game_demo", "  "};
        options.transport = &transport;
        CourierClient client(std::move(options));
        CHECK(!client.config_valid() && !client.init(), "blank env rejected");
        CHECK(client.lifecycle().current() == LifecycleState::kUninitialized, "invalid init no transition");
    }

    // ---- session DTO: all wire keys ----
    {
        json::Value v;
        std::string err;
        CHECK(json::parse(data_envelope(kSessionJson), v, err) &&
                  json::parse(v.find("data")->dump(), v, err),
              "session fixture parses");
        const SessionDto s = decode_session(v);
        CHECK(s.account.has_value() && s.account->id == "acc_1" && s.access_token == "access-1" &&
                  s.access_expires_at == "t" && s.refresh_token == "refresh-1" &&
                  s.refresh_expires_at == "t" && s.device_id == "device-1",
              "session DTO full wire keys");
    }

    // ---- v1.1 account deletion and cancellation (POST account/delete + /account/delete/cancel) ----
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"status\":\"PENDING_DELETE\",\"cancelToken\":\"deltok_a\",\"pendingDelete\":true}"));

        const RequestOutcome out = h.client->identity().delete_account();
        CHECK(out.ok, "delete_account ok");
        const DeleteAccountDto d = decode_delete_account(out.data);
        CHECK(d.status == "PENDING_DELETE", "delete status pending");
        CHECK(d.cancel_token.has_value() && *d.cancel_token == "deltok_a", "cancel token parsed");
        CHECK(d.pending_delete, "pendingDelete parsed");
        CHECK(!d.deleted_at.has_value(), "deletedAt absent on pending");

        const TransportRequest& req = h.transport.requests[1];
        CHECK(req.method == "POST", "delete method POST");
        CHECK(req.url == "https://api.example.com/v1/identity/account/delete", "delete url");
        CHECK(req.headers.at("Authorization") == "Bearer access-1", "delete Bearer");
    }
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"status\":\"DELETED\",\"deletedAt\":\"2026-10-12T00:00:00.000Z\"}"));

        const RequestOutcome out = h.client->identity().delete_account();
        CHECK(out.ok, "delete immediate ok");
        const DeleteAccountDto d = decode_delete_account(out.data);
        CHECK(d.status == "DELETED", "delete status deleted");
        CHECK(!d.cancel_token.has_value(), "no cancel token on immediate");
        CHECK(d.deleted_at.has_value() && *d.deleted_at == "2026-10-12T00:00:00.000Z",
              "deletedAt parsed");
    }
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope("{}"));

        const RequestOutcome out = h.client->identity().cancel_delete("deltok_a");
        CHECK(out.ok, "cancel_delete ok");
        const TransportRequest& req = h.transport.requests[1];
        CHECK(req.method == "POST", "cancel method POST");
        CHECK(req.url == "https://api.example.com/v1/identity/account/delete/cancel", "cancel url");
        CHECK(req.headers.find("Authorization") == req.headers.end(), "cancel anonymous");
        CHECK(req.json_body == "{\"cancelToken\":\"deltok_a\"}", "cancel body");
    }

    // ---- v1.1 oauth.md (POST oauth/exchange + oauth/bind, GET bindings +
    // DELETE bindings/{provider}) ----
    {
        Harness h;
        CHECK(h.client->init(), "init ok");
        h.transport.enqueue(200, data_envelope(
            "{\"account\":{\"id\":\"acc_oa\",\"type\":\"OAUTH\",\"status\":\"ACTIVE\","
            "\"createdAt\":\"t\"},\"accessToken\":\"access-oa\","
            "\"accessExpiresAt\":\"t\",\"refreshToken\":\"refresh-oa\","
            "\"refreshExpiresAt\":\"t\",\"deviceId\":\"device-oa\"}"));

        const RequestOutcome out = h.client->oauth_exchange(
            OAuthExchangeRequest{"google", "ok.sub-1", std::string("ID_TOKEN"),
                                 std::string("device-oa"), std::nullopt});
        CHECK(out.ok, "oauth_exchange ok");
        CHECK(out.data.is_object() && out.data.has("accessToken"), "exchange data present");

        const TransportRequest& req = h.transport.requests[0];
        CHECK(req.method == "POST", "exchange method POST");
        CHECK(req.url == "https://api.example.com/v1/identity/oauth/exchange", "exchange url");
        CHECK(req.headers.find("Authorization") == req.headers.end(), "exchange anonymous");
        CHECK(req.json_body ==
                  "{\"provider\":\"google\",\"token\":\"ok.sub-1\","
                  "\"tokenType\":\"ID_TOKEN\",\"deviceId\":\"device-oa\"}",
              "exchange body (tokenType 缺省不下发)");
        CHECK(h.client->session().access_token() == "access-oa", "exchange session adopted");
    }
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"provider\":\"google\",\"createdAt\":\"2026-10-12T00:00:00.000Z\"}"));

        const RequestOutcome out = h.client->identity().oauth_bind("google", "tok_x");
        CHECK(out.ok, "oauth_bind ok");

        const TransportRequest& req = h.transport.requests[1];
        CHECK(req.method == "POST", "bind method POST");
        CHECK(req.url == "https://api.example.com/v1/identity/oauth/bind", "bind url");
        CHECK(req.headers.at("Authorization") == "Bearer access-1", "bind Bearer");
        CHECK(req.json_body == "{\"provider\":\"google\",\"token\":\"tok_x\"}", "bind body");
    }
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope("{}"));
        h.transport.enqueue(200, data_envelope("{}"));  // idempotent: a repeated unbind still returns 200

        CHECK(h.client->identity().oauth_unbind("google").ok, "unbind 1 ok");
        CHECK(h.client->identity().oauth_unbind("google").ok, "unbind 2 ok");
        for (std::size_t i = 1; i <= 2; i++) {
            const TransportRequest& req = h.transport.requests[i];
            CHECK(req.method == "DELETE", "unbind method DELETE");
            CHECK(req.url == "https://api.example.com/v1/identity/oauth/bindings/google",
                  "unbind url");
            CHECK(req.headers.at("Authorization") == "Bearer access-1", "unbind Bearer");
        }
    }
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(200, data_envelope(
            "{\"items\":[{\"provider\":\"apple\","
            "\"createdAt\":\"2026-10-12T00:00:00.000Z\"},"
            "{\"provider\":\"google\",\"createdAt\":\"2026-10-13T00:00:00.000Z\"}]}"));

        const RequestOutcome out = h.client->identity().oauth_bindings();
        CHECK(out.ok, "oauth_bindings ok");
        const OAuthBindingListDto list = decode_oauth_bindings(out.data);
        CHECK(list.items.size() == 2, "bindings count");  // ascending; the contract does not return subject
        CHECK(list.items[0].provider == "apple" && list.items[0].created_at ==
                  "2026-10-12T00:00:00.000Z", "bindings[0]");
        CHECK(list.items[1].provider == "google", "bindings[1]");
        CHECK(list.next_cursor.empty(), "no nextCursor = 末页");
    }

    // ---- status-code fallback mapping table (the conservative choice without a JSON body; retryability follows the code) ----
    {
        CHECK(std::string(fallback_wire(401).wire) == "COMMON_UNAUTHENTICATED" &&
                  !fallback_wire(401).retryable, "401 → unauthenticated, no retry");
        CHECK(std::string(fallback_wire(403).wire) == "COMMON_PERMISSION_DENIED" &&
                  !fallback_wire(403).retryable, "403 → permission denied, no retry");
        CHECK(std::string(fallback_wire(404).wire) == "COMMON_NOT_FOUND" &&
                  !fallback_wire(404).retryable, "404 → not found, no retry");
        CHECK(std::string(fallback_wire(429).wire) == "RATE_LIMITED" &&
                  fallback_wire(429).retryable, "429 → rate limited, retry");
        CHECK(std::string(fallback_wire(501).wire) == "COMMON_CAPABILITY_DISABLED" &&
                  !fallback_wire(501).retryable, "501 → capability disabled, no retry");
        CHECK(std::string(fallback_wire(503).wire) == "COMMON_UNAVAILABLE" &&
                  fallback_wire(503).retryable, "5xx → unavailable, retry");
        CHECK(std::string(fallback_wire(418).wire) == "COMMON_INTERNAL" &&
                  !fallback_wire(418).retryable, "other status → internal, no retry");
    }

    // ---- Retry-After parsing: absent/empty/negative = none; seconds → milliseconds ----
    {
        CHECK(retry_after_ms({}) == -1, "retry-after absent → -1");
        CHECK(retry_after_ms({{"retry-after", ""}}) == -1, "retry-after empty → -1");
        CHECK(retry_after_ms({{"retry-after", "-5"}}) == -1, "retry-after negative → -1");
        CHECK(retry_after_ms({{"retry-after", "2"}}) == 2000, "retry-after seconds → ms");
    }

    // ---- empty body / non-JSON body: fall back by status rather than being misjudged as success ----
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(403, "");
        const RequestOutcome empty = h.client->api().request("GET", "/v1/player/profile", nullptr, true);
        CHECK(!empty.ok && empty.error.wire == "COMMON_PERMISSION_DENIED", "empty body → status wire");
        CHECK(empty.error.http == 403 && !empty.error.retryable, "empty body not retryable");
        CHECK(empty.error.message.find("empty response body") != std::string::npos, "empty body reason");

        h.transport.enqueue(200, "<html>maintenance</html>");
        const RequestOutcome html = h.client->api().request("GET", "/v1/player/profile", nullptr, true);
        CHECK(!html.ok && html.error.wire == "COMMON_INTERNAL", "non-JSON body → status wire");
        CHECK(html.error.message.find("non-JSON response body") != std::string::npos, "non-JSON body reason");
    }

    // ---- an empty-body 5xx goes through backoff retry (the error is still returned once attempts are exhausted) ----
    {
        Harness h;
        h.sign_in();
        h.transport.enqueue(503, "");
        h.transport.enqueue(503, "");
        h.transport.enqueue(503, "");
        const RequestOutcome out = h.client->api().request("GET", "/v1/player/profile", nullptr, true);
        CHECK(!out.ok && out.error.wire == "COMMON_UNAVAILABLE" && out.error.retryable,
              "empty 5xx stays retryable after attempts exhausted");
        CHECK(h.transport.requests.size() == 4, "login + three attempts on retryable 5xx");
        CHECK(h.sleeps.size() == 2, "backoff sleeps between attempts only");
    }

    // ---- sleep not injected: construction falls back to the real backoff default (only verifies usability, no real sleep happens) ----
    {
        FakeTransport t;
        t.enqueue(200, data_envelope("{}"));
        ApiClientOptions options;
        options.config = {"https://api.example.com", "game_demo", "prod"};
        options.transport = &t;  // sleep unset → the default backoff is installed at construction
        ApiClient api(std::move(options));
        CHECK(api.request("GET", "/v1/app/environment", nullptr, false).ok,
              "default-sleep client serves a successful request");
    }

    // ---- sleep not injected and a backoff is actually needed: the default real sleep is used (1ms policy, does not stretch the test duration) ----
    {
        FakeTransport t;
        t.enqueue(503, "");  // empty-body 5xx → retryable
        t.enqueue(200, data_envelope("{}"));
        ApiClientOptions options;
        options.config = {"https://api.example.com", "game_demo", "prod"};
        options.transport = &t;             // sleep unset → the default real backoff
        options.retry.max_attempts = 2;
        options.retry.base_delay_ms = 1;    // the real sleep sleeps only 1ms
        ApiClient api(std::move(options));
        const RequestOutcome out = api.request("GET", "/v1/app/environment", nullptr, false);
        CHECK(out.ok && t.requests.size() == 2, "default backoff retries once then succeeds");
    }

    // ---- AUTH_TOKEN_EXPIRED + refresh succeeds but there is no token source: replay once, no Bearer attached ----
    {
        FakeTransport t;
        t.enqueue(401, error_envelope("AUTH_TOKEN_EXPIRED", "expired"));
        t.enqueue(200, data_envelope("{}"));
        ApiClientOptions options;
        options.config = {"https://api.example.com", "game_demo", "prod"};
        options.transport = &t;
        options.retry.max_attempts = 1;  // only allow the refresh replay, do not enter the backoff loop
        options.refresh_hook = []() { return true; };
        ApiClient api(std::move(options));  // no access_token_provider
        const RequestOutcome out = api.request("GET", "/v1/app/environment", nullptr, false);
        CHECK(out.ok, "replay succeeds after refresh");
        CHECK(t.requests.size() == 2, "exactly one replay");
        CHECK(t.requests[1].headers.find("Authorization") == t.requests[1].headers.end(),
              "replay carries no Bearer when no token provider");
    }

    // ---- refresh failure: the original error is returned directly, no replay ----
    {
        FakeTransport t;
        t.enqueue(401, error_envelope("AUTH_TOKEN_EXPIRED", "expired"));
        ApiClientOptions options;
        options.config = {"https://api.example.com", "game_demo", "prod"};
        options.transport = &t;
        options.refresh_hook = []() { return false; };
        ApiClient api(std::move(options));
        const RequestOutcome out = api.request("GET", "/v1/app/environment", nullptr, false);
        CHECK(!out.ok && out.error.wire == "AUTH_TOKEN_EXPIRED", "refresh declined keeps error");
        CHECK(t.requests.size() == 1, "no replay when refresh declines");
    }

    // ---- refresh is refused outright when there is no local session (no refresh packet is sent) ----
    {
        Harness h;
        h.client->init();
        CHECK(!h.client->session().refresh(), "refresh without a stored session is refused");
        CHECK(h.transport.requests.empty(), "no refresh packet when no session");
    }

    if (gFailed > 0) {
        std::printf("ue core tests: %d failed\n", gFailed);
        return 1;
    }
    std::printf("ue core tests: all green\n");
    return 0;
}
