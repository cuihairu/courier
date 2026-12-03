// Layabox streaming adapter tests (zero dependencies, node:test): createLayaSseSource over
// XHR stream reads — onprogress increments (split by the consumed offset), onload's clean close reconnects, the header/status first-beat back-fill,
// multi-byte sequences across chunks, heartbeat silence, connect-failure retries, Retry-After taking effect, and abort's clean stop.
// Run: node --test tests/layaStream.test.ts
import assert from "node:assert/strict";
import { test } from "node:test";
import type { SseStreamRequest } from "../src/core/sseStream.ts";
import { TransportError } from "../src/core/transport.ts";
import { SseStreamClient } from "../src/service/sseStreamClient.ts";
import { createLayaSseSource } from "../src/platform/laya/sseSource.ts";

/** Yields a macro task (prevents a pure-microtask spin from starving waitUntil's timer). */
const yieldSleep = async () => new Promise<void>((r) => setTimeout(r, 0));

async function waitUntil(cond: () => boolean, ms = 5000): Promise<void> {
  const deadline = Date.now() + ms;
  while (!cond()) {
    if (Date.now() > deadline) {
      throw new Error("condition not met in time");
    }
    await new Promise<void>((r) => setTimeout(r, 10));
  }
}

async function awaitSettled(p: Promise<unknown>, ms = 5000): Promise<void> {
  let done = false;
  p.then(() => { done = true; }, () => { done = true; });
  await waitUntil(() => done, ms);
}

/** fake XHR: the test drives the streaming phases manually via head/progress/finish/fail. */
class FakeLayaXhr {
  method = "";
  url = "";
  headers: Record<string, string> = {};
  timeout = 0;
  status = 0;
  readyState = 0;
  responseText = "";
  rawHeaders = "";
  aborted = 0;
  sent = false;
  onprogress: (() => void) | null = null;
  onload: (() => void) | null = null;
  onerror: (() => void) | null = null;
  ontimeout: (() => void) | null = null;
  onabort: (() => void) | null = null;

  open(method: string, url: string): void {
    this.method = method;
    this.url = url;
  }
  setRequestHeader(name: string, value: string): void {
    this.headers[name] = value;
  }
  send(): void {
    this.sent = true;
  }
  getAllResponseHeaders(): string {
    return this.rawHeaders;
  }
  abort(): void {
    this.aborted++;
    this.onabort?.();
  }

  /** Headers arrived (the LOADING state; the status code/headers are readable). */
  head(statusCode: number, header: Record<string, string>): void {
    this.status = statusCode;
    this.rawHeaders = Object.entries(header).map(([k, v]) => `${k}: ${v}`).join("\r\n");
    this.readyState = 3;
  }
  /** Body increment: the callback fires after responseText accumulates (the browser's built-in streaming decode keeps multi-byte sequences intact across chunks). */
  progress(text: string): void {
    this.responseText += text;
    this.readyState = 3;
    this.onprogress?.();
  }
  /** Clean stream close (DONE): the source normalizes it as stream end and the orchestration layer reconnects. */
  finish(): void {
    this.readyState = 4;
    this.onload?.();
  }
  /** Network failure (shared by connect failures and mid-stream breaks). */
  fail(): void {
    this.onerror?.();
  }
  /** Timeout (long-lived connections set none; a timeout normalizes to a broken stream). */
  timedOut(): void {
    this.ontimeout?.();
  }
}

class FakeXhrFactory {
  xhrs: FakeLayaXhr[] = [];
  constructor() {
    const self = this;
    this.create = () => {
      const xhr = new FakeLayaXhr();
      self.xhrs.push(xhr);
      return xhr;
    };
  }
  create: () => FakeLayaXhr;
}

function makeRequest(token: () => string): SseStreamRequest {
  return {
    url: "https://layabox.example.com/v1/messages/stream",
    headers: { "X-Courier-Game-Id": "game_demo" },
    tokenProvider: token,
  };
}

