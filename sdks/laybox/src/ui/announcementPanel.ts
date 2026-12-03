// UI package announcement-panel skeleton (isomorphic with the unity AnnouncementPanel; todo "announcements panel").
// Boundary: the package only orchestrates and produces plain text; rendering goes out via the onListRendered
// callback to the game side, not tied to any specific UI framework (Cocos Creator UIRichText/Label/custom drawing can all attach).
// Branding customization: the title follows the fallback chain remote productName -> host brandTitle -> built-in default.
import type { AnnouncementDto } from "../service/serviceDto.ts";
import type { CourierServices } from "../service/courierServices.ts";
import { getProductTitle, tryGetString } from "./brandingCatalog.ts";

/** Panel default label (overridable by the remote productName). */
export const AnnouncementPanelDefaultTitle = "公告";

/** Marquee text (F36, zero new contracts): for each severity=CRITICAL announcement, `title: body`,
 *  joined with "  |  " into a single scrolling line; returns null when there are none (callers do not flash an empty marquee). */
export function formatMarquee(items: readonly AnnouncementDto[]): string | null {
  const rows: string[] = [];
  for (const item of items) {
    if (item.severity === "CRITICAL") {
      rows.push(item.title + ": " + item.body);
    }
  }
  return rows.length > 0 ? rows.join("  |  ") : null;
}

export class AnnouncementPanel {
  /** Render outlet: the game side sets this, then the text is pushed onto the target control. */
  onListRendered: ((text: string) => void) | null = null;
  /** Marquee outlet (F36): invoked with the scrolling text when refresh hits a CRITICAL announcement. */
  onMarqueeRendered: ((text: string) => void) | null = null;
  /** Analytics outlet: invokes the announcement id when the detail is opened (telemetry belongs to the game). */
  onAnnouncementOpened: ((id: string) => void) | null = null;
  /** Error outlet: a typed wire code is handed to the game side for messaging. */
  onError: ((wireCode: string) => void) | null = null;

  /** Homepage fetch size (contract default 20, max 100). */
  pageSize = 20;

  brandTitle: string = AnnouncementPanelDefaultTitle;

  private readonly services?: CourierServices;

  constructor(services?: CourierServices, brandTitle?: string) {
    this.services = services;
    if (brandTitle !== undefined) {
      this.brandTitle = brandTitle;
    }
  }

  /** Fetch visible announcements and render (pull-to-refresh also comes through here); not wired up: the panel stays silent and does not throw. */
  async refreshAsync(): Promise<void> {
    if (this.services == null) {
      return; // the UI skeleton allows mounting the scene before wiring services
    }
    try {
      const page = await this.services.announcements.listAsync(this.pageSize);
      this.onListRendered?.(this.format(page.items));
      const marquee = formatMarquee(page.items);
      if (marquee != null) {
        this.onMarqueeRendered?.(marquee);
      }
    } catch (e) {
      this.onError?.(wireOf(e));
    }
  }

  /** View detail: render the full text of a single item and invoke the id. */
  async openAsync(announcementId: string): Promise<void> {
    if (this.services == null) {
      return;
    }
    try {
      const dto = await this.services.announcements.getAsync(announcementId);
      this.onAnnouncementOpened?.(dto.id);
      this.onListRendered?.(this.format([dto], false));
    } catch (e) {
      this.onError?.(wireOf(e));
    }
  }

  /** Brand fallback chain: remote productName -> host brandTitle -> built-in default. */
  resolveTitle(): string {
    const remote = tryGetString("productName");
    return remote != null && remote !== "" ? remote : this.brandTitle;
  }

  /** List rendering carries a title header; detail rendering (detail = full-text view) does not, to avoid duplicating the title. */
  private format(items: readonly AnnouncementDto[], withTitle = true): string {
    if (items.length === 0) {
      return withTitle ? this.resolveTitle() + "\n(暂无公告)" : "(暂无公告)";
    }
    let text = withTitle ? this.resolveTitle() + "\n" : "";
    for (const item of items) {
      text += "[" + item.severity + "] " + item.title + "\n" + item.body;
    }
    return text;
  }
}

/** Wire code for a typed error (non-Courier errors fall back to UNKNOWN). */
export function wireOf(e: unknown): string {
  return e instanceof Error && "wire" in e ? String((e as { wire: unknown }).wire) : "UNKNOWN";
}
