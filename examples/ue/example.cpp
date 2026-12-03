// Courier UE SDK minimal runnable example: setup → login → fetch announcements → file a ticket.
//
// The SDK pure-logic layer (contract/core/service) has zero engine dependencies and compiles standalone as ISO C++17, so this example
// exercises the whole chain under g++; when moving into the engine, only one piece changes: swap Transport for the engine Http module adapter,
// keeping the same shape (takes a TransportRequest, returns a TransportResult, network anomalies normalized to TransportError).
//
// Run:
//   1) start the local gateway: cd gateway && go build -o /tmp/courier-gateway ./cmd/gateway
//      && /tmp/courier-gateway (default :8080, overridable via COURIER_GATEWAY_ADDR)
//   2) g++ -std=c++17 -Wall -Wextra examples/ue/example.cpp
//        -Isdks/ue/service -Isdks/ue/core -Isdks/ue/contract -o /tmp/ue_example
//      /tmp/ue_example <endpoint>   # e.g.: /tmp/ue_example http://127.0.0.1:18099
//
// There are only two integration points: CourierConfig (gameId/env = scope headers) + the Transport adapter.
// Note: the UE side has no CourierServices facade yet, so domain services are constructed directly with ApiClient* (same as the TS construction).
#include <arpa/inet.h>
#include <netdb.h>
#include <sys/socket.h>

#include <cctype>
#include <cstdlib>
#include <cstring>
#include <iostream>
#include <map>
#include <string>
#include <unistd.h>

#include "courier_client.hpp"
#include "announcement_service.hpp"
#include "support_service.hpp"

namespace {

using namespace courier;

// Example POSIX socket transport: HTTP/1.1 + Connection: close, with chunked response support.
// In the engine, swap it for the UE Http module (async callbacks bridged onto the game thread); this class is then discarded.
class SocketTransport final : public Transport {
public:
    TransportResult send(const TransportRequest& request) override {
        TransportResult result;
        std::string host, port, path;
        if (!split_url(request.url, host, port, path)) {
            result.error.message = "bad url: " + request.url;
            return result;
        }
        int fd = ::socket(AF_INET, SOCK_STREAM, 0);
        if (fd < 0) {
            result.error.message = "socket failed";
            return result;
        }
        timeval tv{};
        tv.tv_sec = request.timeout_ms / 1000;
        tv.tv_usec = (request.timeout_ms % 1000) * 1000;
        ::setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &tv, sizeof(tv));
        ::setsockopt(fd, SOL_SOCKET, SO_SNDTIMEO, &tv, sizeof(tv));

        addrinfo hints{};
        hints.ai_family = AF_INET;
        hints.ai_socktype = SOCK_STREAM;
        addrinfo* list = nullptr;
        if (::getaddrinfo(host.c_str(), port.c_str(), &hints, &list) != 0 || list == nullptr) {
            ::close(fd);
            result.error.message = "resolve failed: " + host;
            return result;
        }
        bool connected = ::connect(fd, list->ai_addr, list->ai_addrlen) == 0;
        ::freeaddrinfo(list);
        if (!connected) {
            ::close(fd);
            result.error.message = "connect failed: " + host + ":" + port;
            return result;
        }

        // Request line + headers (the SDK already supplies scope/Authorization/UA) + an optional JSON body.
        std::string wire = request.method + " " + path + " HTTP/1.1\r\nHost: " + host + "\r\n";
        for (const auto& kv : request.headers) {
            wire += kv.first + ": " + kv.second + "\r\n";
        }
        if (!request.json_body.empty()) {
            wire += "Content-Type: application/json\r\n";
            wire += "Content-Length: " + std::to_string(request.json_body.size()) + "\r\n";
        }
        wire += "Connection: close\r\n\r\n";
        if (!request.json_body.empty()) {
            wire += request.json_body;
        }
        if (!send_all(fd, wire)) {
            ::close(fd);
            result.error.message = "write failed";
            return result;
        }

        std::string raw;
        char buf[4096];
        ssize_t n;
        while ((n = ::recv(fd, buf, sizeof(buf), 0)) > 0) {
            raw.append(buf, static_cast<size_t>(n));
        }
        ::close(fd);
        if (!parse_response(raw, result)) {
            result.ok = false;
            if (result.error.message.empty()) result.error.message = "bad response";
        }
        return result;
    }

private:
    static bool split_url(const std::string& url, std::string& host, std::string& port,
                          std::string& path) {
        const std::string scheme = "http://";
        if (url.rfind(scheme, 0) != 0) return false;  // the example only speaks plaintext; the online gateway sits behind a TLS reverse proxy
        const size_t slash = url.find('/', scheme.size());
        const std::string authority =
            slash == std::string::npos ? url.substr(scheme.size()) : url.substr(scheme.size(), slash - scheme.size());
        path = slash == std::string::npos ? "/" : url.substr(slash);
        const size_t colon = authority.find(':');
        if (colon == std::string::npos) {
            host = authority;
            port = "80";
        } else {
            host = authority.substr(0, colon);
            port = authority.substr(colon + 1);
        }
        return !host.empty();
    }