test("laya sse streams frames, heartbeat silent, multibyte across progress", async () => {
  const factory = new FakeXhrFactory();
  let token = 0;
  const controller = new AbortController();
  let run: Promise<void> | undefined;
  try {
    const client = new SseStreamClient({
      source: createLayaSseSource(factory.create),
      sleep: yieldSleep,
    });
    const events: { type: string; id?: string; data: string }[] = [];
    run = client.run(makeRequest(() => "tok-" + ++token), (e) => events.push(e), () => {}, controller.signal);
    await waitUntil(() => factory.xhrs.length >= 1);
    factory.xhrs[0].head(200, { "Content-Type": "text/event-stream" });
    // The increment boundary lands between the Chinese text and the emoji (🎮 = 4 bytes)
    factory.xhrs[0].progress("id: 1\nevent: announcement.published\ndata: {\"title\":\"公告\"}");
    factory.xhrs[0].progress("🎮\n\n: ping\n\nid: 2\nevent: config.updated\ndata: {\"configVersion\":7}\n\n");
    await waitUntil(() => events.length >= 2);
    assert.equal(events[0].type, "announcement.published");
    assert.equal(events[0].id, "1");
    assert.equal(events[0].data, "{\"title\":\"公告\"}🎮");
    assert.equal(events[1].type, "config.updated");
    assert.equal(factory.xhrs.length, 1);
    assert.equal(factory.xhrs[0].method, "GET");
    assert.equal(factory.xhrs[0].timeout, 0); // long-lived connections set no timeout
    assert.equal(factory.xhrs[0].headers["Accept"], "text/event-stream");
    assert.equal(factory.xhrs[0].headers["Authorization"], "Bearer tok-1");
    assert.equal(factory.xhrs[0].headers["X-Courier-Game-Id"], "game_demo");
  } finally {
    controller.abort();
    if (run) await awaitSettled(run);
  }
});

test("laya sse clean stream end reconnects with fresh token", async () => {
  const factory = new FakeXhrFactory();
  let token = 0;
  const controller = new AbortController();
  let run: Promise<void> | undefined;
  try {
    const client = new SseStreamClient({
      source: createLayaSseSource(factory.create),
      sleep: yieldSleep,
    });
    const events: { type: string }[] = [];
    run = client.run(makeRequest(() => "tok-" + ++token), (e) => events.push(e), () => {}, controller.signal);
    await waitUntil(() => factory.xhrs.length >= 1);
    factory.xhrs[0].head(200, {});
    factory.xhrs[0].progress("id: 9\nevent: support.ticket_replied\ndata: {}\n\n");
    await waitUntil(() => events.length >= 1);
    factory.xhrs[0].finish(); // the server closes the stream cleanly (onload) -> reconnect
    await waitUntil(() => factory.xhrs.length >= 2);
    factory.xhrs[1].head(200, {});
    factory.xhrs[1].progress("id: 10\nevent: config.updated\ndata: {\"a\":1}\n\n");
    await waitUntil(() => events.length >= 2);
    assert.equal(events[0].type, "support.ticket_replied");
    assert.equal(events[1].type, "config.updated");
    assert.equal(factory.xhrs[0].headers["Authorization"], "Bearer tok-1");
    assert.equal(factory.xhrs[1].headers["Authorization"], "Bearer tok-2"); // freshly fetched on reconnect
  } finally {
    controller.abort();
    if (run) await awaitSettled(run);
  }
});

test("laya sse connect failure retries then delivers", async () => {
  const factory = new FakeXhrFactory();
  const controller = new AbortController();
  let run: Promise<void> | undefined;
  try {
    const client = new SseStreamClient({
      source: createLayaSseSource(factory.create),
      sleep: yieldSleep,
    });
    const events: { type: string }[] = [];
    run = client.run(makeRequest(() => "tok-x"), (e) => events.push(e), () => {}, controller.signal);
    await waitUntil(() => factory.xhrs.length >= 1);
    factory.xhrs[0].fail(); // connect network failure -> reconnect
    await waitUntil(() => factory.xhrs.length >= 2);
    factory.xhrs[1].head(200, {});
    factory.xhrs[1].progress("id: 1\nevent: announcement.published\ndata: {}\n\n");
    await waitUntil(() => events.length >= 1);
    assert.equal(events[0].type, "announcement.published");
    assert.equal(factory.xhrs.length, 2); // one retry after the failure
  } finally {
    controller.abort();
    if (run) await awaitSettled(run);
  }
});

test("laya sse abort calls xhr abort and stops cleanly", async () => {
  const factory = new FakeXhrFactory();
  const controller = new AbortController();
  const client = new SseStreamClient({
    source: createLayaSseSource(factory.create),
    sleep: yieldSleep,
  });
  const events: { type: string }[] = [];
  const reasons: string[] = [];
  const run = client.run(makeRequest(() => "tok-x"), (e) => events.push(e),
    (r) => reasons.push(r), controller.signal);
  await waitUntil(() => factory.xhrs.length >= 1);
  controller.abort();
  await awaitSettled(run);
  assert.equal(factory.xhrs[0].aborted, 1); // xhr.abort was called
  assert.deepEqual(events, []);
  assert.deepEqual(reasons, []); // a clean stop emits no terminal state
});

