// M2 announcement domain client (contract announcement.md: player-side read-only projection).
// List/detail go through ApiClient (scope header, Bearer, envelope, retries all belong to L2).
import type { ApiClient } from "../core/apiClient.ts";
import type { Page } from "../contract/envelope.ts";
import type { AnnouncementDto, AnnouncementQuery } from "./serviceDto.ts";

const prefix = "/v1/announcements";

export class AnnouncementService {
  private readonly api: ApiClient;
  private readonly defaultLanguage: string;

  constructor(api: ApiClient, defaultLanguage?: string) {
    this.api = api;
    this.defaultLanguage = defaultLanguage ?? "";
  }

  /** Visible announcement list (paged; limit defaults to 20, max 100, cursor echoed back as nextCursor).
   *  query carries v1.1 targeting parameters: absent dimensions do not filter; a filtered-out detail → typed ANNOUNCEMENT_NOT_FOUND. */
  async listAsync(limit: number, cursor?: string,
    query?: AnnouncementQuery): Promise<Page<AnnouncementDto>> {
    let path = prefix + "?limit=" + limit;
    if (cursor) {
      path += "&cursor=" + encodeURIComponent(cursor);
    }
    if (query) {
      for (const key of ["platform", "appVersion", "region"] as const) {
        const value = query[key];
        if (value) {
          path += "&" + key + "=" + encodeURIComponent(value);
        }
      }
    }
    // F76 multilingual content: a configured locale automatically attaches language (list only); explicit query.language overrides,
    // absent config attaches nothing (same as v1 behavior). Inline language metadata does not participate in matching.
    const language = query?.language ?? this.defaultLanguage;
    if (language) {
      path += "&language=" + encodeURIComponent(language);
    }
    return await this.api.request<Page<AnnouncementDto>>("GET", path, undefined, true);
  }

  /** Announcement detail; not visible / nonexistent → typed ANNOUNCEMENT_NOT_FOUND (404, no retry). */
  async getAsync(announcementId: string): Promise<AnnouncementDto> {
    return await this.api.request<AnnouncementDto>("GET",
      prefix + "/" + encodeURIComponent(announcementId), undefined, true);
  }
}
