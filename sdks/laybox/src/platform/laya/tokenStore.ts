// L3 platform adaptation (Layabox): LocalStorage implementation of TokenStore. Sessions persist to local storage (isolated
// by key prefix); corrupted data tears down as "unauthenticated" without throwing.
import { isSessionDto } from "../../core/tokenStore.ts";
import type { TokenStore } from "../../core/tokenStore.ts";
import type { SessionDto } from "../../core/types.ts";
import type { LayaStorage } from "./layaApi.ts";

const defaultKey = "courier.session";

export function createLayaboxTokenStore(storage: LayaStorage, key: string = defaultKey): TokenStore {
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
          // Valid JSON but not a session object (string/number/array/`{}`/missing fields/empty token): tear down as unauthenticated.
          try {
            storage.removeItem(key);
          } catch {
            // Delete failed (disk full/permissions/storage error): still degrade to unauthenticated, never throw.
          }
          return null;
        }
        return parsed;
      } catch {
        try {
          storage.removeItem(key); // corrupted data: local teardown (the next request naturally 401s)
        } catch {
          // Delete failed: still degrade to unauthenticated, never throw.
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
