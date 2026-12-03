# F62 CDK-domain client (contract cdk.md Frozen v1). POST /v1/cdk/redeem, all Bearer.

class_name CourierCdkService

const PREFIX := "/v1/cdk"

var api: CourierApiClient


func _init(a: CourierApiClient) -> void:
	api = a


## Redeem one code (501 -> {ok:true, data:null}; unknown code -> CDK_NOT_FOUND; limit reached -> CDK_EXHAUSTED).
func redeem(code: String) -> Dictionary:
	var r: Dictionary = await api.request("POST", PREFIX + "/redeem", {"code": code}, true)
	if not bool(r.get("ok", false)) and CourierApiError.is_capability_disabled(r.get("error", {})):
		return {"ok": true, "data": null}
	return r
