// L3 platform adaptation (Cocos Creator native/Web): TokenStore backed by localStorage.
// The session is persisted to the engine's localStorage (isolated by key prefix); corrupt data is swept away as "unauthenticated" and never throws.
import { isSessionDto } from "../../core/tokenStore.ts";
import type { TokenStore } from "../../core/tokenStore.ts";
import type { SessionDto } from "../../core/types.ts";
import type { CocosStorage } from "./cocosApi.ts";

const defaultKey = "courier.session";

export function createCocosTokenStore(storage: CocosStorage, key: string = defaultKey): TokenStore {
  return {
    load(): SessionDto | null {
      let raw: string | null;
      try {
        raw = storage.getItem(key);
      } catch {
        return null;
      }
      if (!raw) {
        return null;
      }
      try {
        const parsed: unknown = JSON.parse(raw);
        if (!isSessionDto(parsed)) {
          // Valid JSON but not a session object (string/number/array/`{}`/missing field/empty token): swept away as unauthenticated.
          try {
            storage.removeItem(key);
          } catch {
            // Removal failed (disk full / permission / storage error): still degrades to unauthenticated, no throw.
          }
          return null;
        }
        return parsed;
      } catch {
        try {
          storage.removeItem(key); // corrupt data: swept away locally (the next request 401s naturally)
        } catch {
          // Removal failed: still degrades to unauthenticated, no throw.
        }
        return null;
      }
    },
    save(session: SessionDto): void {
      storage.setItem(key, JSON.stringify(session));
    },
    clear(): void {
      storage.removeItem(key);
    },
  };
}
