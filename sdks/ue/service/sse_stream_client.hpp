// L2 messages streaming orchestration (pure logic, no platform references): the contract messages.md
// GET /v1/messages/stream long-lived connection client. Isomorphic to unity SseStreamClient / cocos
// sseStreamClient.ts / godot CourierSseStream. Platform network details live in the SseSource
// implementation (engine wiring stays on the L3 integration surface); this piece owns the reconnection orchestration:
// 501 → capability_disabled (degrades to pure pull, no retry), 401 → unauthenticated, both terminal and finished via on_closed;
// exponential backoff reconnection on disconnect (1s start, 60s cap, Retry-After seconds header takes priority); a connection that
// received events resets the backoff when it drops (a healthy connection != a failed one); a clean stop is driven by the should_stop predicate
// (wired by the engine side to the main loop/pause signal); Authorization is fetched fresh per attempt via token_provider; lines are
// fed to the SseParser one by one, and unknown events are tolerated.
#ifndef COURIER_SERVICE_SSE_STREAM_CLIENT_HPP
#define COURIER_SERVICE_SSE_STREAM_CLIENT_HPP

#include <functional>
#include <map>
#include <string>

#include "../core/sse_stream.hpp"
#include "sse_parser.hpp"

namespace courier {

/// Header keys lower-cased (contract transport key convention; isomorphic to unity Lowercased / cocos lowerKeys).
inline std::map<std::string, std::string> lowercased(const std::map<std::string, std::string>& headers) {
    std::map<std::string, std::string> out;
    for (const auto& kv : headers) {
        std::string key = kv.first;
        for (char& c : key) {
            if (c >= 'A' && c <= 'Z') {
                c += 'a' - 'A';
            }
        }
        out[key] = kv.second;
    }
    return out;
}

/// Retry-After (contract unit: seconds) → milliseconds; absent/invalid = 0. Header keys must already be lower-cased.
inline int parse_retry_after_ms(const std::map<std::string, std::string>& headers) {
    const auto it = headers.find("retry-after");
    if (it == headers.end()) {
        return 0;
    }
    int seconds = 0;
    try {
        seconds = std::stoi(it->second);
    } catch (...) {
        return 0;
    }
    return seconds > 0 ? seconds * 1000 : 0;
}

/// The outcome of one connection attempt.
struct SseAttemptOutcome {
    std::string reason;           // sse_close_reasons::*
    bool healthy = false;         // received events (healthy connection: resets the backoff)
    int retry_after_ms = 0;
};

struct SseStreamClientOptions {
    SseSource* source = nullptr;  // non-owning; the lifetime is held by the integrator
    int backoff_base_ms = 1000;
    int backoff_max_ms = 60000;
    std::function<void(int)> sleep;  // backoff sleep (injected for tests; the real sleep by default)
};

class SseStreamClient {
public:
    using OnEvent = std::function<void(const SseEvent&)>;
    using OnClosed = std::function<void(const std::string&)>;

    /// The backoff milliseconds computed before the last reconnect (diagnostic/test observation surface; includes the Retry-After priority value).
    int last_delay_ms = 0;

    explicit SseStreamClient(const SseStreamClientOptions& options) : options_(options) {
        if (!options_.sleep) {
            options_.sleep = [](int) {};  // placeholder default: callers usually need to inject one (see the run comment)
        }
    }

    /// Long-lived loop: until should_stop returns true or a terminal state is hit (501/401). on_event receives parsed frames,
    /// on_closed receives the closing reason. It blocks synchronously, and the backoff wait goes through sleep (injected for tests;
    /// on the engine side the integrator should inject a frame-safe yield, to avoid actually blocking inside a Tick).
    void run(const SseStreamRequest& request, const OnEvent& on_event, const OnClosed& on_closed,
             const std::function<bool()>& should_stop = {}) {
        int attempt = 0;
        while (!should_stop || !should_stop()) {
            const SseAttemptOutcome outcome = attempt_once(request, on_event, should_stop);
            if (outcome.reason == sse_close_reasons::kStopped) {
                return;
            }
            if (outcome.reason == sse_close_reasons::kCapabilityDisabled ||
                outcome.reason == sse_close_reasons::kUnauthenticated) {
                if (on_closed) {
                    on_closed(outcome.reason);
                }
                return;
            }
            attempt = outcome.healthy ? 0 : attempt + 1;
            last_delay_ms = sse_backoff_delay_ms(attempt, outcome.retry_after_ms,
                options_.backoff_base_ms, options_.backoff_max_ms);
            if (last_delay_ms > 0) {
                options_.sleep(last_delay_ms);
                if (should_stop && should_stop()) {
                    return;  // cancelled during backoff: clean stop
                }
            }
        }
    }

private:
    SseStreamClientOptions options_;

    SseAttemptOutcome attempt_once(const SseStreamRequest& request, const OnEvent& on_event,
        const std::function<bool()>& should_stop) {
        const SseConnectResult result = connect_safe(request);
        if (!result.ok) {
            return should_stop && should_stop()
                ? SseAttemptOutcome{sse_close_reasons::kStopped}
                : SseAttemptOutcome{sse_close_reasons::kDisconnected};
        }
        const int retry_after_ms = parse_retry_after_ms(lowercased(result.stream->headers));
        if (result.stream->status_code == 501) {
            result.stream->close();
            return SseAttemptOutcome{sse_close_reasons::kCapabilityDisabled};
        }
        if (result.stream->status_code == 401) {
            result.stream->close();
            return SseAttemptOutcome{sse_close_reasons::kUnauthenticated};
        }
        bool healthy = false;
        if (result.stream->status_code == 200) {
            SseParser parser;
            for (;;) {
                if (should_stop && should_stop()) {
                    result.stream->close();
                    return SseAttemptOutcome{sse_close_reasons::kStopped};
                }
                const SseReadResult read = result.stream->read_line();
                if (read.eof) {
                    break;  // end of stream = stream dropped, go reconnect
                }
                if (!read.ok) {
                    break;  // network interruption: go reconnect
                }
                const auto event = parser.feed_line(read.line);
                if (event && on_event) {
                    healthy = true;
                    on_event(*event);
                }
            }
        }
        result.stream->close();
        return SseAttemptOutcome{sse_close_reasons::kDisconnected, healthy, retry_after_ms};
    }

    SseConnectResult connect_safe(const SseStreamRequest& request) {
        SseStreamRequest attempt_request = request;
        const std::string token =
            request.token_provider ? request.token_provider() : std::string();
        if (!token.empty()) {
            attempt_request.headers["Authorization"] = "Bearer " + token;  // fetched fresh per connection
        }
        return options_.source ? options_.source->connect(attempt_request)
                               : SseConnectResult{};
    }
};

}  // namespace courier

#endif  // COURIER_SERVICE_SSE_STREAM_CLIENT_HPP

