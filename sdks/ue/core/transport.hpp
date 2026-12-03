// L2 Core transport abstraction (isomorphic to cocos transport.ts / unity ITransport): each platform implements it,
// and the rest of the SDK has zero platform references. On the UE side the L3 adapter implements it with the engine's Http module; tests inject a
// scripted fake. Transport failures (network/timeout) are normalized into TransportError — ApiClient maps them to
// COMMON_UNAVAILABLE and the existing retry contract applies.
#ifndef COURIER_CORE_TRANSPORT_HPP
#define COURIER_CORE_TRANSPORT_HPP

#include <map>
#include <string>

namespace courier {

struct TransportRequest {
    std::string method;
    std::string url;
    std::map<std::string, std::string> headers;
    std::string json_body;  // empty = no request body
    int timeout_ms = 10000;
};

struct TransportResponse {
    int status_code = 0;
    std::map<std::string, std::string> headers;  // keys are lower-cased (normalized by the implementation)
    std::string body;
};

struct TransportError {
    std::string message;
};

struct TransportResult {
    bool ok = false;
    TransportResponse response;
    TransportError error;
};

struct Transport {
    virtual ~Transport() = default;
    virtual TransportResult send(const TransportRequest& request) = 0;
};

}  // namespace courier

#endif  // COURIER_CORE_TRANSPORT_HPP