    static bool send_all(int fd, const std::string& data) {
        size_t off = 0;
        while (off < data.size()) {
            const ssize_t n = ::send(fd, data.data() + off, data.size() - off, 0);
            if (n <= 0) return false;
            off += static_cast<size_t>(n);
        }
        return true;
    }

    static std::string lower(std::string s) {
        for (char& c : s) c = static_cast<char>(std::tolower(static_cast<unsigned char>(c)));
        return s;
    }

    static bool parse_response(const std::string& raw, TransportResult& result) {
        const size_t head_end = raw.find("\r\n\r\n");
        if (head_end == std::string::npos) return false;
        const std::string head = raw.substr(0, head_end);
        std::string body = raw.substr(head_end + 4);

        size_t line_end = head.find("\r\n");
        const std::string status_line = line_end == std::string::npos ? head : head.substr(0, line_end);
        // "HTTP/1.1 200 OK" → take the middle segment
        const size_t sp1 = status_line.find(' ');
        const size_t sp2 = status_line.find(' ', sp1 + 1);
        if (sp1 == std::string::npos || sp2 == std::string::npos) return false;
        result.response.status_code = std::atoi(status_line.c_str() + sp1 + 1);

        bool chunked = false;
        while (line_end != std::string::npos) {
            const size_t start = line_end + 2;
            line_end = head.find("\r\n", start);
            const std::string line = line_end == std::string::npos
                                         ? head.substr(start)
                                         : head.substr(start, line_end - start);
            const size_t colon = line.find(':');
            if (colon == std::string::npos) continue;
            result.response.headers[lower(line.substr(0, colon))] = line.substr(colon + 1);
        }
        const auto te = result.response.headers.find("transfer-encoding");
        if (te != result.response.headers.end() && te->second.find("chunked") != std::string::npos) {
            chunked = true;
        }
        result.response.body = chunked ? decode_chunked(body) : body;
        result.ok = true;
        return true;
    }

    static std::string decode_chunked(const std::string& in) {
        std::string out;
        size_t pos = 0;
        while (pos < in.size()) {
            const size_t eol = in.find("\r\n", pos);
            if (eol == std::string::npos) break;
            const size_t size = std::strtoul(in.substr(pos, eol - pos).c_str(), nullptr, 16);
            if (size == 0) break;  // last chunk
            out.append(in, eol + 2, size);
            pos = eol + 2 + size + 2;  // skip the chunk body + CRLF
        }
        return out;
    }
};

}  // namespace

int main(int argc, char** argv) {
    const std::string endpoint = argc > 1 ? argv[1] : "http://127.0.0.1:8080";

    // 1) Setup: config is the scope (gameId/env), and the transport is the integrator's adapter;
    //    passing nullptr for token_store = the built-in in-memory store; a real integration swaps in the platform secure store.
    SocketTransport transport;
    CourierClientOptions opts;
    opts.config = CourierConfig{endpoint, "game_demo", "prod"};
    opts.transport = &transport;
    opts.sleep = [](int) {};  // the example does not wait out retry intervals
    CourierClient client(opts);

    // Init: with an empty store no request is sent; it only puts the lifecycle machine into Ready (needed by the login orchestration that follows).
    if (!client.init()) {
        std::cerr << "init failed" << std::endl;
        return 1;
    }

    // 2) Login: silent guest login (does not block entry into the game); the response data is the session (account + tokens).
    GuestRequest guest;
    guest.device_id = "example-device-1";
    const RequestOutcome login = client.guest_login(guest);
    if (!login.ok) {
        std::cerr << "login failed: " << login.error.wire << std::endl;
        return 1;
    }
    const json::Value* account = login.data.find("account");
    const std::string acc_id = account != nullptr ? json::get_str(*account, "id") : "";
    std::cout << "login: type=" << (account != nullptr ? json::get_str(*account, "type") : "")
              << " id=" << acc_id << std::endl;

    // 3) Fetch announcements: anonymously visible; an empty list is normal when the local gateway has no published data.
    AnnouncementService announcements(&client.api());
    const auto page = announcements.list(20);
    if (!page.ok) {
        std::cerr << "announcements failed: " << page.error.wire << std::endl;
        return 1;
    }
    std::cout << "announcements: " << page.data.items.size() << std::endl;
    for (const AnnouncementDto& item : page.data.items) {
        std::cout << "  [" << item.severity << "] " << item.title << std::endl;
    }

    // 4) File a ticket: after submitting, pull the detail; the messages include the player's first body.
    SupportService support(&client.api());
    CreateTicketRequest create;
    create.title = "示例:闪退反馈";
    create.body = "启动即崩溃,登录账号 " + acc_id;
    const auto ticket = support.create_ticket(create);
    if (!ticket.ok) {
        std::cerr << "create ticket failed: " << ticket.error.wire << std::endl;
        return 1;
    }
    std::cout << "ticket: id=" << ticket.data.id << " status=" << ticket.data.status << std::endl;

    const auto detail = support.get_ticket(ticket.data.id);
    if (!detail.ok) {
        std::cerr << "ticket detail failed: " << detail.error.wire << std::endl;
        return 1;
    }
    std::cout << "detail: messages=" << detail.data.messages.size() << std::endl;
    std::cout << "example: done" << std::endl;
    return 0;
}
