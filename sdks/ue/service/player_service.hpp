// L2 Service: player profile client (contract player.md Frozen v1). All four endpoints are Bearer;
// 501 capability not wired → null (the caller hides the profile UI, the capability quietly does not exist).
// Same red line as the contract: the SDK does not collect email/phone/device/behavior fields; character data belongs to each game.
#ifndef COURIER_SERVICE_PLAYER_SERVICE_HPP
#define COURIER_SERVICE_PLAYER_SERVICE_HPP

#include <cstdint>
#include <optional>
#include <string>
#include <vector>

#include "../core/api_client.hpp"
#include "../core/courier_error.hpp"
#include "../core/types.hpp"
#include "../contract/envelope.hpp"
#include "service_dto.hpp"

namespace courier {

/// Account profile (lazily created: the first fetch returns the default profile, displayName Player).
struct PlayerProfileDto {
    std::string displayName;
    std::optional<std::string> avatarUrl;
    std::string createdAt;
    std::string updatedAt;
};

/// Bound character (boundAt ascending; isolated per scope).
struct PlayerCharacterDto {
    std::string playerId;
    std::string boundAt;
};

inline PlayerProfileDto decode_player_profile(const json::Value& v) {
    PlayerProfileDto d;
    d.displayName = json::get_str(v, "displayName");
    std::string s;
    if (json::get_opt_str(v, "avatarUrl", s)) d.avatarUrl = s;
    d.createdAt = json::get_str(v, "createdAt");
    d.updatedAt = json::get_str(v, "updatedAt");
    return d;
}

inline PlayerCharacterDto decode_player_character(const json::Value& v) {
    PlayerCharacterDto d;
    d.playerId = json::get_str(v, "playerId");
    d.boundAt = json::get_str(v, "boundAt");
    return d;
}

class PlayerService {
public:
    explicit PlayerService(ApiClient* api) : api_(api) {}

    /// Fetch the account profile (lazily created).
    ServiceOutcome<std::optional<PlayerProfileDto>> get_profile() {
        RequestOutcome out = api_->request("GET", "/v1/player/profile", nullptr, true);
        ServiceOutcome<std::optional<PlayerProfileDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_player_profile(out.data);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Update the profile: an empty displayName/avatarUrl means "leave the field unchanged" (an empty string is not sent);
    /// the response body is authoritative (the server-trimmed value) and the caller refreshes the UI from the returned value.
    ServiceOutcome<std::optional<PlayerProfileDto>> update_profile(
        const std::string& display_name, const std::string& avatar_url) {
        json::Value body = json::Value::object();
        if (!display_name.empty()) body.set("displayName", json::Value::str(display_name));
        if (!avatar_url.empty()) body.set("avatarUrl", json::Value::str(avatar_url));
        RequestOutcome out = api_->request("PATCH", "/v1/player/profile", &body, true);
        ServiceOutcome<std::optional<PlayerProfileDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_player_profile(out.data);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// The bound-character map for this game (boundAt ascending; scope isolation, server semantics).
    ServiceOutcome<std::optional<Page<PlayerCharacterDto>>> list_characters() {
        RequestOutcome out = api_->request("GET", "/v1/player/characters", nullptr, true);
        ServiceOutcome<std::optional<Page<PlayerCharacterDto>>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_page(out.data, decode_player_character);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Bind a character: idempotent (a repeated bind returns the existing record); the limit is 50 per account per game.
    ServiceOutcome<std::optional<PlayerCharacterDto>> bind_character(const std::string& player_id) {
        json::Value body = json::Value::object();
        body.set("playerId", json::Value::str(player_id));
        RequestOutcome out = api_->request("POST", "/v1/player/characters", &body, true);
        ServiceOutcome<std::optional<PlayerCharacterDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_player_character(out.data);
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

#endif  // COURIER_SERVICE_PLAYER_SERVICE_HPP
