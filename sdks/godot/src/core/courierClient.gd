# L2 Core facade (isomorphic to unity CourierClient): assembles the lifecycle state machine + ApiClient + identity/session.
# Dependency direction is service -> core; core holds zero platform references (platform differences are confined to Transport/TokenStore).
# GDScript has no exceptions: a failed config validation pushes an error and leaves valid=false; a failed
# auth_flow guard returns {ok:false, message:...} (TS throws; error objects follow the Dictionary idiom).

class_name CourierClient

var config: Dictionary
var lifecycle: CourierLifecycle
var api: CourierApiClient
var identity: CourierIdentityService
var session: CourierSessionService
var valid: bool = false


func _init(options: Dictionary):
	var cfg: Dictionary = options.get("config", {})
	if str(cfg.get("gameId", "")).strip_edges() == "" or str(cfg.get("env", "")).strip_edges() == "":
		push_error("courier: gameId/env 必填(scope 头,契约 scope.md)")
		return
	var t: Variant = options.get("transport", null)
	if t == null:
		push_error("courier: transport 必填(平台实现)")
		return
	valid = true
	config = cfg
	lifecycle = CourierLifecycle.new()
	var store: CourierTokenStore = options.get("tokenStore", CourierTokenStore.MemoryTokenStore.new())
	# Two-stage assembly: session is created first (api's token_provider/refresh_hook call back into it),
	# then api is back-filled once built -- a cycle can only be wired late.
	session = CourierSessionService.new(store, lifecycle)
	var retry: Dictionary = options.get("retry", {})
	api = CourierApiClient.new()
	api.endpoint = str(cfg.get("endpoint", ""))
	api.game_id = str(cfg.get("gameId", ""))
	api.env_str = str(cfg.get("env", ""))
	api.transport = t
	api.retry_max_attempts = int(retry.get("maxAttempts", CourierApiClient.DEFAULT_RETRY_MAX_ATTEMPTS))
	api.retry_base_delay_ms = int(retry.get("baseDelayMs", CourierApiClient.DEFAULT_RETRY_BASE_DELAY_MS))
	api.sleep_f = options.get("sleep", Callable())
	api.token_provider = Callable(session, "access_token")
	api.refresh_hook = Callable(self, "_refresh_for_replay")
	session.attach_api(api)
	identity = CourierIdentityService.new(api, Callable(session, "adopt"))


## Re-issue hook: delegates to session.refresh(); returns true on success (the new session persisted) so ApiClient replays.
func _refresh_for_replay() -> bool:
	var r: Dictionary = await session.refresh()
	return bool(r.get("ok", false))


## Initialization (Uninitialized -> Initializing -> Ready): advances the state machine after validating the config.
func init() -> void:
	if not valid:
		return
	lifecycle.fire(CourierLifecycle.INIT_STARTED)
	lifecycle.fire(CourierLifecycle.INIT_COMPLETED)


## Full guest login flow (Ready/SignedOut -> Authenticating -> PlayerReady).
func guest_login(device_id: String, platform: String = "") -> Dictionary:
	return await auth_flow(func(): return await identity.guest(device_id, platform))


## Full email + password login flow.
func login(email: String, password: String) -> Dictionary:
	return await auth_flow(func(): return await identity.login(email, password))


## Full email + password register-and-login flow.
func register(email: String, password: String) -> Dictionary:
	return await auth_flow(func(): return await identity.register(email, password))


## Authentication state flow (isomorphic to unity LoginAsync): the guard requires Ready/SignedOut to start;
## AuthFailed rolls back only while still in Authenticating (a failure after success cannot occur).
func auth_flow(send_fn: Callable) -> Dictionary:
	if not valid:
		return {"ok": false, "message": "courier: client 未通过配置校验"}
	if lifecycle.state != CourierLifecycle.READY and lifecycle.state != CourierLifecycle.SIGNED_OUT:
		return {"ok": false, "message": "courier: login requires state Ready/SignedOut, current: " + lifecycle.state}
	lifecycle.fire(CourierLifecycle.AUTH_STARTED)
	var r: Dictionary = await send_fn.call()
	if not r.get("ok", false) and lifecycle.state == CourierLifecycle.AUTHENTICATING:
		lifecycle.fire(CourierLifecycle.AUTH_FAILED)
		return r
	if r.get("ok", false):
		lifecycle.fire(CourierLifecycle.AUTH_SUCCEEDED)
		lifecycle.fire(CourierLifecycle.ENTER_PLAYER_READY)
	return r
