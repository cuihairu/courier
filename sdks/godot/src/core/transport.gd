# L2 Core transport abstraction (isomorphic to unity ITransport / ue Transport / cocos Transport):
# each platform implements it; the rest of the SDK holds zero platform references. send is a coroutine
# (async), callers use await. Returns a TransportResult Dictionary:
#   ok=true  -> { ok, status_code, headers, body }  header keys are always normalized to lowercase
#   ok=false -> { ok, message }                     network failure / timeout
# Network failures uniformly go through ok=false and are mapped by ApiClient to COMMON_UNAVAILABLE for retry.

class_name CourierTransport


func send(_request: Dictionary) -> Dictionary:
	push_error("CourierTransport.send 未实现(须继承并提供平台实现)")
	return {"ok": false, "message": "not implemented"}
