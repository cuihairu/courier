// L2 Core shared types (contracts auth.md / primitives.md; wire camelCase, time RFC3339 ms UTC).
// DTOs treat ../../docs/contract/ as the single source of truth; optional field = absent/type mismatch means default.
#ifndef COURIER_CORE_TYPES_HPP
#define COURIER_CORE_TYPES_HPP

#include <cstdint>
#include <optional>
#include <string>
#include <vector>

#include "json.hpp"

namespace courier {

/// URL path-segment encoding (everything outside RFC 3986 unreserved becomes %XX; used for device IDs/cursors/keywords).
inline std::string url_encode(const std::string& raw) {
    static const char* kHex = "0123456789ABCDEF";
    std::string out;
    for (const unsigned char c : raw) {
        if ((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
            c == '-' || c == '_' || c == '.' || c == '~') {
            out += static_cast<char>(c);
        } else {
            out += '%';
            out += kHex[c >> 4];
            out += kHex[c & 0x0F];
        }
    }
    return out;
}

/// Connection config (endpoint may omit the trailing slash; ApiClient normalizes).
struct CourierConfig {
    std::string endpoint;
    std::string game_id;
    std::string env;
    std::string language{};  // player locale (RFC 5646, F76): announcement list auto-appends language param; omitted when unset
};

/// Account (contract auth.md data model; email is absent for GUEST).
struct AccountDto {
    std::string id;
    std::string type;  // EMAIL / GUEST
    std::optional<std::string> email;
    std::string status;  // ACTIVE / DISABLED
    std::string created_at;
};

/// Session (login/rotation response data). accountId is not exposed (the gateway omits it); account-switch detection uses account.id.
struct SessionDto {
    std::optional<AccountDto> account;
    std::string access_token;
    std::string access_expires_at;
    std::string refresh_token;
    std::string refresh_expires_at;
    std::string device_id;
};

/// GET /v1/identity/session (current session info).
struct SessionInfoDto {
    std::optional<AccountDto> account;
    std::string session_id;
    std::string device_id;
};

/// Bound device (GET /v1/identity/devices page item; id is the server-side row ID, platform optional).
struct DeviceDto {
    std::string id;
    std::string device_id;
    std::optional<std::string> platform;
    std::string created_at;
};

struct DeviceListDto {
    std::vector<DeviceDto> items;
    std::string next_cursor;
};

/// POST /v1/identity/account/delete response (v1.1): PENDING_DELETE carries a one-shot cancel_token;
/// DELETED (immediate deletion: GUEST or grace period configured to 0) carries deleted_at.
struct DeleteAccountDto {
    std::string status;  // PENDING_DELETE / DELETED
    std::optional<std::string> cancel_token;
    bool pending_delete = false;
    std::optional<std::string> deleted_at;
};

/// Register/login request (contract auth.md F1/F2).
struct CredentialsRequest {
    std::string email;
    std::string password;
};

/// Guest login request (idempotent per device).
struct GuestRequest {
    std::string device_id;
    std::optional<std::string> platform;
};

/// Email bind request (guest upgrade; Bearer).
struct BindRequest {
    std::string email;
    std::string password;
};

/// Third-party credential exchange request (contract oauth.md v1.1: the SDK does not bundle third-party SDKs; the integrator
/// obtains credentials on their own; credentials are sent once and never cached locally; token_type defaults to ID_TOKEN).
struct OAuthExchangeRequest {
    std::string provider;
    std::string token;
    std::optional<std::string> token_type;  // ID_TOKEN / ACCESS_TOKEN / CODE
    std::optional<std::string> device_id;
    std::optional<std::string> platform;
};

/// Bound third-party identity (contract oauth.md GET bindings: subject is not returned, preventing client-side leakage).
struct OAuthBindingDto {
    std::string provider;
    std::string created_at;
};

struct OAuthBindingListDto {
    std::vector<OAuthBindingDto> items;
    std::string next_cursor;
};

// ---- Decoding (wire JSON → DTO; safe on missing fields) ----

inline AccountDto decode_account(const json::Value& v) {
    AccountDto d;
    d.id = json::get_str(v, "id");
    d.type = json::get_str(v, "type");
    std::string email;
    if (json::get_opt_str(v, "email", email)) {
        d.email = email;
    }
    d.status = json::get_str(v, "status");
    d.created_at = json::get_str(v, "createdAt");
    return d;
}

inline SessionDto decode_session(const json::Value& v) {
    SessionDto d;
    if (const json::Value* acc = v.find("account"); acc && acc->is_object()) {
        d.account = decode_account(*acc);
    }
    d.access_token = json::get_str(v, "accessToken");
    d.access_expires_at = json::get_str(v, "accessExpiresAt");
    d.refresh_token = json::get_str(v, "refreshToken");
    d.refresh_expires_at = json::get_str(v, "refreshExpiresAt");
    d.device_id = json::get_str(v, "deviceId");
    return d;
}

inline SessionInfoDto decode_session_info(const json::Value& v) {
    SessionInfoDto d;
    if (const json::Value* acc = v.find("account"); acc && acc->is_object()) {
        d.account = decode_account(*acc);
    }
    d.session_id = json::get_str(v, "sessionId");
    d.device_id = json::get_str(v, "deviceId");
    return d;
}

inline DeviceListDto decode_device_list(const json::Value& v) {
    DeviceListDto d;
    if (const json::Value* items = v.find("items"); items && items->is_array()) {
        for (const json::Value& item : items->items()) {
            DeviceDto dev;
            dev.id = json::get_str(item, "id");
            dev.device_id = json::get_str(item, "deviceId");
            std::string platform;
            if (json::get_opt_str(item, "platform", platform)) {
                dev.platform = platform;
            }
            dev.created_at = json::get_str(item, "createdAt");
            d.items.push_back(std::move(dev));
        }
    }
    json::get_opt_str(v, "nextCursor", d.next_cursor);
    return d;
}

inline DeleteAccountDto decode_delete_account(const json::Value& v) {
    DeleteAccountDto d;
    d.status = json::get_str(v, "status");
    std::string s;
    if (json::get_opt_str(v, "cancelToken", s)) {
        d.cancel_token = s;
    }
    if (const json::Value* p = v.find("pendingDelete"); p && p->is_bool()) {
        d.pending_delete = p->as_bool();
    }
    if (json::get_opt_str(v, "deletedAt", s)) {
        d.deleted_at = s;
    }
    return d;
}

inline OAuthBindingListDto decode_oauth_bindings(const json::Value& v) {
    OAuthBindingListDto d;
    if (const json::Value* items = v.find("items"); items && items->is_array()) {
        for (const json::Value& item : items->items()) {
            OAuthBindingDto b;
            b.provider = json::get_str(item, "provider");
            b.created_at = json::get_str(item, "createdAt");
            d.items.push_back(std::move(b));
        }
    }
    json::get_opt_str(v, "nextCursor", d.next_cursor);
    return d;
}

// ---- Encoding (DTO → wire JSON; optional fields omitted when unset) ----

inline json::Value encode_credentials(const CredentialsRequest& r) {
    json::Value v = json::Value::object();
    v.set("email", json::Value::str(r.email));
    v.set("password", json::Value::str(r.password));
    return v;
}

inline json::Value encode_guest(const GuestRequest& r) {
    json::Value v = json::Value::object();
    v.set("deviceId", json::Value::str(r.device_id));
    if (r.platform.has_value()) {
        v.set("platform", json::Value::str(*r.platform));
    }
    return v;
}

inline json::Value encode_bind(const BindRequest& r) {
    json::Value v = json::Value::object();
    v.set("email", json::Value::str(r.email));
    v.set("password", json::Value::str(r.password));
    return v;
}

inline json::Value encode_cancel_delete(const std::string& cancel_token) {
    json::Value v = json::Value::object();
    v.set("cancelToken", json::Value::str(cancel_token));
    return v;
}

inline json::Value encode_oauth_exchange(const OAuthExchangeRequest& r) {
    json::Value v = json::Value::object();
    v.set("provider", json::Value::str(r.provider));
    v.set("token", json::Value::str(r.token));
    if (r.token_type.has_value()) {
        v.set("tokenType", json::Value::str(*r.token_type));
    }
    if (r.device_id.has_value()) {
        v.set("deviceId", json::Value::str(*r.device_id));
    }
    if (r.platform.has_value()) {
        v.set("platform", json::Value::str(*r.platform));
    }
    return v;
}

inline json::Value encode_oauth_bind(const std::string& provider, const std::string& token) {
    json::Value v = json::Value::object();
    v.set("provider", json::Value::str(provider));
    v.set("token", json::Value::str(token));
    return v;
}

inline json::Value encode_session(const SessionDto& s) {
    json::Value v = json::Value::object();
    if (s.account.has_value()) {
        json::Value acc = json::Value::object();
        acc.set("id", json::Value::str(s.account->id));
        acc.set("type", json::Value::str(s.account->type));
        if (s.account->email.has_value()) {
            acc.set("email", json::Value::str(*s.account->email));
        }
        acc.set("status", json::Value::str(s.account->status));
        acc.set("createdAt", json::Value::str(s.account->created_at));
        v.set("account", std::move(acc));
    }
    v.set("accessToken", json::Value::str(s.access_token));
    v.set("accessExpiresAt", json::Value::str(s.access_expires_at));
    v.set("refreshToken", json::Value::str(s.refresh_token));
    v.set("refreshExpiresAt", json::Value::str(s.refresh_expires_at));
    v.set("deviceId", json::Value::str(s.device_id));
    return v;
}
}  // namespace courier

#endif  // COURIER_CORE_TYPES_HPP
