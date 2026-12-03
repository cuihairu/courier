# F62 mail-domain client (contract mail.md Frozen v1). All three player-side endpoints are Bearer;
# mail is just the attachment carrier; the mail.updated push is a hint, the list is authoritative.

class_name CourierMailService

const PREFIX := "/v1/mail"

var api: CourierApiClient


func _init(a: CourierApiClient) -> void:
	api = a


## My mail list (personal + all, newest first; 501 -> {ok:true, data:null}).
func list(limit: int = 20, cursor: String = "") -> Dictionary:
	var path := PREFIX + "?limit=" + str(limit)
	if cursor != "":
		path += "&cursor=" + cursor.uri_encode()
	return await _send_or_disabled("GET", path, null)


## Mail detail; nonexistent / not the owner -> typed MAIL_NOT_FOUND.
func get_mail(mail_id: String) -> Dictionary:
	return await _send_or_disabled("GET", PREFIX + "/" + mail_id.uri_encode(), null)


## Claim an attachment (idempotent: claiming repeatedly returns the same result, no second grant).
func claim(mail_id: String) -> Dictionary:
	return await _send_or_disabled("POST", PREFIX + "/" + mail_id.uri_encode() + "/claim", {})


func _send_or_disabled(method: String, path: String, body: Variant) -> Dictionary:
	var r: Dictionary = await api.request(method, path, body, true)
	if not bool(r.get("ok", false)) and CourierApiError.is_capability_disabled(r.get("error", {})):
		return {"ok": true, "data": null}
	return r
