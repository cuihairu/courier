// L2 Core: messages SSE streaming seam (contract messages.md; isomorphic to unity SseStream.cs /
// cocos sseStream.ts). The seam sits in Core (the platform wiring implementation does not reference Service); the reconnection
// orchestration is in Service's SseStreamClient (which depends on SseParser). Same contract as the UE Transport: this file only
// defines the interface and the backoff pure functions, and engine wiring (FlowGraph Http / IHttpRequest chunked reads) stays on the L3
// integration surface; the server must frame with chunked transfer (the in-house Go net/http gateway satisfies this by default).
#ifndef COURIER_CORE_SSE_STREAM_HPP
#define COURIER_CORE_SSE_STREAM_HPP

#include <functional>
#include <map>
#include <memory>
#include <string>

#include "transport.hpp"

namespace courier {

/// The request for one stream connection attempt. The client has already fetched the token fresh per attempt and folded it into
/// headers' "Authorization" (contract: a new connection is validated against the current token); source only passes headers through.
struct SseStreamRequest {
    std::string url;
    std::map<std::string, std::string> headers;      // base headers, excluding Authorization
    std::function<std::string()> token_provider;      // fetched fresh per connection; empty = anonymous
};

/// The result of reading one line (ok = a line is available; eof = end of stream; both false = network interruption).
struct SseReadResult {
    bool ok = false;
    bool eof = false;
    std::string line;             // when ok: the line content (without the newline)
    TransportError error;         // when interrupted: the normalized error message
};

/// One established stream connection: read line by line (end of stream = eof).
class SseStream {
public:
    int status_code = 0;
    std::map<std::string, std::string> headers;      // keys are lower-cased (normalized by the implementation)

    virtual ~SseStream() = default;
    virtual SseReadResult read_line() = 0;
    virtual void close() = 0;
};

/// Connection result (ok = response headers arrived, branch on status_code; not ok = network failure/cancel).
struct SseConnectResult {
    bool ok = false;
    TransportError error;
    std::unique_ptr<SseStream> stream;
};

/// Platform wiring surface: a single connection attempt.
class SseSource {
public:
    virtual ~SseSource() = default;
    virtual SseConnectResult connect(const SseStreamRequest& request) = 0;
};

/// Channel closing reasons (delivered to on_closed).
namespace sse_close_reasons {
inline constexpr char kCapabilityDisabled[] = "capability_disabled";
inline constexpr char kUnauthenticated[] = "unauthenticated";
inline constexpr char kStopped[] = "stopped";
inline constexpr char kDisconnected[] = "disconnected";
}  // namespace sse_close_reasons

/// Reconnect backoff (pure function): base·2^(attempt-1) capped at max; Retry-After (milliseconds) takes priority.
inline int sse_backoff_delay_ms(int attempt, int retry_after_ms, int base_ms, int max_ms) {
    if (retry_after_ms > 0) {
        return retry_after_ms;  // contract semantic rule 3: the Retry-After header takes priority
    }
    if (attempt < 1) {
        attempt = 1;
    }
    int cap = max_ms > 1 ? max_ms : 1;
    int delay = base_ms < 1 ? 1 : base_ms;
    if (delay > cap) {
        delay = cap;
    }
    for (int i = 0; i < attempt - 1 && delay < cap; i++) {
        delay *= 2;
        if (delay > cap) {
            delay = cap;
        }
    }
    return delay;
}

}  // namespace courier

#endif  // COURIER_CORE_SSE_STREAM_HPP
