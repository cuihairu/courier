// UI package assistant panel (M4, assistant.md contract "client requirements"; isomorphic with the unity AssistantPanel).
// Q&A flow: ask -> on hit, render the answer verbatim as a snapshot; on miss (not an error) -> guide to human transfer:
// one click files a ticket via the support domain (title prefixed with the assistant tag, truncated to 120); subsequent agent replies go through the customer-service-panel path.
// Capability not wired (501 -> null) -> onError outlet, UI hides the entry.
import type { AssistantQueryDto } from "../service/assistantService.ts";
import type { CourierServices } from "../service/courierServices.ts";
import { tryGetString } from "./brandingCatalog.ts";
import { wireOf } from "./announcementPanel.ts";

export const AssistantPanelDefaultTitle = "助手";

export class AssistantPanel {
  /** Render outlet: the answer entry on a hit; suggestTransfer=true on a miss. */
  onAnswerRendered: ((result: AssistantQueryDto) => void) | null = null;
  /** Human transfer completed: the new ticket ID (the game side may jump to the customer service panel). */
  onTicketCreated: ((ticketId: string) => void) | null = null;
  /** Error outlet: typed wire code + capability not wired (COMMON_CAPABILITY_DISABLED). */
  onError: ((wireCode: string) => void) | null = null;

  brandTitle = AssistantPanelDefaultTitle;

  private readonly services?: CourierServices;

  constructor(services?: CourierServices) {
    this.services = services;
  }

  /** Brand fallback-chain title: remote productName -> host brandTitle -> built-in default. */
  resolveTitle(): string {
    const remote = tryGetString("productName");
    return remote != null && remote !== "" ? remote : this.brandTitle;
  }

  /** Ask a question. A miss does not enter the error path: render the result with suggestTransfer=true (contract: "a miss is not an error"). */
  async askAsync(text: string): Promise<void> {
    if (this.services == null) {
      return;
    }
    try {
      const result = await this.services.assistant.queryAsync(text);
      if (result == null) {
        this.onError?.("COMMON_CAPABILITY_DISABLED"); // contract: hide the entry
        return;
      }
      this.onAnswerRendered?.(result);
    } catch (e) {
      this.onError?.(wireOf(e));
    }
  }

  /** One-click transfer to a human (call after a miss): files a ticket via the support domain, carrying the player question into it.
   *  Once the ticket is filed, agents reply as usual; real-time notification reuses the customer-service-panel path. */
  async transferToHumanAsync(question: string): Promise<void> {
    if (this.services == null) {
      return;
    }
    try {
      const ticket = await this.services.support.createTicketAsync({
        title: truncate("[助手] " + question, 120),
        body: question,
      });
      this.onTicketCreated?.(ticket.id);
    } catch (e) {
      this.onError?.(wireOf(e));
    }
  }
}

/// Ticket title is capped at 120 characters (support.md contract title length).
function truncate(s: string, max: number): string {
  return s.length <= max ? s : s.slice(0, max);
}
