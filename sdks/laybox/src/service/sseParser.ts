// M2 push channel frame parsing (contract messages.md: SSE text/event-stream).
// Pure logic, platform-agnostic: streamed-in lines are fed in, and complete frames are resolved into events.
// Heartbeat comments (: ping) are ignored; unknown event types are emitted as-is — callers tolerate unknowns per contract.

/** A single SSE event (type in two lowercase segments, data as single-line JSON, plus an id). */
export interface SseEvent {
  type: string;
  data: string;
  id?: string;
}

/** SSE frame parser (incremental): lines are fed in; an empty line settles a frame.
 *  Multi-line data is joined with \n per the SSE spec (contract data is single-line JSON; this is robustness only). */
export class SseParser {
  private data: string[] = [];
  private type: string | null = null;
  private id: string | null = null;
  private inFrame = false;

  /** Feed one line (without the newline). Returns the settled event; otherwise null. */
  feedLine(line: string | null | undefined): SseEvent | null {
    const l = line ?? "";
    if (l.length === 0) {
      // Empty line = end of frame.
      if (!this.inFrame) {
        return null; // an empty line with no content after heartbeat / connection init (: connected)
      }
      const evt: SseEvent = {
        type: this.type ?? "",
        data: this.data.join("\n"),
      };
      if (this.id !== null) {
        evt.id = this.id;
      }
      this.type = null;
      this.id = null;
      this.data = [];
      this.inFrame = false;
      // Comment-only frames (heartbeats) emit no event: comment lines do not set inFrame.
      return evt.data.length === 0 && evt.type.length === 0 ? null : evt;
    }
    if (l.startsWith(":")) {
      return null; // comment frame (: ping / : connected) — keepalive semantics, no business payload
    }
    this.inFrame = true;
    const colon = l.indexOf(":");
    const field = colon < 0 ? l : l.slice(0, colon);
    let value = colon < 0 ? "" : l.slice(colon + 1);
    if (value.startsWith(" ")) {
      value = value.slice(1); // SSE spec: strip a single leading space after the colon
    }
    switch (field) {
      case "event":
        this.type = value;
        break;
      case "data":
        this.data.push(value);
        break;
      case "id":
        this.id = value;
        break;
      default:
        break; // unknown fields tolerated (contract versioning.md)
    }
    return null;
  }

  /** Reset (reused after a disconnect-reconnect). */
  reset(): void {
    this.type = null;
    this.id = null;
    this.data = [];
    this.inFrame = false;
  }
}
