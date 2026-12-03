# M4 assistant client (contract assistant.md Frozen v1). POST /v1/assistant/query (all Bearer).
# A miss is not an error: it returns a result object with matched=false, and the UI steers the user to transfer to a human;
# 501 capability not wired -> data:null (hide the assistant entry, the capability quietly does not exist); no local cache (ad-hoc queries).

class_name CourierAssistantService

const PREFIX := "/v1/assistant"

var api: CourierApiClient


func _init(a: CourierApiClient) -> void:
	api = a


## Ask a question (1-500 characters; empty / overlong = caller error, server 400).
## No match -> matched=false + suggestTransfer=true; the UI then calls into the Support domain to file a ticket and transfer.
## Argument / rate-limit / network errors still return {ok:false, error} for the caller to branch on.
func query(text: String) -> Dictionary:
	var r: Dictionary = await api.request("POST", PREFIX + "/query", {"text": text}, true)
	if not bool(r.get("ok", false)) and CourierApiError.is_capability_disabled(r.get("error", {})):
		return {"ok": true, "data": null}
	return r
