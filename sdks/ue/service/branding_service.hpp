// L2 Service: branding client (contract branding.md Frozen v1). The SDK passes the raw JSON through — zero
// interpretation, zero rendering, zero caching policy (caching belongs to the host/integrator); the fallback rules and consumption live entirely in the integrator's UI.
// 501 capability not wired → null (all-UI-defaults). Anonymous: the login page has to show branding already.
#ifndef COURIER_SERVICE_BRANDING_SERVICE_HPP
#define COURIER_SERVICE_BRANDING_SERVICE_HPP

#include <optional>
#include <string>

#include "../core/api_client.hpp"
#include "../core/courier_error.hpp"
#include "app_dto.hpp"
#include "service_dto.hpp"

namespace courier {

class BrandingService {
public:
    explicit BrandingService(ApiClient* api) : api_(api) {}

    /// The last successful fetch; nullptr = never fetched.
    const BrandingDto* cached_branding() const {
        return has_cached_ ? &cached_ : nullptr;
    }

    /// Fetch the branding assets (version + business fields passed through). 501 → null (not-enabled state, all-UI-defaults).
    ServiceOutcome<std::optional<BrandingDto>> fetch() {
        RequestOutcome out = api_->request("GET", "/v1/app/branding", nullptr, false);
        ServiceOutcome<std::optional<BrandingDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_branding(out.data);
            cached_ = *result.data;
            has_cached_ = true;
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// The refetch criterion after a branding.updated event arrives: a refetch is needed only when the event version differs from the cache
    /// (the same version is ignored, no re-render); never fetched → always refetch.
    bool needs_refetch(std::int64_t event_version) const {
        return !has_cached_ || cached_.version != event_version;
    }

private:
    ApiClient* api_;
    BrandingDto cached_;
    bool has_cached_ = false;
};

}  // namespace courier

#endif  // COURIER_SERVICE_BRANDING_SERVICE_HPP
