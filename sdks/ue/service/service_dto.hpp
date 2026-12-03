// L2 Service service-domain DTOs (contracts announcement.md / support.md Frozen v1.1).
// wire camelCase and field semantics align one-to-one with gateway responses; optional = contract-defaulted field.
// Paging reuses the contract envelope layer Page<T> (../../contract/envelope.hpp).
#ifndef COURIER_SERVICE_SERVICE_DTO_HPP
#define COURIER_SERVICE_SERVICE_DTO_HPP

#include <map>
#include <optional>
#include <string>
#include <vector>

#include "../contract/envelope.hpp"
#include "../core/courier_error.hpp"
#include "../core/json.hpp"

namespace courier {

/// Service-layer outcome: data is valid when ok; otherwise error is valid (UE has no exception contract, errors return with the result).
template <typename T>
struct ServiceOutcome {
    bool ok = false;
    T data{};
    CourierApiError error;
};

/// Announcement (contract data model; severity is an upper-case enum string).
struct AnnouncementDto {
    std::string id;
    std::string title;
    std::string body;
    std::string severity;
    std::optional<std::string> startAt;  // absent = visible from publication
    std::optional<std::string> endAt;    // absent = never expires
    std::string publishedAt;
    std::optional<std::map<std::string, std::vector<std::string>>> filters;  // targeting filters (v1.1; absent = visible to all)
    std::optional<std::string> language;  // language declaration metadata (F76, RFC 5646; not used for matching, read-only echo)
    std::optional<std::string> groupKey;  // multi-language correlation key for the same content (F76; not interpreted by the client, for dedup-style logic only)
};

/// Targeted list parameters (v1.1): an absent dimension does not filter; values must exactly match the published filters dimension values.
struct AnnouncementQuery {
    std::optional<std::string> platform;
    std::optional<std::string> appVersion;
    std::optional<std::string> region;
    std::optional<std::string> language;
};

/// Ticket (status OPEN/REPLIED/CLOSED).
struct TicketDto {
    std::string id;
    std::string title;
    std::string status;
    std::optional<std::string> category;
    std::string createdAt;
    std::string updatedAt;
    std::optional<json::Value> context;  // passed through verbatim by the server (v1.1; raw object)
};

/// Ticket message (senderType: PLAYER/AGENT/SYSTEM, ascending createdAt).
struct TicketMessageDto {
    std::string senderType;
    std::string body;
    std::string createdAt;
};

/// Ticket attachment (v1.1; ascending createdAt; downloadUrl is a short-lived presigned URL, and storage returns 404 until the direct upload completes).
struct TicketAttachmentDto {
    std::string id;
    std::string fileName;
    std::string contentType;
    int64_t sizeBytes = 0;
    std::optional<std::string> kind;  // IMAGE/LOG/OTHER
    std::string createdAt;
    std::optional<std::string> downloadUrl;
};

/// Ticket detail (ticket + messages + attachments; attachments is an additive v1.1 extension).
struct TicketDetailDto {
    TicketDto ticket;
    std::vector<TicketMessageDto> messages;
    std::vector<TicketAttachmentDto> attachments;
};

/// FAQ knowledge entry.
struct FaqDto {
    std::string id;
    std::string question;
    std::string answer;
    std::optional<std::vector<std::string>> keywords;
};

/// Ticket creation request (POST /support/tickets; category defaults to OTHER). context is a v1.1 open-set map:
/// keys 1–32 chars of [a-zA-Z0-9_.], at most 10 keys, values string/number/boolean up to 256 chars, whole map up to 1KiB;
/// the server passes it through verbatim back into ticket.context.
struct CreateTicketRequest {
    std::string title;
    std::string body;
    std::optional<std::string> category;
    std::map<std::string, json::Value> context;
};

/// Attachment direct-upload request (POST /support/tickets/{id}/attachments; kind defaults to OTHER).
struct AttachmentUploadRequest {
    std::string fileName;
    std::string contentType;
    int64_t sizeBytes = 0;
    std::optional<std::string> kind;
};

/// Attachment direct-upload request response (v1.1): the client uploads straight to storage with uploadUrl (HTTP PUT), bypassing the gateway.
struct AttachmentUploadResult {
    std::string attachmentId;
    std::string uploadUrl;
    std::string method;  // PUT
    std::map<std::string, std::string> headers;
    std::string expiresAt;
};

/// Report request (F45): targetType PLAYER/MESSAGE/TICKET (open set), reason
/// CHEATING/ABUSE/SPAM/INAPPROPRIATE/OTHER; detail up to 1000 chars (absent = not sent).
struct ReportRequest {
    std::string targetType;
    std::string targetId;
    std::string reason;
    std::optional<std::string> detail;
};

/// Report acceptance response (F45): id only — report progress is not fed back to the reporter (anti-harassment design).
struct ReportResult {
    std::string id;
};

/// Appeal status (F45; adjudication happens on the admin side, the pull result is authoritative).
struct AppealDto {
    std::string state;  // PENDING / ACCEPTED / REJECTED
    std::string submittedAt;
    std::optional<std::string> decidedAt;
};

/// Penalty projection (F45): type is an open set and the client tolerates unknown values; reason is player-facing and contains no internal or agent information.
struct PenaltyDto {
    std::string id;
    std::string type;  // MUTE / SUSPENSION / LEADERBOARD_BAN… open set
    std::string reason;
    std::string state;  // ACTIVE / EXPIRED / LIFTED
    std::string issuedAt;
    std::optional<std::string> expiresAt;
    std::optional<AppealDto> appeal;
};

// ---- Decoding (wire JSON → DTO; safe on missing fields) ----

inline AnnouncementDto decode_announcement(const json::Value& v) {
    AnnouncementDto d;
    d.id = json::get_str(v, "id");
    d.title = json::get_str(v, "title");
    d.body = json::get_str(v, "body");
    d.severity = json::get_str(v, "severity");
    std::string s;
    if (json::get_opt_str(v, "startAt", s)) d.startAt = s;
    if (json::get_opt_str(v, "endAt", s)) d.endAt = s;
    d.publishedAt = json::get_str(v, "publishedAt");
    if (json::get_opt_str(v, "language", s)) d.language = s;   // F76 language declaration metadata
    if (json::get_opt_str(v, "groupKey", s)) d.groupKey = s;   // F76 multi-language correlation key
    if (const json::Value* f = v.find("filters"); f && f->is_object()) {
        std::map<std::string, std::vector<std::string>> m;
        for (const auto& [key, val] : f->members()) {
            if (!val.is_array()) {
                continue;
            }
            std::vector<std::string> dims;
            for (const json::Value& item : val.items()) {
                if (item.is_string()) {
                    dims.push_back(item.as_string());
                }
            }
            m.emplace(key, std::move(dims));
        }
        d.filters = std::move(m);
    }
    return d;
}

inline TicketDto decode_ticket(const json::Value& v) {
    TicketDto d;
    d.id = json::get_str(v, "id");
    d.title = json::get_str(v, "title");
    d.status = json::get_str(v, "status");
    std::string s;
    if (json::get_opt_str(v, "category", s)) d.category = s;
    d.createdAt = json::get_str(v, "createdAt");
    d.updatedAt = json::get_str(v, "updatedAt");
    if (const json::Value* c = v.find("context"); c && c->is_object()) {
        d.context = *c;  // pass-through verbatim (contract support.md v1.1)
    }
    return d;
}

inline TicketMessageDto decode_ticket_message(const json::Value& v) {
    TicketMessageDto d;
    d.senderType = json::get_str(v, "senderType");
    d.body = json::get_str(v, "body");
    d.createdAt = json::get_str(v, "createdAt");
    return d;
}

inline TicketAttachmentDto decode_ticket_attachment(const json::Value& v) {
    TicketAttachmentDto d;
    d.id = json::get_str(v, "id");
    d.fileName = json::get_str(v, "fileName");
    d.contentType = json::get_str(v, "contentType");
    if (const json::Value* s = v.find("sizeBytes"); s && s->is_number()) {
        d.sizeBytes = s->as_int();
    }
    std::string s;
    if (json::get_opt_str(v, "kind", s)) d.kind = s;
    d.createdAt = json::get_str(v, "createdAt");
    if (json::get_opt_str(v, "downloadUrl", s)) d.downloadUrl = s;
    return d;
}

inline TicketDetailDto decode_ticket_detail(const json::Value& v) {
    TicketDetailDto d;
    if (const json::Value* t = v.find("ticket"); t && t->is_object()) {
        d.ticket = decode_ticket(*t);
    }
    if (const json::Value* msgs = v.find("messages"); msgs && msgs->is_array()) {
        for (const json::Value& m : msgs->items()) {
            d.messages.push_back(decode_ticket_message(m));
        }
    }
    if (const json::Value* atts = v.find("attachments"); atts && atts->is_array()) {
        for (const json::Value& a : atts->items()) {
            d.attachments.push_back(decode_ticket_attachment(a));
        }
    }
    return d;
}

inline AttachmentUploadResult decode_attachment_upload(const json::Value& v) {
    AttachmentUploadResult d;
    d.attachmentId = json::get_str(v, "attachmentId");
    d.uploadUrl = json::get_str(v, "uploadUrl");
    d.method = json::get_str(v, "method");
    if (const json::Value* hs = v.find("headers"); hs && hs->is_object()) {
        for (const auto& [key, val] : hs->members()) {
            if (val.is_string()) {
                d.headers.emplace(key, val.as_string());
            }
        }
    }
    d.expiresAt = json::get_str(v, "expiresAt");
    return d;
}

inline FaqDto decode_faq(const json::Value& v) {
    FaqDto d;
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

inline AppealDto decode_appeal(const json::Value& v) {
    AppealDto d;
    d.state = json::get_str(v, "state");
    d.submittedAt = json::get_str(v, "submittedAt");
    std::string s;
    if (json::get_opt_str(v, "decidedAt", s)) d.decidedAt = s;
    return d;
}

inline PenaltyDto decode_penalty(const json::Value& v) {
    PenaltyDto d;
    d.id = json::get_str(v, "id");
    d.type = json::get_str(v, "type");
    d.reason = json::get_str(v, "reason");
    d.state = json::get_str(v, "state");
    d.issuedAt = json::get_str(v, "issuedAt");
    std::string s;
    if (json::get_opt_str(v, "expiresAt", s)) d.expiresAt = s;
    if (const json::Value* a = v.find("appeal"); a && a->is_object()) {
        d.appeal = decode_appeal(*a);
    }
    return d;
}

inline ReportResult decode_report_result(const json::Value& v) {
    ReportResult d;
    d.id = json::get_str(v, "id");
    return d;
}

/// Page decoding (items + nextCursor; decode is the per-item decoder).
template <typename T>
inline Page<T> decode_page(const json::Value& v, T (*decode)(const json::Value&)) {
    Page<T> page;
    if (const json::Value* items = v.find("items"); items && items->is_array()) {
        for (const json::Value& item : items->items()) {
            page.items.push_back(decode(item));
        }
    }
    json::get_opt_str(v, "nextCursor", page.nextCursor);
    return page;
}

// ---- Encoding (DTO → wire JSON; optional fields omitted when unset) ----

inline json::Value encode_create_ticket(const CreateTicketRequest& r) {
    json::Value v = json::Value::object();
    v.set("title", json::Value::str(r.title));
    v.set("body", json::Value::str(r.body));
    if (r.category.has_value()) {
        v.set("category", json::Value::str(*r.category));
    }
    if (!r.context.empty()) {
        json::Value ctx = json::Value::object();
        for (const auto& [key, val] : r.context) {
            ctx.set(key, val);
        }
        v.set("context", std::move(ctx));
    }
    return v;
}

inline json::Value encode_attachment_upload(const AttachmentUploadRequest& r) {
    json::Value v = json::Value::object();
    v.set("fileName", json::Value::str(r.fileName));
    v.set("contentType", json::Value::str(r.contentType));
    v.set("sizeBytes", json::Value::integer(r.sizeBytes));
    if (r.kind.has_value()) {
        v.set("kind", json::Value::str(*r.kind));
    }
    return v;
}

inline json::Value encode_report(const ReportRequest& r) {
    json::Value v = json::Value::object();
    v.set("targetType", json::Value::str(r.targetType));
    v.set("targetId", json::Value::str(r.targetId));
    v.set("reason", json::Value::str(r.reason));
    if (r.detail.has_value()) {
        v.set("detail", json::Value::str(*r.detail));
    }
    return v;
}

}  // namespace courier

#endif  // COURIER_SERVICE_SERVICE_DTO_HPP
