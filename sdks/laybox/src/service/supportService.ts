// M2 support domain client (contract support.md: player-side tickets/messages/FAQ).
// Real-time awareness of agent replies goes through the messages channel (see SseParser); channel closed → fall back to fetching details.
import type { ApiClient } from "../core/apiClient.ts";
import type { Page } from "../contract/envelope.ts";
import type {
  AppealDto,
  AttachmentUploadRequest,
  AttachmentUploadResult,
  CreateTicketRequest,
  FaqDto,
  PenaltyDto,
  ReportRequest,
  TicketDetailDto,
  TicketDto,
  TicketMessageDto,
} from "./serviceDto.ts";

const prefix = "/v1/support/";

export class SupportService {
  private readonly api: ApiClient;

  constructor(api: ApiClient) {
    this.api = api;
  }

  /** File a ticket (category optional = OTHER); exceeding rate limits → typed RATE_LIMITED. */
  async createTicketAsync(request: CreateTicketRequest): Promise<TicketDto> {
    return await this.api.request<TicketDto>("POST", prefix + "tickets", request, true);
  }

  /** My ticket list (updatedAt descending). */
  async listTicketsAsync(limit: number, cursor?: string): Promise<Page<TicketDto>> {
    let path = prefix + "tickets?limit=" + limit;
    if (cursor) {
      path += "&cursor=" + encodeURIComponent(cursor);
    }
    return await this.api.request<Page<TicketDto>>("GET", path, undefined, true);
  }

  /** Ticket detail (ticket + messages ascending); not owned by this player → typed SUPPORT_TICKET_NOT_FOUND. */
  async getTicketAsync(ticketId: string): Promise<TicketDetailDto> {
    return await this.api.request<TicketDetailDto>("GET",
      prefix + "tickets/" + encodeURIComponent(ticketId), undefined, true);
  }

  /** Append a player message; ticket CLOSED → typed SUPPORT_TICKET_CLOSED (409, no retry). */
  async appendMessageAsync(ticketId: string, body: string): Promise<TicketMessageDto> {
    return await this.api.request<TicketMessageDto>("POST",
      prefix + "tickets/" + encodeURIComponent(ticketId) + "/messages", { body }, true);
  }

  /** Request an attachment direct upload (v1.1): returns a short-lived presigned URL and the client PUTs straight to storage;
   *  count limit exceeded 409 SUPPORT_ATTACHMENT_LIMIT, size limit exceeded 413 SUPPORT_ATTACHMENT_TOO_LARGE,
   *  storage not configured 501 COMMON_CAPABILITY_DISABLED. */
  async requestAttachmentUploadAsync(ticketId: string, request: AttachmentUploadRequest):
    Promise<AttachmentUploadResult> {
    return await this.api.request<AttachmentUploadResult>("POST",
      prefix + "tickets/" + encodeURIComponent(ticketId) + "/attachments", request, true);
  }

  /** Submit a report (F45): the id is returned on acceptance; no progress is reported back to the reporter (anti-harassment design), and there is no query endpoint. */
  async createReportAsync(request: ReportRequest): Promise<{ id: string }> {
    return await this.api.request<{ id: string }>("POST", prefix + "reports", request, true);
  }

  /** My penalty list (F45, issuedAt descending; penalty decisions and enforcement live entirely in the admin surface, this is a read-only projection). */
  async listPenaltiesAsync(limit: number, cursor?: string): Promise<Page<PenaltyDto>> {
    let path = prefix + "penalties?limit=" + limit;
    if (cursor) {
      path += "&cursor=" + encodeURIComponent(cursor);
    }
    return await this.api.request<Page<PenaltyDto>>("GET", path, undefined, true);
  }

  /** Penalty detail (F45, including appeal status); not owned by this player / nonexistent both yield typed
   *  SUPPORT_PENALTY_NOT_FOUND (404, without leaking existence). */
  async getPenaltyAsync(penaltyId: string): Promise<PenaltyDto> {
    return await this.api.request<PenaltyDto>("GET",
      prefix + "penalties/" + encodeURIComponent(penaltyId), undefined, true);
  }

  /** Submit an appeal (F45): at most one in-progress appeal per penalty; a duplicate → typed
   *  SUPPORT_APPEAL_EXISTS (409, no retry); the decision result is authoritative from fetching details. */
  async appealPenaltyAsync(penaltyId: string): Promise<PenaltyDto> {
    return await this.api.request<PenaltyDto>("POST",
      prefix + "penalties/" + encodeURIComponent(penaltyId) + "/appeal", undefined, true);
  }

  /** FAQ search (empty keyword hits are the norm, not an error). */
  async faqAsync(keyword: string | undefined, limit: number): Promise<Page<FaqDto>> {
    let path = prefix + "faq?limit=" + limit;
    if (keyword) {
      path += "&keyword=" + encodeURIComponent(keyword);
    }
    return await this.api.request<Page<FaqDto>>("GET", path, undefined, true);
  }
}
