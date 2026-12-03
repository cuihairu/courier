# M3 remote-config client (contract config.md Frozen v1).
# Client requirements: fetch on startup / entering foreground; after a config.updated event arrives, decide a
# refetch via needs_refetch (same version is ignored); a failed refetch keeps the cache (config is an accelerator, not a dependency).

class_name CourierAppConfigService

const PATH := "/v1/app/config"

var api: CourierApiClient
var _cached: Variant = null


func _init(a: CourierApiClient) -> void:
	api = a


## The most recent successful fetch (cache); null = never fetched.
var cached_config: Variant:
	get:
		return _cached


## Fetch the full key-value set matching the current criteria (platform/app_version/region optional; empty = not part of the filter).
## 501 capability not wired -> an empty result (v0 + empty items, the integrator uses built-in defaults, no error path);
## other errors (auth/rate-limit/network) return {ok:false, error} as usual.
func fetch(platform: String = "", app_version: String = "", region: String = "") -> Dictionary:
	var q := _param("", "platform", platform)
	q = _param(q, "appVersion", app_version)
	q = _param(q, "region", region)
	var r: Dictionary = await api.request("GET", PATH + q, null, true)
	if bool(r.get("ok", false)):
		_cached = r["data"]
		return r
	if CourierApiError.is_capability_disabled(r.get("error", {})):
		return {"ok": true, "data": {"configVersion": 0, "items": {}}}
	return r


## Refetch criterion after a config.updated event: refetch is needed only when the event version differs from the cache
## (same version is ignored, no re-render); never fetched -> always refetch.
func needs_refetch(event_config_version: int) -> bool:
	return _cached == null or int(_cached["configVersion"]) != event_config_version


## Get a value; a missing key returns null (value as-is, the integrator narrows the type).
func get_value(key: String) -> Variant:
	if _cached == null:
		return null
	return (_cached as Dictionary)["items"].get(key)


# Query-string assembly (empty-value parameters are not part of the filter).
func _param(q: String, key: String, value: String) -> String:
	if value == "":
		return q
	return q + ("&" if q != "" else "?") + key + "=" + value.uri_encode()
