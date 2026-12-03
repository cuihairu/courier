// L2 Service: redemption-code client (contract cdk.md Frozen v1). POST /v1/cdk/redeem, all Bearer.
#ifndef COURIER_SERVICE_CDK_SERVICE_HPP
#define COURIER_SERVICE_CDK_SERVICE_HPP

#include <optional>
#include <string>

#include "../core/api_client.hpp"
#include "../core/courier_error.hpp"
#include "../core/types.hpp"
#include "../contract/envelope.hpp"
#include "service_dto.hpp"

namespace courier {

/// Redemption result (the same account + code repeated → repeated=true, no second grant).
struct RedeemResultDto {
    std::string code;
    std::string grant;
    bool repeated = false;
};

inline RedeemResultDto decode_redeem_result(const json::Value& v) {
    RedeemResultDto d;
    d.code = json::get_str(v, "code");
    d.grant = json::get_str(v, "grant");
    d.repeated = json::get_bool(v, "repeated", false);
    return d;
}

class CdkService {
public:
    explicit CdkService(ApiClient* api) : api_(api) {}

    /// Redeem one code (501 → nullopt; unknown code → CDK_NOT_FOUND; usage limit reached → CDK_EXHAUSTED).
    ServiceOutcome<std::optional<RedeemResultDto>> redeem(const std::string& code) {
        json::Value body = json::Value::object();
        body.set("code", json::Value::str(code));
        RequestOutcome out = api_->request("POST", "/v1/cdk/redeem", &body, true);
        ServiceOutcome<std::optional<RedeemResultDto>> result;
        if (out.ok) {
            result.ok = true; result.data = decode_redeem_result(out.data);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true; result.data = std::nullopt;
        } else { result.error = out.error; }
        return result;
    }

private:
    ApiClient* api_;
};

}  // namespace courier

#endif  // COURIER_SERVICE_CDK_SERVICE_HPP
