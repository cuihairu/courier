// F62 mail domain client (contract mail.md Frozen v1). All three player-side endpoints are Bearer-authenticated;
// mail is only an attachment carrier (granting goes through integrator hooks); mail.updated pushes are hints, the list is authoritative.
import type { ApiClient } from "../core/apiClient.ts";
import type { Page } from "../contract/envelope.ts";
import { isCapabilityDisabled } from "../core/courierError.ts";

const prefix = "/v1/mail";

/** Attachment (opaque item description; no secondary value unit). */
export interface MailAttachmentDto {
  readonly id: string;
  readonly type: string;
  readonly amount: number;
  readonly currency?: string;
}

/** Mail message (list/detail; createdAt descending). */
export interface MailDto {
  readonly id: string;
  readonly title: string;
  readonly body: string;
  readonly attachments: readonly MailAttachmentDto[];
  readonly createdAt: string;
  readonly expiresAt?: string;
}

export class MailService {
  private readonly api: ApiClient;

  constructor(api: ApiClient) {
    this.api = api;
  }

  /** My mail list (personal + broadcast, newest first; 501 → null). */
  async listAsync(limit = 20, cursor?: string): Promise<Page<MailDto> | null> {
    let path = prefix + "?limit=" + limit;
    if (cursor) {
      path += "&cursor=" + encodeURIComponent(cursor);
    }
    return await this.sendOrDisabled<Page<MailDto>>("GET", path);
  }

  /** Mail detail; nonexistent / not owned by this player → typed MAIL_NOT_FOUND. */
  async getAsync(mailId: string): Promise<MailDto | null> {
    return await this.sendOrDisabled<MailDto>("GET",
      prefix + "/" + encodeURIComponent(mailId));
  }

  /** Claim attachments (idempotent: repeated claims yield the same result, no second grant). */
  async claimAsync(mailId: string): Promise<MailDto | null> {
    return await this.sendOrDisabled<MailDto>("POST",
      prefix + "/" + encodeURIComponent(mailId) + "/claim", {});
  }

  private async sendOrDisabled<T>(method: string, path: string, body?: unknown):
    Promise<T | null> {
    try {
      return await this.api.request<T>(method, path, body, true);
    } catch (e) {
      if (isCapabilityDisabled(e)) {
        return null;
      }
      throw e;
    }
  }
}
