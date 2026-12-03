// L3 platform adaptation (Cocos Creator native/Web): minimal structural typing of the engine's sys.localStorage
// (zero external dependencies, surfaces defined on demand). Integrators pass the real sys.localStorage object into the factory;
// tests inject an isomorphic fake (structural typing, duck matching).

/** Synchronous storage surface (same shape as Cocos Creator sys.localStorage; values stored as strings). */
export interface CocosStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}
