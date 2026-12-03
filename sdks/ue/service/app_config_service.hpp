// L2 Service: remote config client (contract config.md Frozen v1).
// Client requirements: fetch on startup / entering the foreground; after a config.updated event arrives, decide a refetch via needs_refetch
// (the same version means ignore); if the refetch fails, keep using the cache (config is an accelerator, not a dependency).
#ifndef COURIER_SERVICE_APP_CONFIG_SERVICE_HPP
#define COURIER_SERVICE_APP_CONFIG_SERVICE_HPP

#include <string>

#include "../core/api_client.hpp"
#include "../core/courier_error.hpp"
#include "../core/types.hpp"
#include "app_dto.hpp"
#include "service_dto.hpp"

namespace courier {

class AppConfigService {
public:
    explicit AppConfigService(ApiClient* api) : api_(api) {}

    /// The last successful fetch (cache); nullptr = never fetched.
    const AppConfigDto* cached_config() const {
        return has_cached_ ? &cached_ : nullptr;
    }

    /// Fetch the full key-value set matching the current criteria (platform/appVersion/region optional; an absent dimension takes no part in filtering).
    /// 501 capability not wired → an empty result (v0 + empty items, the integrator falls back to built-in defaults, and the error path is not entered).
    ServiceOutcome<AppConfigDto> fetch(const std::string& platform = "",
                                       const std::string& app_version = "",
                                       const std::string& region = "") {
        std::string path = "/v1/app/config";
        std::string query;
        if (!platform.empty()) {
            query += (query.empty() ? "?" : "&") + std::string("platform=") + url_encode(platform);
        }
        if (!app_version.empty()) {
            query += (query.empty() ? "?" : "&") + std::string("appVersion=") + url_encode(app_version);
        }
        if (!region.empty()) {
            query += (query.empty() ? "?" : "&") + std::string("region=") + url_encode(region);
        }
        RequestOutcome out = api_->request("GET", path + query, nullptr, true);
        ServiceOutcome<AppConfigDto> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_app_config(out.data);
            cached_ = result.data;
            has_cached_ = true;
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = AppConfigDto{};  // v0 + empty items
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// The refetch criterion after a config.updated event arrives: a refetch is needed only when the event version differs from the cache
    /// (the same version is ignored, no re-render); never fetched → always refetch.
    bool needs_refetch(std::int64_t event_config_version) const {
        return !has_cached_ || cached_.configVersion != event_config_version;
    }

    /// Get a value; a missing key returns nullptr (the value as-is, the type is narrowed by the integrator).
    const json::Value* get(const std::string& key) const {
        if (has_cached_) {
            return cached_.items.find(key);
        }
        return nullptr;
    }

private:
    ApiClient* api_;
    AppConfigDto cached_;
    bool has_cached_ = false;
};

}  // namespace courier

#endif  // COURIER_SERVICE_APP_CONFIG_SERVICE_HPP
