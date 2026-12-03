// UI package customer-service-panel skeleton (isomorphic with the unity CustomerServicePanel).
// Conversation flow: file a ticket -> append messages -> become aware of agent replies.
// Real-time awareness: the game side feeds the messages channel (SseParser decoding support.ticket_replied)
// into notifyTicketReplied -> the panel re-fetches the detail; the host may skip wiring it when the channel is unavailable,
// and the panel still has polling/manual refresh as fallback (contract pull-fallback semantics).
import type { TicketDetailDto } from "../service/serviceDto.ts";
import type { CourierServices } from "../service/courierServices.ts";
import { getSupportLabel, tryGetString } from "./brandingCatalog.ts";
import { wireOf } from "./announcementPanel.ts";

export const CustomerServicePanelDefaultTitle = "客服";

export class CustomerServicePanel {
  /** Render outlet: the detail (ticket + messages in ascending order) handed to the game side's control. */
  onDetailRendered: ((detail: TicketDetailDto) => void) | null = null;
  /** Error outlet: a typed wire code handed to the game side for messaging (RATE_LIMITED/CLOSED and other branches). */
  onError: ((wireCode: string) => void) | null = null;

  brandTitle = CustomerServicePanelDefaultTitle;

  private currentTicketId: string | null = null;

  private readonly services?: CourierServices;

  constructor(services?: CourierServices) {
    this.services = services;
  }

  /** The ticket the panel currently follows (used to decide real-time re-fetches). */
  getCurrentTicketId(): string | null {
    return this.currentTicketId;
  }

  /** Brand fallback-chain title: remote productName -> host brandTitle -> built-in default. */
  resolveTitle(): string {
    const remote = tryGetString("productName");
    return remote != null && remote !== "" ? remote : this.brandTitle;
  }

  /** Customer-service entry label: branding -> Courier default label. */
  get supportEntryLabel(): string {
    return getSupportLabel();
  }

  /** File a ticket and open it. category is optional (server defaults to OTHER); rate limiting -> RATE_LIMITED out the error outlet. */
  async openTicketAsync(title: string, body: string, category?: string): Promise<void> {
    if (this.services == null) {
      return;
    }
    try {
      const ticket = await this.services.support.createTicketAsync({
        title, body, category,
      });
      await this.loadTicketAsync(ticket.id);
    } catch (e) {
      this.onError?.(wireOf(e));
    }
  }

  /** Fetch the ticket detail and render it (manual refresh/polling fallback also comes through here); not the owner -> 404 out the error outlet. */
  async loadTicketAsync(ticketId: string): Promise<void> {
    if (this.services == null) {
      return;
    }
    this.currentTicketId = ticketId;
    try {
      const detail = await this.services.support.getTicketAsync(ticketId);
      this.onDetailRendered?.(detail);
    } catch (e) {
      this.onError?.(wireOf(e));
    }
  }

  /** Player appends a message; on success the detail is re-fetched. A CLOSED ticket -> SUPPORT_TICKET_CLOSED out the error outlet. */
  async sendMessageAsync(body: string): Promise<void> {
    if (this.services == null || this.currentTicketId == null) {
      return;
    }
    try {
      await this.services.support.appendMessageAsync(this.currentTicketId, body);
      await this.loadTicketAsync(this.currentTicketId);
    } catch (e) {
      this.onError?.(wireOf(e));
    }
  }

  /** FAQ search (empty keyword = popular questions); an empty result is the norm, return the "no match" text. */
  async searchFaqAsync(keyword?: string): Promise<string> {
    if (this.services == null) {
      return "";
    }
    try {
      const page = await this.services.support.faqAsync(keyword, 10);
      if (page.items.length === 0) {
        return "(无匹配问题)";
      }
      let text = "";
      for (const faq of page.items) {
        text += "Q: " + faq.question + "\nA: " + faq.answer + "\n";
      }
      return text;
    } catch (e) {
      this.onError?.(wireOf(e));
      return "";
    }
  }

  /** messages-channel callback entry: invoked when the game side decodes support.ticket_replied;
   *  the panel automatically re-fetches the current ticket (the real-time face of the pull-fallback semantics). */
  async notifyTicketReplied(ticketId: string): Promise<void> {
    if (ticketId !== this.currentTicketId || this.services == null) {
      return;
    }
    await this.loadTicketAsync(ticketId);
  }
}
