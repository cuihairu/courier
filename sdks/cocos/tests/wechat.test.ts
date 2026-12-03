// WeChat minigame adapter tests (zero dependencies): fake wx injected via a factory; storage persistence,
// request wire normalization, idempotent suspend/resume on foreground/background and network signals, and full-chain composition with core.
import assert from "node:assert/strict";
import { test } from "node:test";
import { CourierClient } from "../src/core/courierClient.ts";
import { LifecycleMachine, LifecycleState, LifecycleTrigger } from "../src/core/lifecycle.ts";
import { TransportError } from "../src/core/transport.ts";
import { WechatLifecycleMonitor } from "../src/platform/wechat/lifecycleMonitor.ts";
import { createWechatTokenStore } from "../src/platform/wechat/tokenStore.ts";
import { createWechatTransport } from "../src/platform/wechat/transport.ts";
import type { WxRequestOptions } from "../src/platform/wechat/wxApi.ts";

const sessionDto = {
  account: { id: "acc_1", type: "GUEST", status: "ACTIVE", createdAt: "t" },
  accessToken: "access-1", accessExpiresAt: "t",
  refreshToken: "refresh-1", refreshExpiresAt: "t", deviceId: "device-1",
};

// ---- fake wx (structural type duck-matches WechatApi) ----

interface ScriptItem {
  statusCode?: number;
  header?: Record<string, string>;
  data?: unknown;
  errMsg?: string;
}

class FakeWx {
  storage = new Map<string, string>();
  requests: WxRequestOptions[] = [];
  script: ScriptItem[] = [];
  handlers: {
    show?: () => void;
    hide?: () => void;
    net?: (res: { isConnected: boolean }) => void;
  } = {};

  getStorageSync(key: string): string {
    return this.storage.get(key) ?? "";
  }
  setStorageSync(key: string, value: string): void {
    this.storage.set(key, value);
  }
  removeStorageSync(key: string): void {
    this.storage.delete(key);
  }
  request(options: WxRequestOptions): { abort(): void } {
    this.requests.push(options);
    const next = this.script.shift() ?? { errMsg: "request:fail script exhausted" };
    queueMicrotask(() => {
      if (next.errMsg !== undefined) {
        options.fail({ errMsg: next.errMsg });
      } else {
        options.success({
          statusCode: next.statusCode ?? 200,
          header: next.header ?? {},
          data: next.data,
        });
      }
    });
    return { abort: () => {} };
  }
  onShow(callback: () => void): void {
    this.handlers.show = callback;
  }
  onHide(callback: () => void): void {
    this.handlers.hide = callback;
  }
  onNetworkStatusChange(callback: (res: { isConnected: boolean }) => void): void {
    this.handlers.net = callback;
  }
}

const sessionJson = JSON.stringify(sessionDto);

// ---- TokenStore(wx storage) ----

test("wx tokenStore:save/load 往返;clear 移除;缺失返回 null", () => {
  const wx = new FakeWx();
  const store = createWechatTokenStore(wx);

  assert.equal(store.load(), null); // empty storage
  store.save(sessionDto);
  assert.equal(wx.storage.get("courier.session"), sessionJson); // persisted as a JSON string
  assert.deepEqual(store.load(), sessionDto);

  store.clear();
  assert.equal(wx.storage.get("courier.session"), undefined);
  assert.equal(store.load(), null);
});

test("wx tokenStore:storage 读取异常安全降级返回 null(不反噬)", () => {
  const wx = new FakeWx();
  wx.setStorageSync("courier.session", sessionJson);
  const store = createWechatTokenStore(wx);
  wx.getStorageSync = () => { throw new Error("storage broken"); };
  assert.equal(store.load(), null); // read error: degrades as unauthenticated, does not throw
});

test("wx tokenStore:自定义 key 前缀;损坏数据清场返回 null", () => {
  const wx = new FakeWx();
  const store = createWechatTokenStore(wx, "courier.session.dev");
  assert.equal(store.load(), null);

  wx.storage.set("courier.session.dev", "{not-json");
  assert.equal(store.load(), null);
  assert.equal(wx.storage.get("courier.session.dev"), undefined); // cleared
});

test("wx tokenStore:合法 JSON 非会话对象清场返回 null", () => {
  const badShapes = [
    JSON.stringify("access-1"),
    JSON.stringify(42),
    JSON.stringify([]),
    JSON.stringify({}),
    JSON.stringify({ accessToken: "x" }), // missing refreshToken/expires/deviceId
    JSON.stringify({ accessToken: "", refreshToken: "r", accessExpiresAt: "t", refreshExpiresAt: "t", deviceId: "d" }),
    JSON.stringify({ accessToken: "a", refreshToken: "r", accessExpiresAt: "t", refreshExpiresAt: "t", deviceId: 42 }),
  ];

  for (const raw of badShapes) {
    const wx = new FakeWx();
    wx.setStorageSync("courier.session", raw);
    const store = createWechatTokenStore(wx);
    assert.equal(store.load(), null); // string/number/array/`{}`/missing fields/empty token are all not a session
    assert.equal(wx.storage.get("courier.session"), undefined); // cleared
  }
});

