// Cocos native/Web adapter tests (zero dependencies): fake localStorage injected via a factory;
// storage persistence, clearing corrupted data, custom keys, read-error degradation, and full-chain composition with core.
import assert from "node:assert/strict";
import { test } from "node:test";
import { CourierClient } from "../src/core/courierClient.ts";
import { LifecycleState } from "../src/core/lifecycle.ts";
import { createCocosTokenStore } from "../src/platform/native/tokenStore.ts";
import type { CocosStorage } from "../src/platform/native/cocosApi.ts";

const sessionDto = {
  account: { id: "acc_1", type: "GUEST", status: "ACTIVE", createdAt: "t" },
  accessToken: "access-1", accessExpiresAt: "t",
  refreshToken: "refresh-1", refreshExpiresAt: "t", deviceId: "device-1",
};

// ---- fake localStorage (structural type duck-matches CocosStorage) ----

class FakeStorage {
  items = new Map<string, string>();

  getItem(key: string): string | null {
    return this.items.get(key) ?? null;
  }
  setItem(key: string, value: string): void {
    this.items.set(key, value);
  }
  removeItem(key: string): void {
    this.items.delete(key);
  }
}

const sessionJson = JSON.stringify(sessionDto);

// ---- TokenStore(localStorage) ----

test("cocos tokenStore:save/load 往返;clear 移除;缺失返回 null", () => {
  const storage = new FakeStorage();
  const store = createCocosTokenStore(storage);

  assert.equal(store.load(), null); // empty storage
  store.save(sessionDto);
  assert.equal(storage.getItem("courier.session"), sessionJson); // persisted as a JSON string
  assert.deepEqual(store.load(), sessionDto);

  store.clear();
  assert.equal(storage.getItem("courier.session"), null);
  assert.equal(store.load(), null);
});

test("cocos tokenStore:storage 读取异常安全降级返回 null(不反噬)", () => {
  const storage = new FakeStorage();
  storage.setItem("courier.session", sessionJson);
  const store = createCocosTokenStore(storage);
  storage.getItem = () => { throw new Error("storage broken"); };
  assert.equal(store.load(), null); // read error: degrades as unauthenticated, does not throw
});

test("cocos tokenStore:自定义 key 前缀;损坏数据清场返回 null", () => {
  const storage = new FakeStorage();
  const store = createCocosTokenStore(storage, "courier.session.dev");
  assert.equal(store.load(), null);

  storage.items.set("courier.session.dev", "{not-json");
  assert.equal(store.load(), null);
  assert.equal(storage.getItem("courier.session.dev"), null); // cleared
});

test("cocos tokenStore:合法 JSON 非会话对象清场返回 null", () => {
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
    const storage = new FakeStorage();
    storage.setItem("courier.session", raw);
    const store = createCocosTokenStore(storage);
    assert.equal(store.load(), null); // string/number/array/`{}`/missing fields/empty token are all not a session
    assert.equal(storage.getItem("courier.session"), null); // cleared
  }
});

test("cocos tokenStore:完整会话通过校验(不误清)", () => {
  const storage = new FakeStorage();
  storage.setItem("courier.session", sessionJson);
  const store = createCocosTokenStore(storage);
  assert.deepEqual(store.load(), sessionDto); // the complete session is returned as-is
  assert.equal(storage.getItem("courier.session"), sessionJson); // not cleared
});

test("cocos tokenStore:非会话清理删除失败仍按未认证降级(不抛)", () => {
  const storage = new FakeStorage();
  storage.setItem("courier.session", JSON.stringify({ accessToken: "x" })); // missing required fields -> not a session
  storage.removeItem = () => { throw new Error("remove broken"); }; // removal failed
  const store = createCocosTokenStore(storage);
  assert.equal(store.load(), null); // still degrades as unauthenticated, does not throw
});

test("cocos tokenStore:损坏数据清理删除失败仍按未认证降级(不抛)", () => {
  const storage = new FakeStorage();
  storage.setItem("courier.session", "{not-json"); // corrupted data
  storage.removeItem = () => { throw new Error("remove broken"); }; // removal failed
  const store = createCocosTokenStore(storage);
  assert.equal(store.load(), null); // still degrades as unauthenticated, does not throw
});

// ---- full-chain composition (cocos adapter x core) ----

test("cocos 全链:CourierClient(native store)+ fetch 登录落盘 localStorage", async () => {
  const storage = new FakeStorage();
  const fakeTransport = {
    async send(): Promise<{ statusCode: number; headers: Record<string, string>; body: string }> {
      return { statusCode: 200, headers: { "content-type": "application/json" }, body: JSON.stringify({ data: sessionDto }) };
    },
  };
  const client = new CourierClient({
    config: { endpoint: "https://api.example.com", gameId: "game_demo", env: "prod" },
    transport: fakeTransport as never,
    tokenStore: createCocosTokenStore(storage),
    sleep: async () => {},
  });

  client.init();
  const session = await client.guestLoginAsync({ deviceId: "device-1" });
  assert.equal(session.accessToken, "access-1");
  assert.equal(client.lifecycle.current, LifecycleState.PlayerReady);
  assert.equal(storage.getItem("courier.session"), sessionJson); // the session is persisted to localStorage

  // cold-start reopen: a new client restores the session from localStorage; the state machine does not cross processes.
  const reopened = new CourierClient({
    config: { endpoint: "https://api.example.com", gameId: "game_demo", env: "prod" },
    transport: fakeTransport as never,
    tokenStore: createCocosTokenStore(storage),
    sleep: async () => {},
  });
  assert.equal(reopened.session.accessToken(), "access-1"); // cold-start restore
  assert.equal(reopened.lifecycle.current, LifecycleState.Uninitialized); // the state machine does not cross processes
});
