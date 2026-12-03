// L2 Service: announcement domain client (contract announcement.md: a player-side read-only projection).
// List/detail go through ApiClient (scope headers, Bearer, envelope and retry all belong to L2).
#ifndef COURIER_SERVICE_ANNOUNCEMENT_SERVICE_HPP
#define COURIER_SERVICE_ANNOUNCEMENT_SERVICE_HPP

#include "../core/api_client.hpp"
#include "../core/types.hpp"
#include "service_dto.hpp"

namespace courier {

class AnnouncementService {
public:
    /// default_language: the integrator passes CourierConfig.language (F76); unset in config = not attached.
    explicit AnnouncementService(ApiClient* api, std::string default_language = std::string())
        : api_(api), default_language_(std::move(default_language)) {}

    /// Visible announcement list (paged; limit defaults to 20 with a maximum of 100, the cursor returns nextCursor).
    ServiceOutcome<Page<AnnouncementDto>> list(int limit, const std::string& cursor = "") {
        return list(limit, cursor, AnnouncementQuery{});
    }

    /// Visible announcement list (v1.1 targeting): an absent query dimension does not filter; a detail filtered out
    /// → typed ANNOUNCEMENT_NOT_FOUND.
    ServiceOutcome<Page<AnnouncementDto>> list(int limit, const std::string& cursor,
                                               const AnnouncementQuery& query) {
        std::string path = "/v1/announcements?limit=" + std::to_string(limit);
        if (!cursor.empty()) {
            path += "&cursor=" + url_encode(cursor);
        }
        append_dim(path, "platform", query.platform);
        append_dim(path, "appVersion", query.appVersion);
        append_dim(path, "region", query.region);
        append_dim(path, "language", query.language);
        // F76 multi-language content: the configured locale auto-attaches language (list only); an explicit query.language overrides,
        // and an unset config attaches nothing (consistent with the v1 behavior). The row's language metadata does not take part in matching.
        if ((!query.language.has_value() || query.language->empty()) && !default_language_.empty()) {
            path += "&language=" + url_encode(default_language_);
        }
        RequestOutcome out = api_->request("GET", path, nullptr, true);
        ServiceOutcome<Page<AnnouncementDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_page(out.data, decode_announcement);
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Announcement detail; invisible/absent → typed ANNOUNCEMENT_NOT_FOUND (404, not retried).
    ServiceOutcome<AnnouncementDto> get(const std::string& id) {
        RequestOutcome out =
            api_->request("GET", "/v1/announcements/" + url_encode(id), nullptr, true);
        ServiceOutcome<AnnouncementDto> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_announcement(out.data);
        } else {
            result.error = out.error;
        }
        return result;
    }

private:
    static void append_dim(std::string& path, const char* key,
                           const std::optional<std::string>& value) {
        if (value.has_value() && !value->empty()) {
            path += std::string("&") + key + "=" + url_encode(*value);
        }
    }

    ApiClient* api_;
    std::string default_language_;
};

}  // namespace courier

#endif  // COURIER_SERVICE_ANNOUNCEMENT_SERVICE_HPP
