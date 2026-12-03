# L2 Core session domain (contract auth.md F5-F8): cold-start restore, single-flight refresh rotation,
# logout revocation, device list. Security events (REFRESH_REUSED / TOKEN_REVOKED) -> local sweep.
# Two-stage assembly: session is created first, api is back-filled once built (a cycle can only be wired late).

class_name CourierSessionService

signal _refresh_completed(result: Dictionary)

var api: CourierApiClient
var store: CourierTokenStore
var lifecycle: CourierLifecycle
var _refresh_in_flight: bool = false


func _init(s: CourierTokenStore, lc: CourierLifecycle):
	store = s
	lifecycle = lc


## Two-stage assembly (internal wiring point).
func attach_api(a: CourierApiClient):
	api = a


## Current session (cold start tries to restore from the store).
func current() -> Dictionary:
	var s: Dictionary = store.load()
	return s if not s.is_empty() else {}


## Current access token.
func access_token() -> String:
	var s: Dictionary = store.load()
	return str(s.get("accessToken", "")) if not s.is_empty() else ""


## Persist a new session.
func adopt(session: Dictionary):
	store.save(session)
	var aid := str(session.get("account", {}).get("id", ""))
	lifecycle.report_account_id(aid)


## Local sweep.
func clear():
	store.clear()


## refresh rotation (single-flight: concurrent calls share one request). Returns {ok} or {ok:false, error}.
func refresh() -> Dictionary:
	if _refresh_in_flight:
		var r: Variant = await _refresh_completed
		return r if typeof(r) == TYPE_DICTIONARY else {"ok": false}
	_refresh_in_flight = true
	var result: Dictionary = await _try_refresh()
	_refresh_in_flight = false
	_refresh_completed.emit(result)
	return result


func _try_refresh() -> Dictionary:
	var cur: Dictionary = store.load()
	if cur.is_empty():
		return {"ok": false}
	lifecycle.raise_token_expired()
	var r: Dictionary = await api.request("POST", "/v1/identity/refresh",
			{"refreshToken": str(cur.get("refreshToken", ""))}, false)
	if r.get("ok", false):
		store.save(r["data"])
		return {"ok": true}
	var err: Dictionary = r.get("error", {})
	var wire := CourierApiError.wire(err)
	if wire == "AUTH_REFRESH_REUSED" or wire == "AUTH_TOKEN_REVOKED":
		# Security event: local sweep + lifecycle sign-out (re-login; contract auth.md "replay detection").
		store.clear()
		lifecycle.try_fire(CourierLifecycle.SIGNED_OUT_TRIGGER)
		return {"ok": false}
	# Any other refresh failure is propagated upward (the refresh error is passed through to the caller by ApiClient).
	return {"ok": false, "error": err}


## Logout: revoke the current session (best effort) + local sweep.
func logout() -> Dictionary:
	var r: Dictionary = await api.request("POST", "/v1/identity/logout", {}, true)
	clear()
	lifecycle.try_fire(CourierLifecycle.SIGNED_OUT_TRIGGER)
	return r


## Current session info.
func info() -> Dictionary:
	return await api.request("GET", "/v1/identity/session", {}, true)


## List of bound devices (F8).
func list_devices() -> Dictionary:
	return await api.request("GET", "/v1/identity/devices", {}, true)


## Unbind a device and revoke all of its sessions (F9; deviceId must be URL encoded).
func unbind_device(device_id: String) -> Dictionary:
	return await api.request("DELETE", "/v1/identity/devices/" + device_id.uri_encode(), {}, true)