test("wx tokenStore:完整会话通过校验(不误清)", () => {
  const wx = new FakeWx();
  wx.setStorageSync("courier.session", sessionJson);
  const store = createWechatTokenStore(wx);
  assert.deepEqual(store.load(), sessionDto); // the complete session is returned as-is
  assert.equal(wx.storage.get("courier.session"), sessionJson); // not cleared
});

test("wx tokenStore:非会话清理删除失败仍按未认证降级(不抛)", () => {
  const wx = new FakeWx();
  wx.setStorageSync("courier.session", JSON.stringify({ accessToken: "x" })); // missing required fields -> not a session
  wx.removeStorageSync = () => { throw new Error("remove broken"); }; // removal failed
  const store = createWechatTokenStore(wx);
  assert.equal(store.load(), null); // still degrades as unauthenticated, does not throw
});

test("wx tokenStore:损坏数据清理删除失败仍按未认证降级(不抛)", () => {
  const wx = new FakeWx();
  wx.setStorageSync("courier.session", "{not-json"); // corrupted data
  wx.removeStorageSync = () => { throw new Error("remove broken"); }; // removal failed
  const store = createWechatTokenStore(wx);
  assert.equal(store.load(), null); // still degrades as unauthenticated, does not throw
});

// ---- Transport(wx.request) ----

test("wx transport:wire 形状(url/method/header/body/timeout);响应头小写归一", async () => {
  const wx = new FakeWx();
  const transport = createWechatTransport(wx);
  wx.script.push({
    statusCode: 200,
    header: { "Content-Type": "application/json", "X-Trace-Id": "t-1" },
    data: '{"data":{"ok":true}}',
  });

  const resp = await transport.send({
    method: "POST",
    url: "https://api.example.com/v1/identity/guest",
    headers: { "X-Courier-Game-Id": "game_demo", "Content-Type": "application/json" },
    jsonBody: '{"deviceId":"device-1"}',
    timeoutMs: 5000,
  });

  const req = wx.requests[0];
  assert.equal(req.url, "https://api.example.com/v1/identity/guest");
  assert.equal(req.method, "POST");
  assert.deepEqual(req.header, {
    "X-Courier-Game-Id": "game_demo", "Content-Type": "application/json",
  }); // request headers passed through verbatim
  assert.equal(req.data, '{"deviceId":"device-1"}');
  assert.equal(req.timeout, 5000);

  assert.equal(resp.statusCode, 200);
  assert.equal(resp.headers["content-type"], "application/json"); // lowercased
  assert.equal(resp.headers["x-trace-id"], "t-1");
  assert.equal(resp.body, '{"data":{"ok":true}}');
});

test("wx transport:对象响应重新序列化;失败归一 TransportError;缺省超时 10s", async () => {
  const wx = new FakeWx();
  const transport = createWechatTransport(wx);

  wx.script.push({ statusCode: 200, data: { data: { ok: true } } }); // wx parses JSON by default
  const parsed = await transport.send({
    method: "GET", url: "https://api.example.com/x", headers: {}, timeoutMs: 0,
  });
  assert.equal(parsed.body, '{"data":{"ok":true}}');
  assert.equal(wx.requests[0].timeout, 10000); // timeoutMs<=0 -> the default

  wx.script.push({ errMsg: "request:fail timeout" });
  await assert.rejects(
    () => transport.send({ method: "GET", url: "https://api.example.com/x", headers: {}, timeoutMs: 10 }),
    (e: unknown) => e instanceof TransportError && /timeout/.test(e.message),
  );
});

test("wx transport:缺省响应头与 null 响应体降级(header ?? {} 与空体归一)", async () => {
  // real-device defensive branch: success carries no header field and data is always null (bypassing the fake's ?? {} merge)
  const wx = {
    request(options: WxRequestOptions) {
      queueMicrotask(() => options.success({ statusCode: 502, data: null } as never));
      return { abort() {} };
    },
  };
  const resp = await createWechatTransport(wx as never).send({
    method: "GET", url: "https://api.example.com/x", headers: {}, timeoutMs: 5,
  });
  assert.equal(resp.statusCode, 502);
  assert.deepEqual(resp.headers, {}); // header absent: ?? {} yields an empty header set
  assert.equal(resp.body, ""); // data null: normalized to an empty string
});

// ---- LifecycleMonitor (onShow/onHide/network signals) ----

function playerReadyMachine(): { machine: LifecycleMachine; events: string[] } {
  const machine = new LifecycleMachine();
  const events: string[] = [];
  machine.onEvent((e) => events.push(e.type));
  return { machine, events };
}

