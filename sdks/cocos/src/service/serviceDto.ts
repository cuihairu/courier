// M2 service-domain DTOs (contracts announcement.md / support.md Frozen v1.1).
// Wire camelCase and field semantics align one-to-one with gateway responses; optional = field absent in the contract.
// Pagination reuses the contract envelope layer Page<T> (src/contract/envelope.ts).

/** Announcement (contract data model; severity is an uppercase enum string). */
export interface AnnouncementDto {
  readonly id: string;
  readonly title: string;
  readonly body: string;
  readonly severity: string;
  readonly startAt?: string; // absent = visible as soon as published (contract announcement.md)
  readonly endAt?: string;   // absent = never expires
  readonly publishedAt: string;
  readonly filters?: Readonly<Record<string, readonly string[]>>; // targeting filter (v1.1; absent = fully visible)
  readonly language?: string; // language declaration metadata (F76, RFC 5646; not used in matching, read-only echo)
  readonly groupKey?: string; // multilingual association key for the same content (F76; not interpreted by clients, only for dedup-style product logic)
}

/** List targeting parameters (v1.1): absent dimensions do not filter; values must exactly match the published filters dimension values. */
export interface AnnouncementQuery {
  readonly platform?: string;
  readonly appVersion?: string;
  readonly region?: string;
  readonly language?: string;
}

/** Support ticket (status OPEN/REPLIED/CLOSED). */
export interface TicketDto {
  readonly id: string;
  readonly title: string;
  readonly status: string;
  readonly category?: string;
  readonly createdAt: string;
  readonly updatedAt: string;
  readonly context?: Readonly<Record<string, string | number | boolean>>; // zero-interpretation pass-through by the server (v1.1)
}

/** Ticket message (senderType: PLAYER/AGENT/SYSTEM, createdAt ascending). */
export interface TicketMessageDto {
  readonly senderType: string;
  readonly body: string;
  readonly createdAt: string;
}

/** Ticket attachment (a detail attachments[] item per contract support.md v1.1; the server storage path is not returned). */
export interface TicketAttachmentDto {
  readonly id: string;
  readonly fileName: string;
  readonly contentType: string;
  readonly sizeBytes: number;
  readonly kind?: "IMAGE" | "LOG" | "OTHER";
  readonly createdAt: string;
  readonly downloadUrl?: string; // presigned, short-lived; storage returns 404 until the direct upload of the object completes
}

/** Ticket detail (ticket + messages + attachments, attachment createdAt ascending). */
export interface TicketDetailDto {
  readonly ticket: TicketDto;
  readonly messages: readonly TicketMessageDto[];
  readonly attachments?: readonly TicketAttachmentDto[]; // v1.1 additive extension
}

/** FAQ knowledge entry. */
export interface FaqDto {
  readonly id: string;
  readonly question: string;
  readonly answer: string;
  readonly keywords?: readonly string[];
}

/** Create-ticket request (POST /support/tickets; category defaults to OTHER). */
export interface CreateTicketRequest {
  readonly title: string;
  readonly body: string;
  readonly category?: string;
  readonly context?: Readonly<Record<string, string | number | boolean>>; // v1.1: keys 1-32 chars [a-zA-Z0-9_.], ≤10 keys, values ≤256 chars, ≤1KiB in total
}

/** Attachment direct-upload request (v1.1; fileName 1-255 chars, contentType must be in the allowlist,
 *  sizeBytes ≤ 10 MiB). */
export interface AttachmentUploadRequest {
  readonly fileName: string;
  readonly contentType: string;
  readonly sizeBytes: number;
  readonly kind?: "IMAGE" | "LOG" | "OTHER";
}

/** Attachment direct-upload response (v1.1): the client uploads straight to storage with uploadUrl, bypassing the gateway. */
export interface AttachmentUploadResult {
  readonly attachmentId: string;
  readonly uploadUrl: string;
  readonly method: string; // PUT
  readonly headers: Readonly<Record<string, string>>;
  readonly expiresAt: string;
}

/** Report request (F45): targetType PLAYER/MESSAGE/TICKET (open set), reason
 *  CHEATING/ABUSE/SPAM/INAPPROPRIATE/OTHER; detail ≤1000 chars. */
export interface ReportRequest {
  readonly targetType: string;
  readonly targetId: string;
  readonly reason: string;
  readonly detail?: string;
}

/** Appeal status (F45; decisions go through the admin surface, results are authoritative from a fetch). */
export interface AppealDto {
  readonly state: "PENDING" | "ACCEPTED" | "REJECTED";
  readonly submittedAt: string;
  readonly decidedAt?: string;
}

/** Penalty projection (F45): type is an open set, clients tolerate unknown values; reason is player-facing and carries no internal or agent information. */
export interface PenaltyDto {
  readonly id: string;
  readonly type: string;
  readonly reason: string;
  readonly state: string; // ACTIVE / EXPIRED / LIFTED
  readonly issuedAt: string;
  readonly expiresAt?: string;
  readonly appeal?: AppealDto;
}
