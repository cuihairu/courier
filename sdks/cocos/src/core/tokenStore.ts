// Session token storage abstraction (isomorphic with unity ITokenStore): integrators implement it per platform
// (Cocos native / WeChat minigame storage; plaintext PlayerPrefs-style global caching is forbidden).
import type { SessionDto } from "./types.ts";

export interface TokenStore {
  load(): SessionDto | null;
  save(session: SessionDto): void;
  clear(): void;
}

/** Session shape validation (contract auth.md session data model): a valid session must be an object and all
 *  five required credential/device fields must be non-empty strings — missing/empty/non-string means not a session.
 *  (Platform adapters use it in load to distinguish "valid JSON but not a session object" from a real session;
 *   corrupted data is treated as "unauthenticated" and wiped, not thrown.) */
export function isSessionDto(v: unknown): v is SessionDto {
  if (typeof v !== "object" || v === null || Array.isArray(v)) {
    return false;
  }
  const s = v as Record<string, unknown>;
  return typeof s.accessToken === "string" && s.accessToken.length > 0 &&
    typeof s.refreshToken === "string" && s.refreshToken.length > 0 &&
    typeof s.accessExpiresAt === "string" && s.accessExpiresAt.length > 0 &&
    typeof s.refreshExpiresAt === "string" && s.refreshExpiresAt.length > 0 &&
    typeof s.deviceId === "string" && s.deviceId.length > 0;
}

/** In-memory implementation (the default for tests and scenarios that skip persistence; void once the process exits). */
export class MemoryTokenStore implements TokenStore {
  private session: SessionDto | null = null;

  load(): SessionDto | null {
    return this.session;
  }

  save(session: SessionDto): void {
    this.session = session;
  }

  clear(): void {
    this.session = null;
  }
}
