// L2 Service: payment client (contract payment.md Frozen v1.1). All four player-side endpoints are Bearer;
// POST /v1/payments/callback is the S2S channel callback (the HMAC signature is the authentication) and is not wrapped by the client SDK.
// Order creation takes only a skuId (server-side pricing red line: amounts are neither delivered to nor computed by the client).
// v1.1 delivery awareness: the push is a hint (payment.paid/delivered payloads carry only orderId) and polling is authoritative.
#ifndef COURIER_SERVICE_PAYMENT_SERVICE_HPP
#define COURIER_SERVICE_PAYMENT_SERVICE_HPP

#include <cstdint>
#include <optional>
#include <string>
#include <vector>

#include "../core/api_client.hpp"
#include "../core/courier_error.hpp"
#include "../core/types.hpp"
#include "../contract/envelope.hpp"
#include "service_dto.hpp"

namespace courier {

/// Purchasable SKU (a projection of the server price table; amounts are displayed as-is, the client does no amount math).
struct PaymentSkuDto {
    std::string id;
    std::string productId;
    std::string form;
    std::int64_t amountCents = 0;
    std::string currency;
};

/// Order snapshot. payToken appears exactly once, in the order-creation response (consuming it belongs to the channel SDK; this SDK does not interpret it);
/// detail/list do not deliver it. Delivery awareness = poll status until DELIVERED.
struct PaymentOrderDto {
    std::string id;
    std::string status;  // CREATED / PAID / DELIVERED / CLOSED
    std::string skuId;
    std::string productId;
    std::string form;
    std::int64_t amountCents = 0;
    std::string currency;
    std::optional<std::string> payToken;
    std::string createdAt;
    std::string updatedAt;
    std::optional<std::string> paidAt;
    std::optional<std::string> deliveredAt;
};

inline PaymentSkuDto decode_payment_sku(const json::Value& v) {
    PaymentSkuDto d;
    d.id = json::get_str(v, "id");
    d.productId = json::get_str(v, "productId");
    d.form = json::get_str(v, "form");
    d.amountCents = json::get_i64(v, "amountCents", 0);
    d.currency = json::get_str(v, "currency");
    return d;
}

inline PaymentOrderDto decode_payment_order(const json::Value& v) {
    PaymentOrderDto d;
    d.id = json::get_str(v, "id");
    d.status = json::get_str(v, "status");
    d.skuId = json::get_str(v, "skuId");
    d.productId = json::get_str(v, "productId");
    d.form = json::get_str(v, "form");
    d.amountCents = json::get_i64(v, "amountCents", 0);
    d.currency = json::get_str(v, "currency");
    std::string s;
    if (json::get_opt_str(v, "payToken", s)) d.payToken = s;
    d.createdAt = json::get_str(v, "createdAt");
    d.updatedAt = json::get_str(v, "updatedAt");
    if (json::get_opt_str(v, "paidAt", s)) d.paidAt = s;
    if (json::get_opt_str(v, "deliveredAt", s)) d.deliveredAt = s;
    return d;
}

class PaymentService {
public:
    explicit PaymentService(ApiClient* api) : api_(api) {}

    /// Purchasable SKU list (a projection of the price table; amounts are displayed as-is).
    ServiceOutcome<std::optional<Page<PaymentSkuDto>>> get_skus() {
        RequestOutcome out = api_->request("GET", "/v1/payments/skus", nullptr, true);
        ServiceOutcome<std::optional<Page<PaymentSkuDto>>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_page(out.data, decode_payment_sku);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Create an order: the server prices by skuId → CREATED + payToken (appears in this response only).
    ServiceOutcome<std::optional<PaymentOrderDto>> create_order(const std::string& sku_id) {
        json::Value body = json::Value::object();
        body.set("skuId", json::Value::str(sku_id));
        RequestOutcome out = api_->request("POST", "/v1/payments/orders", &body, true);
        ServiceOutcome<std::optional<PaymentOrderDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_payment_order(out.data);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// My orders (updatedAt descending; no payToken).
    ServiceOutcome<std::optional<Page<PaymentOrderDto>>> list_orders() {
        RequestOutcome out = api_->request("GET", "/v1/payments/orders", nullptr, true);
        ServiceOutcome<std::optional<Page<PaymentOrderDto>>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_page(out.data, decode_payment_order);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Order detail (delivery awareness = poll status; not owned by the current player → 404, no existence leak).
    ServiceOutcome<std::optional<PaymentOrderDto>> get_order(const std::string& order_id) {
        RequestOutcome out =
            api_->request("GET", "/v1/payments/orders/" + url_encode(order_id), nullptr, true);
        ServiceOutcome<std::optional<PaymentOrderDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_payment_order(out.data);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;
        } else {
            result.error = out.error;
        }
        return result;
    }

private:
    ApiClient* api_;
};

}  // namespace courier

#endif  // COURIER_SERVICE_PAYMENT_SERVICE_HPP
