// L3 platform adaptation (Layabox): minimal structural types for the platform faces (zero external dependencies, faces defined as needed). The
// integrator passes the real platform object into the factory; tests inject an isomorphic fake (structural typing, duck
// matching). LayaAir targets (Web / mini-game shells) generally offer XHR and LocalStorage shapes, so the facade is built on those; engine version differences are
// contained on the integrator's binding side and never enter the SDK.

/** Synchronous storage face (same shape as Laya.LocalStorage / window.localStorage; values stored and read as strings). */
export interface LayaStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

/** Minimal XMLHttpRequest face (only the properties and methods the SDK uses; onabort normalizes streaming cancellation). */
export interface XhrLike {
  open(method: string, url: string): void;
  setRequestHeader(name: string, value: string): void;
  send(body?: string | null): void;
  timeout: number;
  status: number;
  /** readyState (the streaming source branches on LOADING/DONE; 3 = body partially readable, 4 = finished). */
  readyState: number;
  responseText: string;
  getAllResponseHeaders(): string;
  onload: (() => void) | null;
  onerror: (() => void) | null;
  ontimeout: (() => void) | null;
  onabort: (() => void) | null;
  /** Body increment callback (LOADING state; responseText already holds every received byte, the streaming source takes increments by consumption offset). */
  onprogress: (() => void) | null;
}

/** XHR construction face (inject the real XMLHttpRequest constructor or a test fake). */
export type XhrFactory = () => XhrLike;

/** Foreground/background + network signal face (LayaAir runtime = document visibility +
 *  navigator onLine; the integrator bridges engine events onto this face, tests inject a fake). */
export interface LayaboxAppHooks {
  onVisibilityChange(callback: (visible: boolean) => void): void;
  onNetworkStatusChange(callback: (isConnected: boolean) => void): void;
}
