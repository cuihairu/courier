# L2 Core identity domain (contract auth.md F1-F4): register/login/guest are anonymous, bind needs Bearer.
# Every success response is a new session (bind excepted: it returns the account) -- whenever accessToken is present
# it is handed back through on_session (the client wires it to session.adopt). refresh/restore/logout belong
# to CourierSessionService. Lifecycle triggers are raised centrally by CourierClient.auth_flow (isomorphic to TS authFlow).

class_name CourierIdentityService

const PREFIX := "/v1/identity/"

var api: CourierApiClient
var on_session: Callable = Callable()


func _init(a: CourierApiClient, on_session_fn: Callable):
	api = a
	on_session = on_session_fn


func _send(method: String, action: String, body: Dictionary, with_auth: bool) -> Dictionary:
	var data: Dictionary = await api.request(method, PREFIX + action, body, with_auth)
	if data.get("ok", false) and data.get("data", {}).has("accessToken"):
		on_session.call(data["data"])
	return data


func register(email: String, password: String) -> Dictionary:
	return await _send("POST", "register", {"email": email, "password": password}, false)


func login(email: String, password: String) -> Dictionary:
	return await _send("POST", "login", {"email": email, "password": password}, false)


func guest(device_id: String, platform: String = "") -> Dictionary:
	var body := {"deviceId": device_id}
	if platform != "":
		body["platform"] = platform
	return await _send("POST", "guest", body, false)


func bind(email: String, password: String) -> Dictionary:
	return await _send("POST", "bind", {"email": email, "password": password}, true)


## Delete account (v1.1): acceptance immediately revokes all sessions. EMAIL goes through a grace period
## (data.status = PENDING_DELETE, with a one-time cancelToken); GUEST is deleted immediately (data.status = DELETED, with deletedAt);
## Login during the grace period is rejected (AUTH_ACCOUNT_PENDING_DELETE).
func delete_account() -> Dictionary:
	return await api.request("POST", PREFIX + "account/delete", null, true)


## Undo account deletion within the grace period (v1.1, anonymous): the cancelToken is one-time; already-revoked
## sessions are not restored, re-login is required; invalid/expired -> AUTH_DELETE_TOKEN_INVALID.
func cancel_delete(cancel_token: String) -> Dictionary:
	return await api.request("POST", PREFIX + "account/delete/cancel",
			{"cancelToken": cancel_token}, false)


## Exchange a third-party credential for a session (v1.1 oauth.md): on no match a type=OAUTH account is created,
## on a match the same account is logged into (a new session is issued each time). OAUTH_IDENTITY_INVALID ->
## steer the user to re-authorize, no automatic retry; OAUTH_PROVIDER_UNKNOWN -> that login method is unavailable (possibly unconfigured).
## An empty token_type is not sent (defaults to ID_TOKEN); the integrator integrates and obtains credentials itself.
func oauth_exchange(provider: String, token: String, token_type: String = "",
		device_id: String = "", platform: String = "") -> Dictionary:
	var body := {"provider": provider, "token": token}
	if token_type != "":
		body["tokenType"] = token_type
	if device_id != "":
		body["deviceId"] = device_id
	if platform != "":
		body["platform"] = platform
	return await _send("POST", "oauth/exchange", body, false)


## Bind a third-party identity to the current account (v1.1 oauth.md; Bearer): enables one-tap login next time.
## OAUTH_IDENTITY_TAKEN -> the identity is already bound to another account; steer the user to log in with that account.
func oauth_bind(provider: String, token: String) -> Dictionary:
	return await _send("POST", "oauth/bind", {"provider": provider, "token": token}, true)


## Unbind a given provider (v1.1 oauth.md; Bearer, idempotent; unbinding does not affect the account itself).
func oauth_unbind(provider: String) -> Dictionary:
	return await api.request("DELETE", PREFIX + "oauth/bindings/" + provider, null, true)


## List of identities bound to the current account (v1.1 oauth.md; Bearer; ascending by createdAt, subject is not returned).
func oauth_bindings() -> Dictionary:
	return await api.request("GET", PREFIX + "oauth/bindings", null, true)
