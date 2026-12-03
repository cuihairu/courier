// L2 Service: application status client (contract app.md Frozen v1). All three endpoints work anonymously (they must stay queryable during maintenance);
// 501 capability not wired → null (skip the version/maintenance checks and log in directly; the capability quietly does not exist).
// 503 APP_MAINTENANCE / 426 APP_VERSION_UNSUPPORTED remain typed errors as usual (registered in the envelope);
// the caller routes to a maintenance page / update guide accordingly; the SDK never opens the store automatically.
#ifndef COURIER_SERVICE_APP_SERVICE_HPP
#define COURIER_SERVICE_APP_SERVICE_HPP

#include <optional>
#include <string>

#include "../core/api_client.hpp"
#include "../core/courier_error.hpp"
#include "../core/types.hpp"
#include "app_dto.hpp"
#include "service_dto.hpp"

namespace courier {

class AppService {
public:
    explicit AppService(ApiClient* api) : api_(api) {}

    /// Version check: reporting appVersion takes part in the forceUpdate verdict (unset = no verdict); platform optional.
    ServiceOutcome<std::optional<AppVersionDto>> check_update(const std::string& app_version = "",
                                                             const std::string& platform = "") {
        std::string path = "/v1/app/version";
        std::string query;
        if (!app_version.empty()) {
            query += (query.empty() ? "?" : "&") + std::string("appVersion=") + url_encode(app_version);
        }
        if (!platform.empty()) {
            query += (query.empty() ? "?" : "&") + std::string("platform=") + url_encode(platform);
        }
        RequestOutcome out = api_->request("GET", path + query, nullptr, false);
        ServiceOutcome<std::optional<AppVersionDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_app_version(out.data);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Maintenance status query: the data source for the maintenance page; estimatedRecoveryAt drives the polling cadence.
    ServiceOutcome<std::optional<AppMaintenanceDto>> check_maintenance() {
        RequestOutcome out = api_->request("GET", "/v1/app/maintenance", nullptr, false);
        ServiceOutcome<std::optional<AppMaintenanceDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_app_maintenance(out.data);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Environment echo: after init, verifies the scope matches the gateway (to catch a misconfigured environment).
    ServiceOutcome<std::optional<AppEnvironmentDto>> get_environment() {
        RequestOutcome out = api_->request("GET", "/v1/app/environment", nullptr, false);
        ServiceOutcome<std::optional<AppEnvironmentDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_app_environment(out.data);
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

#endif  // COURIER_SERVICE_APP_SERVICE_HPP