test("laya sse honors Retry-After on 429", async () => {
  const factory = new FakeXhrFactory();
  const sleeps: number[] = [];
  const controller = new AbortController();
  const client = new SseStreamClient({
    source: createLayaSseSource(factory.create),
    sleep: async (ms) => { sleeps.push(ms); await yieldSleep(); },
  });
  let run: Promise<void> | undefined;
  try {
    run = client.run(makeRequest(() => "tok-x"), () => {}, () => {}, controller.signal);
    await waitUntil(() => factory.xhrs.length >= 1);
    factory.xhrs[0].head(429, { "Retry-After": "7" });
    factory.xhrs[0].progress("{\"error\":\"rate limited\"}"); // the error body: back-filled on the onprogress first beat
    await waitUntil(() => sleeps.length >= 1);
    assert.equal(sleeps[0], 7000); // uppercase header keys still work (the adapter lowercases)
  } finally {
    controller.abort();
    if (run) await awaitSettled(run);
  }
});

test("laya sse empty stream ends clean and reconnects", async () => {
  const factory = new FakeXhrFactory();
  let token = 0;
  const controller = new AbortController();
  let run: Promise<void> | undefined;
  try {
    const client = new SseStreamClient({
      source: createLayaSseSource(factory.create),
      sleep: yieldSleep,
    });
    const events: { type: string }[] = [];
    run = client.run(makeRequest(() => "tok-" + ++token), (e) => events.push(e), () => {}, controller.signal);
    await waitUntil(() => factory.xhrs.length >= 1);
    factory.xhrs[0].head(200, {});
    factory.xhrs[0].finish(); // DONE with no body: the onload first-beat back-fill + stream end -> reconnect
    await waitUntil(() => factory.xhrs.length >= 2);
    assert.deepEqual(events, []);
    assert.equal(factory.xhrs[0].headers["Authorization"], "Bearer tok-1");
    assert.equal(factory.xhrs[1].headers["Authorization"], "Bearer tok-2");
  } finally {
    controller.abort();
    if (run) await awaitSettled(run);
  }
});

test("laya sse source 守卫:已取消拒连;工厂同步抛错归一(Error 与非 Error);send 同步抛错归一", async () => {
  const factory = new FakeXhrFactory();
  const controller = new AbortController();
  controller.abort();
  await assert.rejects(
    () => createLayaSseSource(factory.create).connect(makeRequest(() => "t"), controller.signal),
    (e: unknown) => e instanceof TransportError && e.message === "aborted");

  const boom = { create: () => { throw new Error("xhr down"); } };
  await assert.rejects(
    () => createLayaSseSource(boom.create as never).connect(makeRequest(() => "t")),
    (e: unknown) => e instanceof TransportError && e.message === "xhr down");

  const rawBoom = { create: () => { throw "xhr broken"; } };
  await assert.rejects(
    () => createLayaSseSource(rawBoom.create as never).connect(makeRequest(() => "t")),
    (e: unknown) => e instanceof TransportError && e.message === "xhr broken");

  const sendBoom = {
    open() {}, setRequestHeader() {}, send() { throw new Error("send boom"); }, abort() {},
    getAllResponseHeaders() { return ""; },
    timeout: 0, status: 0, readyState: 0, responseText: "",
    onprogress: null, onload: null, onerror: null, ontimeout: null, onabort: null,
  };
  await assert.rejects(
    () => createLayaSseSource((() => sendBoom) as never).connect(makeRequest(() => "t")),
    (e: unknown) => e instanceof TransportError && e.message === "send boom");
});

test("laya sse connection:CRLF 行剥除;progress 携 DONE 交流尾;abort/close 抛错被吞", async () => {
  const factory = new FakeXhrFactory();
  const controller = new AbortController();
  const connPromise = createLayaSseSource(factory.create).connect(makeRequest(() => "t"), controller.signal);
  const xhr = factory.xhrs[0]; // the factory builds the xhr synchronously; FakeLayaXhr is driven fully manually

  xhr.head(200, {});
  xhr.progress("event: a\r\n\r\n"); // first beat: back-fills the connection and resolves
  const conn = await connPromise;
  assert.equal(await conn.readLine(), "event: a"); // the trailing \r is stripped from the line
  assert.equal(await conn.readLine(), ""); // the frame-separating blank line

  // onprogress carrying DONE (some browsers emit the last beat at readyState=4 when the body is exhausted): treated as stream end
  xhr.responseText += "data: {}\n\n";
  xhr.readyState = 4;
  xhr.onprogress?.();
  assert.equal(await conn.readLine(), "data: {}");
  assert.equal(await conn.readLine(), "");
  assert.equal(await conn.readLine(), null); // stream end via DONE (a clean end, no failure)

  xhr.abort = () => { throw new Error("abort boom"); };
  controller.abort(); // onAbort swallows the error thrown by xhr.abort
  conn.close(); // an error thrown by abort inside close is swallowed the same way
  assert.equal(await conn.readLine(), null); // still a clean end
});

