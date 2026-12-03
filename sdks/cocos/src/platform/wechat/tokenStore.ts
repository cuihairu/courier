// L3 platform adaptation (WeChat minigame): TokenStore backed by wx storage.
// The session is persisted to WeChat local storage (isolated by key prefix); corrupt data is swept away as "unauthenticated" and never throws.
import { isSessionDto } from "../../core/tokenStore.ts";
import type { TokenStore } from "../../core/tokenStore.ts";
import type { SessionDto } from "../../core/types.ts";
import type { WxStorage } from "./wxApi.ts";

const defaultKey = "courier.session";

export function createWechatTokenStore(wx: WxStorage, key: string = defaultKey): TokenStore {
  return {
    load(): SessionDto | null {
      let raw: string;
      try {
        raw = wx.getStorageSync(key);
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
            wx.removeStorageSync(key);
          } catch {
            // Removal failed (disk full / permission / storage error): still degrades to unauthenticated, no throw.
          }
          return null;
        }
        return parsed;
      } catch {
        try {
          wx.removeStorageSync(key); // corrupt data: swept away locally (the next request 401s naturally)
        } catch {
          // Removal failed: still degrades to unauthenticated, no throw.
        }
        return null;
      }
    },
    save(session: SessionDto): void {
      wx.setStorageSync(key, JSON.stringify(session));
    },
    clear(): void {
      wx.removeStorageSync(key);
    },
  };
}
