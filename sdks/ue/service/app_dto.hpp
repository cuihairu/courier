// L2 Service App/Config/Branding domain DTOs (contracts app.md / config.md / branding.md Frozen v1).
// items/fields are arbitrary JSON values passed through verbatim (the SDK does not re-validate — the integrator's schema changes are the consumer's problem).
#ifndef COURIER_SERVICE_APP_DTO_HPP
#define COURIER_SERVICE_APP_DTO_HPP

#include <optional>
#include <string>

#include "../core/json.hpp"

namespace courier {

/// Remote config snapshot: configVersion (hot-effect criterion) + the full key-value set matching the criteria.
struct AppConfigDto {
    std::int64_t configVersion = 0;
    json::Value items = json::Value::object();
};

/// Branding assets: version (hot-effect criterion) + business fields passed through (zero interpretation by the SDK; all consumption happens in the integrator's UI).
struct BrandingDto {
    std::int64_t version = 0;
    json::Value fields = json::Value::object();
};

/// Version check: forceUpdate = appVersion < minVersion (server-side verdict).
struct AppVersionDto {
    std::string latestVersion;
    std::string minVersion;
    std::optional<std::string> updateUrl;  // optional (absent in the payload means a missing key, contract app.md)
    bool forceUpdate = false;
};

/// Maintenance status: estimatedRecoveryAt/message optional (absent in the payload means a missing key).
struct AppMaintenanceDto {
    bool inMaintenance = false;
    std::optional<std::string> estimatedRecoveryAt;
    std::optional<std::string> message;
};

/// Environment echo: init-time validation (to catch a misconfigured environment).
struct AppEnvironmentDto {
    std::string gameId;
    std::string env;
};

// ---- Decoding (wire JSON → DTO; safe on missing fields) ----

inline AppConfigDto decode_app_config(const json::Value& v) {
    AppConfigDto d;
    d.configVersion = json::get_i64(v, "configVersion", 0);
    if (const json::Value* items = v.find("items"); items && items->is_object()) {
        d.items = *items;
    }
    return d;
}

inline BrandingDto decode_branding(const json::Value& v) {
    BrandingDto d;
    d.version = json::get_i64(v, "version", 0);
    d.fields = v;
    return d;
}

inline AppVersionDto decode_app_version(const json::Value& v) {
    AppVersionDto d;
    d.latestVersion = json::get_str(v, "latestVersion");
    d.minVersion = json::get_str(v, "minVersion");
    std::string s;
    if (json::get_opt_str(v, "updateUrl", s)) d.updateUrl = s;
    d.forceUpdate = json::get_bool(v, "forceUpdate", false);
    return d;
}

inline AppMaintenanceDto decode_app_maintenance(const json::Value& v) {
    AppMaintenanceDto d;
    d.inMaintenance = json::get_bool(v, "inMaintenance", false);
    std::string s;
    if (json::get_opt_str(v, "estimatedRecoveryAt", s)) d.estimatedRecoveryAt = s;
    if (json::get_opt_str(v, "message", s)) d.message = s;
    return d;
}

inline AppEnvironmentDto decode_app_environment(const json::Value& v) {
    AppEnvironmentDto d;
    d.gameId = json::get_str(v, "gameId");
    d.env = json::get_str(v, "env");
    return d;
}

}  // namespace courier

#endif  // COURIER_SERVICE_APP_DTO_HPP
