// M3 player profile client (contract player.md Frozen v1). All four endpoints are Bearer-authenticated;
// 501 capability not wired → null (the caller hides the profile UI; the capability quietly does not exist).
// Red line as in the contract: the SDK collects no email / phone / device / behavior fields; character data belongs to each game.
import type { ApiClient } from "../core/apiClient.ts";
import type { Page } from "../contract/envelope.ts";
import { isCapabilityDisabled } from "../core/courierError.ts";

const prefix = "/v1/player";

/** Account profile (lazily created: the first call yields the default profile with display name Player). */
export interface PlayerProfileDto {
  readonly displayName: string;
  readonly avatarUrl?: string;
  readonly createdAt: string;
  readonly updatedAt: string;
}

/** Bound character (boundAt ascending; isolated by scope). */
export interface PlayerCharacterDto {
  readonly playerId: string;
  readonly boundAt: string;
}

export class PlayerService {
  private readonly api: ApiClient;

  constructor(api: ApiClient) {
    this.api = api;
  }

  /** Fetch the account profile (lazily created). */
  async getProfileAsync(): Promise<PlayerProfileDto | null> {
    return await this.sendOrDisabled<PlayerProfileDto>("GET", prefix + "/profile");
  }

  /** Update the profile: passing undefined for displayName/avatarUrl means leave that field unchanged (undefined is not sent);
   *  the response body is authoritative (the server-trimmed values), and callers refresh the UI from the return value. */
  async updateProfileAsync(displayName?: string, avatarUrl?: string | null):
    Promise<PlayerProfileDto | null> {
    const body: Record<string, unknown> = {};
    if (displayName !== undefined) body.displayName = displayName;
    if (avatarUrl !== undefined) body.avatarUrl = avatarUrl;
    return await this.sendOrDisabled<PlayerProfileDto>("PATCH", prefix + "/profile", body);
  }

  /** Character map bound in this game (boundAt ascending; isolated by scope, server semantics). */
  async listCharactersAsync(): Promise<Page<PlayerCharacterDto> | null> {
    return await this.sendOrDisabled<Page<PlayerCharacterDto>>("GET", prefix + "/characters");
  }

  /** Bind a character: idempotent (rebinding returns the existing record); limit 50 per account per game. */
  async bindCharacterAsync(playerId: string): Promise<PlayerCharacterDto | null> {
    return await this.sendOrDisabled<PlayerCharacterDto>("POST", prefix + "/characters",
      { playerId });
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
