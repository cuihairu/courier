# M3 app-status client (contract app.md Frozen v1). All three endpoints are anonymously callable (still queryable during maintenance);
# 501 capability not wired -> data:null (isomorphic to TS null / UE nullopt: skip the check and log in directly, the capability quietly does not exist).
# 503 APP_MAINTENANCE / 426 APP_VERSION_UNSUPPORTED return typed errors as usual (registered in the envelope),
# and the caller routes to the maintenance page / update prompt accordingly; the SDK never auto-jumps to the store.

class_name CourierAppService

const PREFIX := "/v1/app"

var api: CourierApiClient


func _init(a: CourierApiClient) -> void:
	api = a


## Version check: the reported app_version participates in the forceUpdate decision (empty = no decision); platform is optional.
func check_update(app_version: String = "", platform: String = "") -> Dictionary:
	var q := _param("", "appVersion", app_version)
	q = _param(q, "platform", platform)
	return await _send_or_disabled("GET", PREFIX + "/version" + q)


## Maintenance status query: the data source for the maintenance page; estimatedRecoveryAt drives the polling cadence.
func check_maintenance() -> Dictionary:
	return await _send_or_disabled("GET", PREFIX + "/maintenance")


## Environment echo: after init, verify the scope matches the gateway (debugging a wrong-environment hookup).
func get_environment() -> Dictionary:
	return await _send_or_disabled("GET", PREFIX + "/environment")


# App-domain degradation: 501 capability off -> {ok:true, data:null} (not-enabled state); other errors as usual.
# This domain is anonymous (withAuth=false): it must stay queryable while logged out during maintenance.
func _send_or_disabled(method: String, path: String) -> Dictionary:
	var r: Dictionary = await api.request(method, path, null, false)
	if not bool(r.get("ok", false)) and CourierApiError.is_capability_disabled(r.get("error", {})):
		return {"ok": true, "data": null}
	return r


# Query-string assembly (empty-value parameters are not part of the filter; GDScript Dictionary iteration follows insertion order, so order = call order).
func _param(q: String, key: String, value: String) -> String:
	if value == "":
		return q
	return q + ("&" if q != "" else "?") + key + "=" + value.uri_encode()
