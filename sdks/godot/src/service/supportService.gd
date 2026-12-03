# M2 support-domain client (contract support.md: player-side tickets/messages/FAQ).
# Real-time awareness of agent replies goes through the messages channel (see CourierSseParser); when the channel is closed -> fetch detail as fallback.

class_name CourierSupportService

const PREFIX := "/v1/support/"

var api: CourierApiClient


func _init(a: CourierApiClient) -> void:
	api = a


## File a ticket (category may be empty = OTHER); rate-limit exceeded -> typed RATE_LIMITED.
## request shape {title, body[, category][, context]}; an absent category key is not sent;
## context is the v1.1 open-set map (keys 1-32 chars of [a-zA-Z0-9_.], <=10 keys, values string/number/boolean
## of <=256 chars, <=1KiB overall), passed back into ticket.context with zero server-side interpretation.
func create_ticket(request: Dictionary) -> Dictionary:
	return await api.request("POST", PREFIX + "tickets", request, true)


## My ticket list (reverse chronological by updatedAt).
func list_tickets(limit: int, cursor: String = "") -> Dictionary:
	var path := PREFIX + "tickets?limit=" + str(limit)
	if cursor != "":
		path += "&cursor=" + cursor.uri_encode()
	return await api.request("GET", path, null, true)


## Ticket detail (ticket + messages ascending); not the owner -> typed SUPPORT_TICKET_NOT_FOUND.
func get_ticket(ticket_id: String) -> Dictionary:
	return await api.request("GET", PREFIX + "tickets/" + ticket_id.uri_encode(), null, true)


## Append a player message; ticket CLOSED -> typed SUPPORT_TICKET_CLOSED (409, not retried).
func append_message(ticket_id: String, body: String) -> Dictionary:
	return await api.request("POST",
			PREFIX + "tickets/" + ticket_id.uri_encode() + "/messages", {"body": body}, true)


## Request a direct attachment upload (v1.1): registered immediately, returns a short-lived pre-signed URL (PUT straight to storage, bypassing the gateway).
## request shape {fileName, contentType, sizeBytes[, kind]}; an absent kind key is not sent.
## Over the limits -> typed SUPPORT_ATTACHMENT_TOO_LARGE (413) / SUPPORT_ATTACHMENT_LIMIT (409);
## storage unconfigured -> typed COMMON_CAPABILITY_DISABLED (501).
## Response data shape {attachmentId, uploadUrl, method, headers, expiresAt}.
func request_attachment_upload(ticket_id: String, request: Dictionary) -> Dictionary:
	return await api.request("POST",
			PREFIX + "tickets/" + ticket_id.uri_encode() + "/attachments", request, true)


## Submit a report (F45): returns an id on acceptance; progress is never fed back to the reporter (anti-harassment design), no query endpoint.
## request shape {targetType, targetId, reason[, detail]}; an absent detail key is not sent.
func create_report(request: Dictionary) -> Dictionary:
	return await api.request("POST", PREFIX + "reports", request, true)


## My penalty list (F45, reverse chronological by issuedAt; penalty judgment and execution live in the admin plane, this is a read-only projection).
func list_penalties(limit: int, cursor: String = "") -> Dictionary:
	var path := PREFIX + "penalties?limit=" + str(limit)
	if cursor != "":
		path += "&cursor=" + cursor.uri_encode()
	return await api.request("GET", path, null, true)


## Penalty detail (F45, including appeal status); not the owner / nonexistent -> typed
## SUPPORT_PENALTY_NOT_FOUND (404, no existence leak).
func get_penalty(penalty_id: String) -> Dictionary:
	return await api.request("GET", PREFIX + "penalties/" + penalty_id.uri_encode(), null, true)


## Submit an appeal (F45): at most one in-flight appeal per penalty, a duplicate -> typed
## SUPPORT_APPEAL_EXISTS (409, not retried); the outcome is authoritative via the fetched detail.
func appeal_penalty(penalty_id: String) -> Dictionary:
	return await api.request("POST",
			PREFIX + "penalties/" + penalty_id.uri_encode() + "/appeal", null, true)


## FAQ search (an empty keyword hit is the norm, not an error); an empty keyword carries no parameter.
func faq(limit: int, keyword: String = "") -> Dictionary:
	var path := PREFIX + "faq?limit=" + str(limit)
	if keyword != "":
		path += "&keyword=" + keyword.uri_encode()
	return await api.request("GET", path, null, true)
