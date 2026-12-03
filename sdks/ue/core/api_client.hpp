// L2 Core: API client (isomorphic to cocos apiClient.ts / unity ApiClient) — attaches scope headers,
// sends requests, parses the envelope, retries with backoff per retryable, and replays once after refresh_hook
// reissues credentials on AUTH_TOKEN_EXPIRED (automatic refresh, contract auth.md "access expiry").
// UE has no exception contract: errors come back in RequestOutcome; the calls are synchronous (asynchrony on the engine side is provided by L3).
#ifndef COURIER_CORE_API_CLIENT_HPP
#define COURIER_CORE_API_CLIENT_HPP

#include <chrono>
#include <cstdint>
#include <cstdlib>
#include <functional>
#include <map>
#include <string>
#include <thread>

#include "courier_error.hpp"
#include "json.hpp"
#include "transport.hpp"
#include "types.hpp"

namespace courier {

/// Scope headers (contract scope.md: mandatory on every request).
struct ScopeHeaders {
    static constexpr const char* kGameId = "X-Courier-Game-Id";
    static constexpr const char* kEnv = "X-Courier-Env";
};

/// Backoff policy (only retryable errors are retried; Retry-After seconds take priority, otherwise a fixed interval).
struct RetryPolicy {
    int max_attempts = 3;
    int base_delay_ms = 300;
};

/// Request outcome: data is valid when ok (may be a null value); otherwise error is valid.
struct RequestOutcome {
    bool ok = false;
    json::Value data;
    CourierApiError error;
};

/// Picks a fallback wire code from the HTTP status (a conservative mapping for network/gateway anomalies without a JSON body).
struct FallbackWire {
    const char* wire;
    bool retryable;
};

inline FallbackWire fallback_wire(int status) {
    if (status == 401) return {"COMMON_UNAUTHENTICATED", false};
    if (status == 403) return {"COMMON_PERMISSION_DENIED", false};
    if (status == 404) return {"COMMON_NOT_FOUND", false};
    if (status == 429) return {"RATE_LIMITED", true};
    if (status == 501) return {"COMMON_CAPABILITY_DISABLED", false};
    if (status >= 500) return {"COMMON_UNAVAILABLE", true};
    return {"COMMON_INTERNAL", status >= 500 || status == 429};
}

/// Retry-After header (contract unit: seconds) → milliseconds; absent/invalid = -1 (none).
inline std::int64_t retry_after_ms(const std::map<std::string, std::string>& headers) {
    const auto it = headers.find("retry-after");
    if (it == headers.end() || it->second.empty()) {
        return -1;
    }
    const double seconds = std::strtod(it->second.c_str(), nullptr);
    if (seconds < 0) {
        return -1;
    }
    return static_cast<std::int64_t>(seconds * 1000);
}

/// Envelope parse result (data and error are mutually exclusive; empty/non-JSON body → status-code fallback wire).
struct EnvelopeResult {
    bool has_data = false;
    json::Value data;
    bool has_error = false;
    CourierApiError error;
};

inline EnvelopeResult parse_envelope(const TransportResponse& response) {
    EnvelopeResult out;
    // Network/gateway anomalies may carry no JSON body (a 5xx returned directly by the gateway, a dropped connection): fall back by status.
    bool all_ws = true;
    for (const char ch : response.body) {
        if (ch != ' ' && ch != '\t' && ch != '\n' && ch != '\r') { all_ws = false; break; }
    }
    if (all_ws) {
        const FallbackWire fb = fallback_wire(response.status_code);
        out.has_error = true;
        out.error = CourierApiError::make(fb.wire,
            "empty response body (HTTP " + std::to_string(response.status_code) + ")",
            response.status_code, fb.retryable || response.status_code >= 500);
        return out;
    }
    json::Value envelope;
    std::string parse_err;
    if (!json::parse(response.body, envelope, parse_err) || !envelope.is_object()) {
        const FallbackWire fb = fallback_wire(response.status_code);
        out.has_error = true;
        out.error = CourierApiError::make(fb.wire,
            "non-JSON response body (HTTP " + std::to_string(response.status_code) + ")",
            response.status_code, fb.retryable || response.status_code >= 500);
        return out;
    }
    if (const json::Value* err = envelope.find("error"); err && err->is_object()) {
        const std::string wire = json::get_str(*err, "code");
        // The envelope's retryable field wins; the frozen mapping of registered codes fills in missing fields as a fallback.
        bool retryable = false;
        if (const json::Value* r = err->find("retryable"); r && r->is_bool()) {
            retryable = r->as_bool();
        } else {
            ErrorCode code = ErrorCode::kCount;
            if (parse_error_code(wire.c_str(), code)) {
                retryable = error_spec(code).retryable;
            }
        }
        out.has_error = true;
        out.error = CourierApiError::make(wire, json::get_str(*err, "message"),
            response.status_code, retryable, json::get_str(envelope, "traceId"),
            retry_after_ms(response.headers));
        return out;
    }
    out.has_data = true;
    if (const json::Value* data = envelope.find("data"); data != nullptr) {
        out.data = *data;
    }
    return out;
}

struct ApiClientOptions {
    CourierConfig config;
    Transport* transport = nullptr;
    RetryPolicy retry;
    /// Fetches the access token fresh on every request (automatically the new value after rotation); empty = anonymous request.
    std::function<std::string()> access_token_provider;
    /// Attempts a refresh when the access token is expired (AUTH_TOKEN_EXPIRED); returning true replays the request once.
    std::function<bool()> refresh_hook;
    /// Backoff sleep (injected for tests; the real sleep by default).
    std::function<void(int)> sleep;
};

class ApiClient {
public:
    explicit ApiClient(ApiClientOptions options) : options_(std::move(options)) {
        if (!options_.sleep) {
            options_.sleep = [](int ms) {
                std::this_thread::sleep_for(std::chrono::milliseconds(ms));
            };
        }
    }

