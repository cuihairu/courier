// L3 platform adapter (WeChat miniprogram): minimal structural types over the global wx (zero external deps, on-demand surfaces).
// Integrators pass the real wx into the factories; tests inject an isomorphic fake (structural typing, duck matching).

/** Synchronous storage surface (wx.getStorageSync etc.; values read/written as strings). */
export interface WxStorage {
  getStorageSync(key: string): string;
  setStorageSync(key: string, value: string): void;
  removeStorageSync(key: string): void;
}

export interface WxRequestTask {
  abort(): void;
}

/** wx.request options (only the surfaces the SDK uses; data is the request body string). */
export interface WxRequestOptions {
  url: string;
  method: string;
  header: Record<string, string>;
  data?: string;
  timeout?: number;
  success(res: { statusCode: number; header: Record<string, string>; data?: unknown }): void;
  fail(err: { errMsg: string }): void;
}

export interface WxRequester {
  /** Plain and chunked requests share this method; when options carry enableChunked the chunked path applies. */
  request(options: WxRequestOptions | WxChunkedRequestOptions): WxRequestTask | WxChunkedRequestTask;
}

/** wx.request chunked options: options carry enableChunked, the response body arrives via
 *  requestTask.onChunkReceived, and the success callback no longer carries data. */
export interface WxChunkedRequestOptions {
  url: string;
  method: string;
  header: Record<string, string>;
  enableChunked: boolean;
  success(res: { statusCode: number; header: Record<string, string> }): void;
  fail(err: { errMsg: string }): void;
}

/** Chunked task surface: one extra onChunkReceived (delivers ArrayBuffer per chunk). */
export interface WxChunkedRequestTask extends WxRequestTask {
  onChunkReceived(callback: (res: { data: ArrayBuffer }) => void): void;
}

/** The wx surface needed by the streaming adapter (input of createWechatSseSource; the real wx satisfies it naturally). */
export interface WxChunkedRequester {
  request(options: WxChunkedRequestOptions): WxChunkedRequestTask;
}

/** Foreground/background and network signal surface (miniprogram: wx.onAppShow/onAppHide/onNetworkStatusChange). */
export interface WxAppHooks {
  onAppShow(callback: () => void): void;
  onAppHide(callback: () => void): void;
  onNetworkStatusChange(callback: (res: { isConnected: boolean }) => void): void;
}

/** The wx surfaces this adapter uses (pass the real wx or a test fake). */
export type WechatApi = WxStorage & WxRequester & WxAppHooks;
