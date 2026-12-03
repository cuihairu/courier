# M2 back-end realname-domain client (contract realname.md Frozen v1; the consent group v1.1, F31).
# Red line in practice: name/ID number travel through submit exactly once -- the SDK does not cache, persist, or log them;
# the same red line applies to consent's birth date (it travels through declare_age once, the UI shows the year only);
# playtime-report and consent/s2s/* are S2S endpoints (F30/v1.1), not wrapped by the SDK -- the integrator's server calls them directly.

class_name CourierRealNameService

const PREFIX := "/v1/realname"

var api: CourierApiClient
var consent: Consent  # the nested RealName.Consent surface (contract v1.1 projection)


func _init(a: CourierApiClient) -> void:
	api = a
	consent = Consent.new(a)


## Submit verification (F27). REJECTED/PENDING_REVIEW are valid submission outcomes too, not exceptions.
## Capability off (501) -> data:null; the caller hides the realname UI, no error path.
func submit(player_name: String, id_number: String) -> Dictionary:
	return await _send_or_disabled("POST", PREFIX + "/verify",
			{"name": player_name, "idNumber": id_number})


## Status query (F27). Capability off -> data:null.
func status() -> Dictionary:
	return await _send_or_disabled("GET", PREFIX + "/status", null)


## Playable-hours query (F28). Capability off -> data:null (the integrator decides whether to restrict).
func curfew() -> Dictionary:
	return await _send_or_disabled("GET", PREFIX + "/curfew", null)


## Charge-limit check (F29): a pre-check before placing a payment order; capability off -> data:null (does not block payments, the integrator decides).
func charge_check(amount_cents: int) -> Dictionary:
	return await _send_or_disabled("POST", PREFIX + "/charge-check", {"amountCents": amount_cents})


# Realname-domain-specific degradation: 501 capability off is translated per contract into "not enabled" (data null), no exception path.
func _send_or_disabled(method: String, path: String, body: Variant) -> Dictionary:
	var r: Dictionary = await api.request(method, path, body, true)
	if not bool(r.get("ok", false)) and CourierApiError.is_capability_disabled(r.get("error", {})):
		return {"ok": true, "data": null}
	return r


# Age gate / parental consent nested surface (contract v1.1, F31; mounted at /v1/realname/consent/*, player Bearer).
# The verdict comes in the 200 payload: the consent state lands in data, the six states UNDECLARED/ADULT/PENDING_PARENT/GRANTED/
# DENIED/REVOKED are delivered by the server; the SDK infers nothing and adds zero new error codes.
# Red line: birthDate travels through declare_age exactly once -- the SDK does not cache, persist, or feed diagnostic collection,
# and the UI shows the year only; consent/s2s/* are S2S endpoints, not wrapped by the SDK.
# SSE push realname.consent.updated: the OnConsentChanged callback is a reserved stub only (event dispatch belongs to the integrator;
# the SDK does not subscribe built-in); the coordinated halt of diagnostics after REVOKED arrives is a diagnostics reservation slot (reserved in comments).
# Off by default: 501 COMMON_CAPABILITY_DISABLED -> data:null, the integrator hides the age-gate UI,
# no error path (same as the realname domain v1); other errors return typed as usual.
class Consent:
	const PATH := "/v1/realname/consent"

	var api: CourierApiClient


	func _init(a: CourierApiClient) -> void:
		api = a


	## Consent status query. declaredAt/grantedAt/revokedAt/requestExpiresAt are delivered only in their
	## corresponding state, absent = key missing. Capability off (501) -> data:null, the integrator hides the age-gate UI.
	func status() -> Dictionary:
		return await _send_or_disabled("GET", PATH + "/status", null)


	## Declare age (declaration is the verdict; response data = consent state; anti-rollback: a repeat declaration only tightens).
	## Red line: birthDate travels through this call exactly once -- the SDK does not cache, persist, or feed diagnostic collection.
	func declare_age(birth_date: String) -> Dictionary:
		return await _send_or_disabled("POST", PATH + "/declare-age",
				{"birthDate": birth_date})


	## Start a VPC parental-consent request (empty body; only issuable in the PENDING_PARENT state, idempotent within the request
	## window, an unexpired request returns the same requestId). Capability off (501) -> data:null.
	func request_parent_consent() -> Dictionary:
		return await _send_or_disabled("POST", PATH + "/parent-consent/request", {})


	# Consent-surface-specific degradation: 501 capability off is translated per contract into "not enabled" (data null), no exception path.
	func _send_or_disabled(method: String, path: String, body: Variant) -> Dictionary:
		var r: Dictionary = await api.request(method, path, body, true)
		if not bool(r.get("ok", false)) and CourierApiError.is_capability_disabled(r.get("error", {})):
			return {"ok": true, "data": null}
		return r
