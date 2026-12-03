# M3 branding client (contract branding.md Frozen v1). The SDK passes the raw JSON through -- zero interpretation,
# zero rendering, zero caching policy (caching belongs to the host / integrator); fallback rules and consumption live entirely in the integrator's UI.
# 501 capability not wired -> data:null (UI all defaults). Anonymously callable: the login page already needs branding.

class_name CourierBrandingService

const PATH := "/v1/app/branding"

var api: CourierApiClient
var _cached: Variant = null


func _init(a: CourierApiClient) -> void:
	api = a


## The most recent successful fetch; null = never fetched.
var cached_branding: Variant:
	get:
		return _cached


## Fetch branding assets (version + business fields passed through). 501 -> data:null (not-enabled state, UI all defaults).
func fetch() -> Dictionary:
	# Anonymous (withAuth=false): consumed on the login page.
	var r: Dictionary = await api.request("GET", PATH, null, false)
	if bool(r.get("ok", false)):
		_cached = r["data"]
		return r
	if CourierApiError.is_capability_disabled(r.get("error", {})):
		return {"ok": true, "data": null}
	return r


## Refetch criterion after a branding.updated event: refetch is needed only when the event version differs from the cache
## (same version is ignored, no re-render); never fetched -> always refetch.
func needs_refetch(event_version: int) -> bool:
	return _cached == null or int(_cached["version"]) != event_version