test("laya sse 事件回调内取消:循环顶检查净停收尾(不重连不发终态)", async () => {
  const factory = new FakeXhrFactory();
  const controller = new AbortController();
  const client = new SseStreamClient({
    source: createLayaSseSource(factory.create),
    sleep: yieldSleep,
  });
  const events: { type: string }[] = [];
  const reasons: string[] = [];
  const run = client.run(makeRequest(() => "tok-x"), (e) => {
    events.push(e);
    controller.abort(); // cancelled synchronously inside the event callback: checked at the loop top after readLine returns
  }, (r) => reasons.push(r), controller.signal);
  await waitUntil(() => factory.xhrs.length >= 1);
  factory.xhrs[0].head(200, {});
  factory.xhrs[0].progress("id: 1\nevent: config.updated\ndata: {}\n\n");
  await awaitSettled(run);
  assert.equal(events.length, 1);
  assert.equal(factory.xhrs.length, 1); // clean stop: no reconnect
  assert.ok(factory.xhrs[0].aborted >= 1); // the signal listener and close each abort once
  assert.deepEqual(reasons, []); // a clean stop fires no terminal-state callback
});

test("laya sse source:无 headers 建连(headers ?? {} 空头集,无业务头)", async () => {
  const factory = new FakeXhrFactory();
  const request: SseStreamRequest = {
    url: "https://layabox.example.com/v1/messages/stream",
    tokenProvider: () => "tok-1",
  };
  const connPromise = createLayaSseSource(factory.create).connect(request);
  const xhr = factory.xhrs[0];
  xhr.head(200, {});
  xhr.progress("id: 1\nevent: announcement.published\ndata: {}\n\n");
  const conn = await connPromise;
  assert.equal(conn.statusCode, 200);
  assert.equal(xhr.headers["Accept"], "text/event-stream"); // the fixed header is still present
  assert.equal(xhr.headers["Authorization"], undefined); // the source only passes through: Bearer is assembled by the orchestration layer
  assert.equal(xhr.headers["X-Courier-Game-Id"], undefined); // headers absent: the for-of iterates zero times
  assert.equal(await conn.readLine(), "id: 1");
});

test("laya sse timeout 归一断流:建连超时走重连,流中断超时断流重连", async () => {
  const factory = new FakeXhrFactory();
  let token = 0;
  const controller = new AbortController();
  let run: Promise<void> | undefined;
  try {
    const client = new SseStreamClient({
      source: createLayaSseSource(factory.create),
      sleep: yieldSleep,
    });
    const events: { type: string }[] = [];
    run = client.run(makeRequest(() => "tok-" + ++token), (e) => events.push(e), () => {}, controller.signal);
    await waitUntil(() => factory.xhrs.length >= 1);
    factory.xhrs[0].timedOut(); // connect timeout -> normalized to a broken stream and retried
    await waitUntil(() => factory.xhrs.length >= 2);
    factory.xhrs[1].head(200, {});
    factory.xhrs[1].progress("id: 1\nevent: announcement.published\ndata: {}\n\n");
    await waitUntil(() => events.length >= 1);
    assert.equal(events[0].type, "announcement.published");
    assert.equal(factory.xhrs[0].headers["Authorization"], "Bearer tok-1");
    assert.equal(factory.xhrs[1].headers["Authorization"], "Bearer tok-2");

    // Mid-stream timeout: the connection was established -> breakStream -> reconnect
    factory.xhrs[1].timedOut();
    await waitUntil(() => factory.xhrs.length >= 3);
    factory.xhrs[2].head(200, {});
    factory.xhrs[2].progress("id: 2\nevent: config.updated\ndata: {}\n\n");
    await waitUntil(() => events.length >= 2);
    assert.equal(events[1].type, "config.updated");
    assert.equal(factory.xhrs[2].headers["Authorization"], "Bearer tok-3");
  } finally {
    controller.abort();
    if (run) await awaitSettled(run);
  }
});
