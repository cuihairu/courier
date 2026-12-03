// L2 Core: contract errors (isomorphic to cocos courierError.ts / unity CourierApiError).
// Branching decisions recognize only the wire code (errors.md: message is human-readable and mutable, and must not be branched on);
// unregistered codes are tolerated and fall back to a default (contract versioning.md: unknown codes are tolerated).
// UE has no exception contract: errors come back in RequestOutcome and are never thrown.
#ifndef COURIER_CORE_COURIER_ERROR_HPP
#define COURIER_CORE_COURIER_ERROR_HPP

#include <cstdint>
#include <string>

#include "../contract/errors.hpp"

namespace courier {

struct CourierApiError {
    /// The wire code verbatim (unregistered codes are kept as-is — tolerating unknowns is the caller's fallback).
    std::string wire;
    /// Registered codes are mapped to the enum; unregistered = false (the enum value is meaningless).
    bool registered = false;
    ErrorCode code = ErrorCode::kCount;
    int http = 0;
    bool retryable = false;
    std::string trace_id;
    /// Retry-After header (milliseconds; contract errors.md: consumed by the backoff retry).
    bool has_retry_after = false;
    std::int64_t retry_after_ms = 0;
    /// Human-readable text (must not be branched on).
    std::string message;

    static CourierApiError make(std::string wire, std::string message, int http, bool retryable,
                                std::string trace_id = std::string(),
                                std::int64_t retry_after_ms = -1) {
        CourierApiError e;
        e.wire = std::move(wire);
        e.message = std::move(message);
        e.http = http;
        e.retryable = retryable;
        e.trace_id = std::move(trace_id);
        e.registered = parse_error_code(e.wire.c_str(), e.code);
        if (retry_after_ms >= 0) {
            e.has_retry_after = true;
            e.retry_after_ms = retry_after_ms;
        }
        return e;
    }
};

/// Degradation signal check: 501 COMMON_CAPABILITY_DISABLED (capability not wired up; the caller hides the entry point).
inline bool is_capability_disabled(const CourierApiError& e) {
    return e.wire == "COMMON_CAPABILITY_DISABLED";
}

}  // namespace courier

#endif  // COURIER_CORE_COURIER_ERROR_HPP