    /// Sends a request and decodes the envelope; failures return via outcome.error (branches only recognize the wire code).
    /// body = nullptr means no request body.
    RequestOutcome request(const std::string& method, const std::string& path,
                           const json::Value* body, bool with_auth) {
        std::map<std::string, std::string> headers{
            {ScopeHeaders::kGameId, options_.config.game_id},
            {ScopeHeaders::kEnv, options_.config.env},
        };
        std::string token;
        if (with_auth && options_.access_token_provider) {
            token = options_.access_token_provider();
        }
        if (with_auth && token.empty()) {
            // Local pre-check: when unauthenticated, no packet is sent (contract COMMON_UNAUTHENTICATED).
            RequestOutcome out;
            out.error = CourierApiError::make("COMMON_UNAUTHENTICATED", "not authenticated", 401, false);
            return out;
        }
        if (!token.empty()) {
            headers["Authorization"] = "Bearer " + token;
        }
        if (body != nullptr) {
            headers["Content-Type"] = "application/json";
        }

        TransportRequest request;
        request.method = method;
        request.url = trimmed_endpoint() + path;
        request.headers = headers;
        request.json_body = body != nullptr ? body->dump() : std::string();
        request.timeout_ms = 10000;

        bool refreshed = false;
        for (int attempt = 1;; attempt++) {
            CourierApiError error;
            if (TransportResult tr = options_.transport->send(request); !tr.ok) {
                // Network failure/timeout: dependency unavailable (retryable).
                error = CourierApiError::make("COMMON_UNAVAILABLE",
                    "transport failed: " + tr.error.message, 503, true);
            } else {
                EnvelopeResult parsed = parse_envelope(tr.response);
                if (!parsed.has_error) {
                    RequestOutcome out;
                    out.ok = true;
                    out.data = std::move(parsed.data);
                    return out;
                }
                error = std::move(parsed.error);
            }

            // Access token expired: refresh once and replay (not counted toward the backoff retry attempts).
            if (error.wire == "AUTH_TOKEN_EXPIRED" && options_.refresh_hook && !refreshed) {
                refreshed = true;
                if (options_.refresh_hook()) {
                    token = options_.access_token_provider ? options_.access_token_provider() : std::string();
                    if (!token.empty()) {
                        request.headers["Authorization"] = "Bearer " + token;
                    }
                    attempt--;  // the replay is not counted toward the backoff retry attempts
                    continue;
                }
                RequestOutcome out;
                out.error = std::move(error);
                return out;
            }

            if (error.retryable && attempt < options_.retry.max_attempts) {
                options_.sleep(retry_delay_ms(error));
                continue;
            }
            RequestOutcome out;
            out.error = std::move(error);
            return out;
        }
    }

private:
    std::string trimmed_endpoint() const {
        std::string endpoint = options_.config.endpoint;
        while (!endpoint.empty() && endpoint.back() == '/') {
            endpoint.pop_back();
        }
        return endpoint;
    }

    /// Retry interval: Retry-After (seconds) takes priority, otherwise base_delay_ms.
    int retry_delay_ms(const CourierApiError& error) const {
        return error.has_retry_after ? static_cast<int>(error.retry_after_ms)
                                     : options_.retry.base_delay_ms;
    }

    ApiClientOptions options_;
};

}  // namespace courier

#endif  // COURIER_CORE_API_CLIENT_HPP
