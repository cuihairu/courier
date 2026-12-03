// L3 platform adaptation (WeChat minigame): minimal structural typing of the wx global (zero external dependencies, surfaces defined on demand).
// Integrators pass the real wx object into the factories; tests inject an isomorphic fake (structural typing, duck matching).

/** Synchronous storage surface (wx.getStorageSync and friends; values stored as strings). */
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

/** wx.request chunked options: options carry enableChunked, the response body is
 *  delivered via requestTask.onChunkReceived, and the success callback no longer carries data. */
export interface WxChunkedRequestOptions {
  url: string;
  method: string;
  header: Record<string, string>;
  enableChunked: boolean;
  success(res: { statusCode: number; header: Record<string, string> }): void;
  fail(err: { errMsg: string }): void;
}

/** Chunked task surface: adds onChunkReceived (ArrayBuffer delivered per chunk). */
export interface WxChunkedRequestTask extends WxRequestTask {
  onChunkReceived(callback: (res: { data: ArrayBuffer }) => void): void;
}

export interface WxRequester {
  /** Plain and chunked requests share this one method; options carrying enableChunked are treated as chunked. */
  request(options: WxRequestOptions | WxChunkedRequestOptions): WxRequestTask | WxChunkedRequestTask;
}

/** The wx surfaces the streaming adaptation needs (argument of createWechatSseSource; the real wx satisfies it naturally). */
export interface WxChunkedRequester {
  request(options: WxChunkedRequestOptions): WxChunkedRequestTask;
}

/** Foreground/background and network signal surface (minigame: wx.onShow/onHide/onNetworkStatusChange). */
export interface WxAppHooks {
  onShow(callback: () => void): void;
  onHide(callback: () => void): void;
  onNetworkStatusChange(callback: (res: { isConnected: boolean }) => void): void;
}

/** The union of wx surfaces this adapter uses (pass the real wx or a test fake). */
export type WechatApi = WxStorage & WxRequester & WxAppHooks;
