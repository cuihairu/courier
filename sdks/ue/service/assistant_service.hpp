// L2 Service: assistant client (contract assistant.md Frozen v1). POST /v1/assistant/query (all Bearer).
// No match is not an error: a result object with matched=false is returned, and the UI guides the user to a human agent accordingly;
// 501 capability not wired → null (hide the assistant entry, the capability quietly does not exist); no local cache (an on-the-spot query).
#ifndef COURIER_SERVICE_ASSISTANT_SERVICE_HPP
#define COURIER_SERVICE_ASSISTANT_SERVICE_HPP

#include <optional>
#include <string>
#include <vector>

#include "../core/api_client.hpp"
#include "../core/courier_error.hpp"
#include "service_dto.hpp"

namespace courier {

/// Knowledge entry snapshot (returned verbatim on a match; contract: no rewriting).
struct AssistantAnswerDto {
    std::string id;
    std::string question;
    std::string answer;
    std::optional<std::vector<std::string>> keywords;
};

/// Query result: when matched=false, answer is absent and suggestTransfer=true (a no-match is not an error).
struct AssistantQueryDto {
    bool matched = false;
    std::optional<AssistantAnswerDto> answer;
    bool suggestTransfer = false;
};

inline AssistantAnswerDto decode_assistant_answer(const json::Value& v) {
    AssistantAnswerDto d;
    d.id = json::get_str(v, "id");
    d.question = json::get_str(v, "question");
    d.answer = json::get_str(v, "answer");
    if (const json::Value* kws = v.find("keywords"); kws && kws->is_array()) {
        std::vector<std::string> k;
        for (const json::Value& kw : kws->items()) {
            if (kw.type() == json::Value::Type::kString) k.push_back(kw.as_string());
        }
        d.keywords = std::move(k);
    }
    return d;
}

inline AssistantQueryDto decode_assistant_query(const json::Value& v) {
    AssistantQueryDto d;
    d.matched = json::get_bool(v, "matched", false);
    if (const json::Value* a = v.find("answer"); a && a->is_object()) {
        d.answer = decode_assistant_answer(*a);
    }
    d.suggestTransfer = json::get_bool(v, "suggestTransfer", false);
    return d;
}

class AssistantService {
public:
    explicit AssistantService(ApiClient* api) : api_(api) {}

    /// Ask a question (1-500 chars; empty/too long = consumer error, server returns 400).
    /// No match → matched=false + suggestTransfer=true; the UI calls the Support domain to file a ticket and transfer to a human accordingly.
    ServiceOutcome<std::optional<AssistantQueryDto>> query(const std::string& text) {
        json::Value body = json::Value::object();
        body.set("text", json::Value::str(text));
        RequestOutcome out = api_->request("POST", "/v1/assistant/query", &body, true);
        ServiceOutcome<std::optional<AssistantQueryDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_assistant_query(out.data);
        } else if (is_capability_disabled(out.error)) {
            result.ok = true;
            result.data = std::nullopt;  // contract: capability not wired → hide the assistant entry
        } else {
            result.error = out.error;  // argument/rate-limit/network errors return to the caller as usual
        }
        return result;
    }

private:
    ApiClient* api_;
};

}  // namespace courier

#endif  // COURIER_SERVICE_ASSISTANT_SERVICE_HPP
