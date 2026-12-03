# M3 player-profile client (contract player.md Frozen v1). All four endpoints are Bearer;
# 501 capability not wired -> data:null (the caller hides the profile UI, the capability quietly does not exist).
# Same red line as the contract: the SDK never collects email/phone/device/behavior fields; character data belongs to each game.

class_name CourierPlayerService

const PREFIX := "/v1/player"

var api: CourierApiClient


func _init(a: CourierApiClient) -> void:
	api = a


## Fetch the account profile (lazily created).
func get_profile() -> Dictionary:
	return await _send_or_disabled("GET", PREFIX + "/profile", null)


## Update the profile: an empty string = leave that field unchanged (empty strings are not sent; the UE-side isomorphic convention);
## the response body is authoritative (the server-trimmed values), the caller refreshes the UI from the return value.
func update_profile(display_name: String = "", avatar_url: String = "") -> Dictionary:
	var body := {}
	if display_name != "":
		body["displayName"] = display_name
	if avatar_url != "":
		body["avatarUrl"] = avatar_url
	return await _send_or_disabled("PATCH", PREFIX + "/profile", body)


## Mapping of characters bound to this game (ascending by boundAt; isolated by scope, server-side semantics).
func list_characters() -> Dictionary:
	return await _send_or_disabled("GET", PREFIX + "/characters", null)


## Bind a character: idempotent (re-binding returns the existing record); cap of 50 per account per game.
func bind_character(player_id: String) -> Dictionary:
	return await _send_or_disabled("POST", PREFIX + "/characters", {"playerId": player_id})


# Degradation semantics: 501 capability off -> {ok:true, data:null} (hide the profile UI, no error path); other errors as usual.
func _send_or_disabled(method: String, path: String, body: Variant) -> Dictionary:
	var r: Dictionary = await api.request(method, path, body, true)
	if not bool(r.get("ok", false)) and CourierApiError.is_capability_disabled(r.get("error", {})):
		return {"ok": true, "data": null}
	return r
