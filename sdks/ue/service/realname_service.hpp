// L2 Service: post-auth real-name domain client (contract realname.md Frozen v1; consent group v1.1, F31).
// Red line: the name and ID number are transmitted only via submit, once; the SDK never caches, persists, or logs them;
// the consent birthDate carries the same red line (transmitted only via declare_age once, the UI shows only the year);
// playtime-report and consent/s2s/* are S2S endpoints (F30/v1.1), not wrapped by the SDK — the integrator's server calls them directly.
#ifndef COURIER_SERVICE_REALNAME_SERVICE_HPP
#define COURIER_SERVICE_REALNAME_SERVICE_HPP

#include <cstdint>
#include <optional>
#include <string>

#include "../core/api_client.hpp"
#include "../core/courier_error.hpp"
#include "service_dto.hpp"

namespace courier {

/// Real-name status (UNVERIFIED/PENDING_REVIEW/VERIFIED/REJECTED; isMinor is sent only once VERIFIED).
struct RealNameStatusDto {
    std::string state;
    std::optional<bool> isMinor;
    std::optional<std::string> verifiedAt;
};

/// Playable window query (F28): when playable=false, nextWindowAt carries the next window.
struct RealNameCurfewDto {
    bool playable = false;
    std::optional<std::string> nextWindowAt;
};

/// Charge limit check (F29): a limit field of 0 means not sent.
struct RealNameChargeDto {
    bool allowed = false;
    std::optional<std::int64_t> singleLimitCents;
    std::optional<std::int64_t> monthlyLimitCents;
    std::optional<std::int64_t> monthlyUsedCents;
};

inline RealNameStatusDto decode_realname_status(const json::Value& v) {
    RealNameStatusDto d;
    d.state = json::get_str(v, "state");
    if (const json::Value* m = v.find("isMinor"); m && m->is_bool()) d.isMinor = m->as_bool();
    std::string s;
    if (json::get_opt_str(v, "verifiedAt", s)) d.verifiedAt = s;
    return d;
}

inline RealNameCurfewDto decode_realname_curfew(const json::Value& v) {
    RealNameCurfewDto d;
    d.playable = json::get_bool(v, "playable", false);
    std::string s;
    if (json::get_opt_str(v, "nextWindowAt", s)) d.nextWindowAt = s;
    return d;
}

inline RealNameChargeDto decode_realname_charge(const json::Value& v) {
    RealNameChargeDto d;
    d.allowed = json::get_bool(v, "allowed", false);
    if (const json::Value* f = v.find("singleLimitCents"); f && f->is_number()) {
        d.singleLimitCents = f->as_int();
    }
    if (const json::Value* f = v.find("monthlyLimitCents"); f && f->is_number()) {
        d.monthlyLimitCents = f->as_int();
    }
    if (const json::Value* f = v.find("monthlyUsedCents"); f && f->is_number()) {
        d.monthlyUsedCents = f->as_int();
    }
    return d;
}

/// Consent status (consent v1.1 six states: UNDECLARED/ADULT/PENDING_PARENT/GRANTED/DENIED/REVOKED;
/// timestamp fields are sent only in the corresponding state; the verdict is delivered by the server, and the client must not infer it on its own).
struct ConsentStatusDto {
    std::string state;
    std::optional<std::string> declaredAt;
    std::optional<std::string> grantedAt;
    std::optional<std::string> revokedAt;
    std::optional<std::string> requestExpiresAt;
};

/// VPC parent-verification request receipt (idempotent during PENDING_PARENT: returns the same requestId while not expired).
struct ConsentRequestDto {
    std::string requestId;
    std::string requestExpiresAt;
};

inline ConsentStatusDto decode_consent_status(const json::Value& v) {
    ConsentStatusDto d;
    d.state = json::get_str(v, "state");
    std::string s;
    if (json::get_opt_str(v, "declaredAt", s)) d.declaredAt = s;
    if (json::get_opt_str(v, "grantedAt", s)) d.grantedAt = s;
    if (json::get_opt_str(v, "revokedAt", s)) d.revokedAt = s;
    if (json::get_opt_str(v, "requestExpiresAt", s)) d.requestExpiresAt = s;
    return d;
}

inline ConsentRequestDto decode_consent_request(const json::Value& v) {
    ConsentRequestDto d;
    d.requestId = json::get_str(v, "requestId");
    d.requestExpiresAt = json::get_str(v, "requestExpiresAt");
    return d;
}

/// Consent-domain-specific degradation: a 501 capability-off maps to the contract's "not enabled" (nullopt) and does not take the error path;
/// other errors (arguments/rate-limit/network) return with result.error as usual, and the caller branches (no new error codes).
template <typename T>
inline ServiceOutcome<std::optional<T>> consent_or_disabled(
    ApiClient* api, const char* method, const std::string& path, const json::Value* body,
    T (*decode)(const json::Value&)) {
    RequestOutcome out = api->request(method, path, body, true);
    ServiceOutcome<std::optional<T>> result;
    if (out.ok) {
        result.ok = true;
        result.data = decode(out.data);
    } else if (is_capability_disabled(out.error)) {
        result.ok = true;
        result.data = std::nullopt;
    } else {
        result.error = out.error;
    }
    return result;
}

/// RealName.Consent age gate / parental consent (contract realname.md v1.1, F31; mounted at /v1/realname/consent/*).
/// Disabled by default: a 501 → nullopt, the integrator hides the age-gate UI, and the error path is not entered (same as the real-name domain v1).
/// The OnConsentChanged callback is reserved: it would consume SSE realname.consent.updated (the same frame shape as config.updated),
/// with event dispatch on the integrator side; the SDK does not build in a subscription; the diagnostics stop-emission linkage after REVOKED is a reserved diagnostics slot.
class ConsentService {
public:
    explicit ConsentService(ApiClient* api) : api_(api) {}

