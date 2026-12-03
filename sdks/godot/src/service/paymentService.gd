# M5 payments client (contract payment.md Frozen v1.1). All four player-side endpoints are Bearer;
# POST /v1/payments/callback is the S2S channel callback (HMAC signature is the authentication) and is not wrapped by the client SDK.
# An order takes only sku_id (server-side pricing red line: the client neither ships nor computes amounts).
# v1.1 delivery awareness: the push is a hint (payment.paid/delivered payloads carry only orderId), polling is authoritative.

class_name CourierPaymentService

const PREFIX := "/v1/payments"

var api: CourierApiClient


func _init(a: CourierApiClient) -> void:
	api = a


## List of purchasable SKUs (price-table projection; amounts displayed as-is).
func get_skus() -> Dictionary:
	return await _send_or_disabled("GET", PREFIX + "/skus", null)


## Place an order: the server prices by sku_id -> CREATED + payToken (present in this response only).
func create_order(sku_id: String) -> Dictionary:
	return await _send_or_disabled("POST", PREFIX + "/orders", {"skuId": sku_id})


## My orders (reverse chronological by updatedAt; no payToken).
func list_orders() -> Dictionary:
	return await _send_or_disabled("GET", PREFIX + "/orders", null)


## Order detail (delivery awareness = polling status; not belonging to the current player -> 404, no existence leak).
func get_order(order_id: String) -> Dictionary:
	return await _send_or_disabled("GET", PREFIX + "/orders/" + order_id.uri_encode(), null)


# Degradation semantics: 501 capability off -> {ok:true, data:null} (hide the shop/top-up UI, no error path); other errors as usual.
func _send_or_disabled(method: String, path: String, body: Variant) -> Dictionary:
	var r: Dictionary = await api.request(method, path, body, true)
	if not bool(r.get("ok", false)) and CourierApiError.is_capability_disabled(r.get("error", {})):
		return {"ok": true, "data": null}
	return r
