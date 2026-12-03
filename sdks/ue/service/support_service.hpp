// L2 Service: support domain client (contract support.md: player-side tickets/messages/FAQ).
// Real-time awareness of agent replies goes through the messages channel (see SseParser); when the channel closes → fall back to pulling the detail.
#ifndef COURIER_SERVICE_SUPPORT_SERVICE_HPP
#define COURIER_SERVICE_SUPPORT_SERVICE_HPP

#include "../core/api_client.hpp"
#include "../core/types.hpp"
#include "service_dto.hpp"

namespace courier {

class SupportService {
public:
    explicit SupportService(ApiClient* api) : api_(api) {}

    /// Create a ticket (category may be empty = OTHER); exceeding the rate limit is a typed RATE_LIMITED.
    ServiceOutcome<TicketDto> create_ticket(const CreateTicketRequest& request) {
        const json::Value body = encode_create_ticket(request);
        RequestOutcome out = api_->request("POST", "/v1/support/tickets", &body, true);
        ServiceOutcome<TicketDto> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_ticket(out.data);
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// My ticket list (updatedAt descending).
    ServiceOutcome<Page<TicketDto>> list_tickets(int limit, const std::string& cursor = "") {
        std::string path = "/v1/support/tickets?limit=" + std::to_string(limit);
        if (!cursor.empty()) {
            path += "&cursor=" + url_encode(cursor);
        }
        RequestOutcome out = api_->request("GET", path, nullptr, true);
        ServiceOutcome<Page<TicketDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_page(out.data, decode_ticket);
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Ticket detail (ticket + messages ascending); not owned by this player → typed SUPPORT_TICKET_NOT_FOUND.
    ServiceOutcome<TicketDetailDto> get_ticket(const std::string& ticket_id) {
        RequestOutcome out =
            api_->request("GET", "/v1/support/tickets/" + url_encode(ticket_id), nullptr, true);
        ServiceOutcome<TicketDetailDto> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_ticket_detail(out.data);
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Request an attachment direct upload (v1.1): registered immediately, returns a short-lived presigned URL (PUT straight to storage, bypassing the gateway).
    /// Over limit: typed SUPPORT_ATTACHMENT_TOO_LARGE (413) / SUPPORT_ATTACHMENT_LIMIT (409);
    /// storage not configured → typed COMMON_CAPABILITY_DISABLED (501).
    ServiceOutcome<AttachmentUploadResult> request_attachment_upload(
        const std::string& ticket_id, const AttachmentUploadRequest& request) {
        const json::Value body = encode_attachment_upload(request);
        RequestOutcome out = api_->request(
            "POST", "/v1/support/tickets/" + url_encode(ticket_id) + "/attachments", &body, true);
        ServiceOutcome<AttachmentUploadResult> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_attachment_upload(out.data);
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Submit a report (F45): the id is returned on acceptance; progress is not fed back to the reporter (anti-harassment design), there is no query endpoint.
    ServiceOutcome<ReportResult> create_report(const ReportRequest& request) {
        const json::Value body = encode_report(request);
        RequestOutcome out = api_->request("POST", "/v1/support/reports", &body, true);
        ServiceOutcome<ReportResult> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_report_result(out.data);
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// My penalty list (F45, issuedAt descending; penalty adjudication and enforcement live entirely on the admin side, this is a read-only projection).
    ServiceOutcome<Page<PenaltyDto>> list_penalties(int limit, const std::string& cursor = "") {
        std::string path = "/v1/support/penalties?limit=" + std::to_string(limit);
        if (!cursor.empty()) {
            path += "&cursor=" + url_encode(cursor);
        }
        RequestOutcome out = api_->request("GET", path, nullptr, true);
        ServiceOutcome<Page<PenaltyDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_page(out.data, decode_penalty);
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Penalty detail (F45, includes the appeal status); not owned by this player / absent are both typed
    /// SUPPORT_PENALTY_NOT_FOUND (404, no existence leak).
    ServiceOutcome<PenaltyDto> get_penalty(const std::string& penalty_id) {
        RequestOutcome out =
            api_->request("GET", "/v1/support/penalties/" + url_encode(penalty_id), nullptr, true);
        ServiceOutcome<PenaltyDto> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_penalty(out.data);
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Submit an appeal (F45): at most one in-flight appeal per penalty, a repeat → typed
    /// SUPPORT_APPEAL_EXISTS (409, not retried); the verdict is authoritative from pulling the detail.
    ServiceOutcome<PenaltyDto> appeal_penalty(const std::string& penalty_id) {
        RequestOutcome out = api_->request(
            "POST", "/v1/support/penalties/" + url_encode(penalty_id) + "/appeal", nullptr, true);
        ServiceOutcome<PenaltyDto> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_penalty(out.data);
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// Append a player message; a CLOSED ticket → typed SUPPORT_TICKET_CLOSED (409, not retried).
    ServiceOutcome<TicketMessageDto> append_message(const std::string& ticket_id,
                                                    const std::string& body) {
        json::Value payload = json::Value::object();
        payload.set("body", json::Value::str(body));
        RequestOutcome out = api_->request(
            "POST", "/v1/support/tickets/" + url_encode(ticket_id) + "/messages", &payload, true);
        ServiceOutcome<TicketMessageDto> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_ticket_message(out.data);
        } else {
            result.error = out.error;
        }
        return result;
    }

    /// FAQ search (an empty keyword match is normal, not an error).
    ServiceOutcome<Page<FaqDto>> faq(const std::string& keyword, int limit) {
        std::string path = "/v1/support/faq?limit=" + std::to_string(limit);
        if (!keyword.empty()) {
            path += "&keyword=" + url_encode(keyword);
        }
        RequestOutcome out = api_->request("GET", path, nullptr, true);
        ServiceOutcome<Page<FaqDto>> result;
        if (out.ok) {
            result.ok = true;
            result.data = decode_page(out.data, decode_faq);
        } else {
            result.error = out.error;
        }
        return result;
    }

private:
    ApiClient* api_;
};

}  // namespace courier

#endif  // COURIER_SERVICE_SUPPORT_SERVICE_HPP