test("wx monitor:hide 挂起/ show 恢复回 PlayerReady;成对信号幂等去重", () => {
  const wx = new FakeWx();
  const { machine, events } = playerReadyMachine();
  machine.fire(LifecycleTrigger.InitStarted);
  machine.fire(LifecycleTrigger.InitCompleted);
  machine.fire(LifecycleTrigger.AuthStarted);
  machine.fire(LifecycleTrigger.AuthSucceeded);
  machine.fire(LifecycleTrigger.EnterPlayerReady);

  const monitor = new WechatLifecycleMonitor(machine);
  monitor.bind(wx);

  wx.handlers.hide?.();
  assert.equal(machine.current, LifecycleState.Suspended);
  wx.handlers.hide?.(); // duplicate hide: idempotent, no further event
  wx.handlers.net?.({ isConnected: false }); // network down: already suspended, idempotent

  wx.handlers.show?.();
  assert.equal(machine.current, LifecycleState.PlayerReady); // back to the pre-suspend state
  wx.handlers.show?.(); // duplicate show: idempotent
  wx.handlers.net?.({ isConnected: true }); // network restored: already resumed, idempotent

  assert.deepEqual(events, [
    "lifecycle.initialized", "lifecycle.suspended", "lifecycle.resumed",
  ]);
});

test("wx monitor:断网挂起/恢复;未认证态(Ready)挂起被状态机否决,不粘死", () => {
  const wx = new FakeWx();
  const machine = new LifecycleMachine();
  const events: string[] = [];
  machine.onEvent((e) => events.push(e.type));
  machine.fire(LifecycleTrigger.InitStarted);
  machine.fire(LifecycleTrigger.InitCompleted); // Ready: no suspend semantics before authentication

  const monitor = new WechatLifecycleMonitor(machine);
  monitor.bind(wx);

  wx.handlers.net?.({ isConnected: false }); // Ready--Suspended--> is illegal, tryFire vetoes it
  assert.equal(machine.current, LifecycleState.Ready);
  wx.handlers.show?.(); // the suspended flag is unset; the resume signal has no effect

  wx.handlers.hide?.(); // still illegal
  assert.equal(machine.current, LifecycleState.Ready);
  assert.deepEqual(events, ["lifecycle.initialized"]);

  // after authentication suspend/resume works as usual (the veto does not stick and block later legal signals).
  machine.fire(LifecycleTrigger.AuthStarted);
  machine.fire(LifecycleTrigger.AuthSucceeded);
  machine.fire(LifecycleTrigger.EnterPlayerReady);
  wx.handlers.hide?.();
  assert.equal(machine.current, LifecycleState.Suspended);
  wx.handlers.show?.();
  assert.equal(machine.current, LifecycleState.PlayerReady);
  assert.deepEqual(events, [
    "lifecycle.initialized", "lifecycle.suspended", "lifecycle.resumed",
  ]);
});

// ---- full-chain composition (wechat adapter x core) ----

test("wx 全链:CourierClient(wechat store+transport)+ monitor,登录落盘微信 storage", async () => {
  const wx = new FakeWx();
  const client = new CourierClient({
    config: { endpoint: "https://api.example.com", gameId: "game_demo", env: "prod" },
    transport: createWechatTransport(wx),
    tokenStore: createWechatTokenStore(wx),
    sleep: async () => {},
  });
  const events: string[] = [];
  client.lifecycle.onEvent((e) => events.push(e.type));
  new WechatLifecycleMonitor(client.lifecycle).bind(wx);

  wx.script.push({ statusCode: 200, data: { data: sessionDto } }); // wx object-form response
  client.init();
  const session = await client.guestLoginAsync({ deviceId: "device-1" });

  assert.equal(session.accessToken, "access-1");
  assert.equal(client.lifecycle.current, LifecycleState.PlayerReady);
  assert.deepEqual(wx.requests[0].header["X-Courier-Game-Id"], "game_demo"); // scope header
  assert.equal(wx.storage.get("courier.session"), sessionJson); // the session is persisted to WeChat storage
  assert.deepEqual(events, ["lifecycle.initialized"]);

  // backgrounding suspends -> state machine event; cold-start reopen: a new client restores the session from wx storage.
  wx.handlers.hide?.();
  assert.equal(client.lifecycle.current, LifecycleState.Suspended);
  wx.handlers.show?.();

  const reopened = new CourierClient({
    config: { endpoint: "https://api.example.com", gameId: "game_demo", env: "prod" },
    transport: createWechatTransport(wx),
    tokenStore: createWechatTokenStore(wx),
    sleep: async () => {},
  });
  assert.equal(reopened.session.accessToken(), "access-1"); // cold-start restore
  assert.equal(reopened.lifecycle.current, LifecycleState.Uninitialized); // the state machine does not cross processes
});