    /// Consent status query. Capability not enabled → nullopt.
    ServiceOutcome<std::optional<ConsentStatusDto>> status() {
        return consent_or_disabled(api_, "GET", "/v1/realname/consent/status", nullptr,
                                   &decode_consent_status);
    }

    /// Age declaration (the response is the verdict; anti-rollback: a repeated declaration only takes effect if it tightens).
    /// Red line: birthDate is transmitted in this call only once, and the SDK does not cache it, does not persist it, and does not put it into diagnostics collection.
    ServiceOutcome<std::optional<ConsentStatusDto>> declare_age(const std::string& birth_date) {
        json::Value body = json::Value::object();
        body.set("birthDate", json::Value::str(birth_date));
        return consent_or_disabled(api_, "POST", "/v1/realname/consent/declare-age", &body,
                                   &decode_consent_status);
    }

    /// Initiate a VPC parent-consent request (only the PENDING_PARENT state can initiate; idempotent during the request: the same requestId is returned while not expired).
    ServiceOutcome<std::optional<ConsentRequestDto>> request_parent_consent() {
        json::Value body = json::Value::object();  // contract empty body {}
        return consent_or_disabled(api_, "POST", "/v1/realname/consent/parent-consent/request",
                                   &body, &decode_consent_request);
    }

private:
    ApiClient* api_;
};

class RealNameService {
public:
    /// Nested consent surface (contract v1.1 projection RealName.Consent).
    ConsentService consent;

    explicit RealNameService(ApiClient* api) : consent(api), api_(api) {}

    /// Submit verification (F27). REJECTED/PENDING_REVIEW are also valid submission outcomes, not exceptions.
    /// Capability not enabled (501) → null, the caller hides the real-name UI, and the error path is not entered.
    ServiceOutcome<std::optional<RealNameStatusDto>> submit(const std::string& name,
                                                            const std::string& id_number) {
        json::Value body = json::Value::object();
        body.set("name", json::Value::str(name));
        body.set("idNumber", json::Value::str(id_number));
        RequestOutcome out = api_->request("POST", "/v1/realname/verify", &body, true);
        ServiceOutcome<std::optional<RealNameStatusDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_realname_status(out.data);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Status query (F27). Capability not enabled → null.
    ServiceOutcome<std::optional<RealNameStatusDto>> status() {
        RequestOutcome out = api_->request("GET", "/v1/realname/status", nullptr, true);
        ServiceOutcome<std::optional<RealNameStatusDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_realname_status(out.data);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Playable window query (F28). Capability not enabled → null (the integrator decides on its own whether to restrict).
    ServiceOutcome<std::optional<RealNameCurfewDto>> curfew() {
        RequestOutcome out = api_->request("GET", "/v1/realname/curfew", nullptr, true);
        ServiceOutcome<std::optional<RealNameCurfewDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_realname_curfew(out.data);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Charge limit check (F29): the pre-check before placing a payment order; capability not enabled → null (does not block payment, the integrator decides).
    ServiceOutcome<std::optional<RealNameChargeDto>> charge_check(std::int64_t amount_cents) {
        json::Value body = json::Value::object();
        body.set("amountCents", json::Value::integer(amount_cents));
        RequestOutcome out = api_->request("POST", "/v1/realname/charge-check", &body, true);
        ServiceOutcome<std::optional<RealNameChargeDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_realname_charge(out.data);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

private:
    ApiClient* api_;
};

}  // namespace courier

#endif  // COURIER_SERVICE_REALNAME_SERVICE_HPP
