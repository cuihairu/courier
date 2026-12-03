// M4 assistant client (contract assistant.md Frozen v1). POST /v1/assistant/query (all Bearer).
// A miss is not an error: it returns a result object with matched=false, and the UI guides the user to human transfer accordingly;
// 501 capability not wired → null (hide the assistant entry point; the capability quietly does not exist). No local cache (ad-hoc queries).
import type { ApiClient } from "../core/apiClient.ts";
import { isCapabilityDisabled } from "../core/courierError.ts";

const prefix = "/v1/assistant";

/** Knowledge entry snapshot (returned as-is on a hit; contract: no rewriting). */
export interface AssistantAnswerDto {
  readonly id: string;
  readonly question: string;
  readonly answer: string;
  readonly keywords?: readonly string[];
}

/** Query result: when matched=false, answer is absent and suggestTransfer=true (a miss is not an error). */
export interface AssistantQueryDto {
  readonly matched: boolean;
  readonly answer?: AssistantAnswerDto;
  readonly suggestTransfer: boolean;
}

export class AssistantService {
  private readonly api: ApiClient;

  constructor(api: ApiClient) {
    this.api = api;
  }

  /** Ask a question (1-500 characters; empty/overlong = caller error, server 400).
   *  Miss → matched=false + suggestTransfer=true; the UI calls the Support domain to file a ticket for human transfer accordingly. */
  async queryAsync(text: string): Promise<AssistantQueryDto | null> {
    try {
      return await this.api.request<AssistantQueryDto>("POST", prefix + "/query", { text }, true);
    } catch (e) {
      if (isCapabilityDisabled(e)) {
        return null; // contract: capability not wired → hide the assistant entry point
      }
      throw e; // parameter / rate limit / network errors are still thrown to the caller
    }
  }
}
