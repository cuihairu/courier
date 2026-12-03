// Diagnostics optional-package tests (acceptance for contract diagnostics.md Frozen v1; isomorphic to unity DiagnosticsTests):
// all four categories report nothing by default; enabling one category affects only that one; runtime disable zeroes immediately; wire schema (path stripped of query,
// metric registry, props keys kept verbatim, <=1KB validation); report failures are silent and never feed back into the game.
import assert from "node:assert/strict";
import { test } from "node:test";
import type { Transport, TransportRequest, TransportResponse } from "../src/core/transport.ts";
import {
  DiagnosticsCategories,
  type DiagnosticsCategory,
  type DiagnosticsOptions,
  type DiagnosticsResource,
  anyEnabled,
  newDiagnosticsOptions,
} from "../src/diagnostics/diagnosticsTypes.ts";
import { CrashReporter, TraceReporter } from "../src/diagnostics/httpReporters.ts";
import { DiagnosticsHub } from "../src/diagnostics/diagnosticsHub.ts";

// Minimal fake channel: completes synchronously and records every request; fallback can inject faults.
class FakeTransport implements Transport {
  requests: TransportRequest[] = [];
  fallback: ((req: TransportRequest) => TransportResponse) | null = null;

  async send(request: TransportRequest): Promise<TransportResponse> {
    this.requests.push(request);
    if (this.fallback != null) {
      return this.fallback(request);
    }
    return { statusCode: 200, headers: {}, body: "" };
  }
}

function resource(): DiagnosticsResource {
  return {
    gameId: "game_demo",
    env: "prod",
    platform: "ios",
    appVersion: "2.0.0",
    engineVersion: "2022.3",
    sessionId: "ses_1",
  };
}

function only(category: DiagnosticsCategory, endpoint: string | null = "https://diag.example.com/x"): DiagnosticsOptions {
  const o = newDiagnosticsOptions();
  o[category].enabled = true;
  o[category].endpoint = endpoint;
  return o;
}

const flush = (): Promise<void> => new Promise((resolve) => setTimeout(resolve, 0));

test("diagnostics:默认全关零上报;调遍四类一次发送都不发生", () => {
  const transport = new FakeTransport();
  const hub = DiagnosticsHub.create(newDiagnosticsOptions(), transport, resource());

  for (const category of DiagnosticsCategories) {
    assert.equal(hub.isEnabled(category), false); // all disabled by default
  }

  // Call all four category APIs: not a single send happens (acceptance: zero reporting by default).
  hub.crash.report("boom", "stack", null);
  hub.crash.breadcrumb("进入主城");
  hub.trace.span("op", 5, "/p");
  hub.performance.startup(100);
  hub.performance.jank(16);
  hub.performance.rtt(80);
  hub.analytics.track("evt", null);
  assert.equal(transport.requests.length, 0);
});

test("diagnostics:resource 全字段时 crash wire 携带 osVersion/deviceModel", () => {
  const transport = new FakeTransport();
  const hub = DiagnosticsHub.create(only("crash", "https://diag.example.com/crash"), transport,
    { ...resource(), osVersion: "iOS 18.0", deviceModel: "iPhone15,3" });

  hub.crash.report("boom", null, null);

  const body = JSON.parse(transport.requests[0].jsonBody ?? "{}") as Record<string, unknown>;
  assert.equal(body.osVersion, "iOS 18.0"); // collected optional fields go onto the wire
  assert.equal(body.deviceModel, "iPhone15,3");
  assert.equal("traceId" in body, false); // a null traceId stays off the wire
});

test("diagnostics:options/transport 为 null → Disabled 共享实例", () => {
  assert.equal(DiagnosticsHub.create(null, new FakeTransport(), null), DiagnosticsHub.Disabled);
});

test("diagnostics:只开开关没配端点 = 未配置(安全侧归零)", () => {
  const transport = new FakeTransport();
  const o = newDiagnosticsOptions();
  o.crash.enabled = true;
  const hub = DiagnosticsHub.create(o, transport, resource());

  assert.equal(hub.isEnabled("crash"), false);
  hub.crash.report("boom", "stack", null);
  assert.equal(transport.requests.length, 0);
});

test("diagnostics:只开 analytics,其余三类照调零上报;wire 形状", () => {
  const transport = new FakeTransport();
  const hub = DiagnosticsHub.create(only("analytics", "https://diag.example.com/events"), transport, resource());

  hub.analytics.track("level_complete", { level: 7 });
  // The other three categories are still called and report nothing (acceptance: enabling one category affects only that one).
  hub.crash.report("boom", "stack", null);
  hub.trace.span("op", 5, "/p");
  hub.performance.startup(100);

  assert.equal(transport.requests.length, 1);
  const req = transport.requests[0];
  assert.equal(req.method, "POST");
  assert.equal(req.url, "https://diag.example.com/events");
  assert.equal((req.headers as Record<string, string>)["Content-Type"], "application/json");
  const body = JSON.parse(req.jsonBody ?? "{}") as Record<string, unknown>;
  assert.equal(body.eventName, "level_complete");
  assert.equal(body.level, 7);
  assert.equal(body.sessionId, "ses_1");
});

test("diagnostics:crash breadcrumb 环形 20;报告随附并清空;未采集字段不入 wire", () => {
  const transport = new FakeTransport();
  const hub = DiagnosticsHub.create(only("crash", "https://diag.example.com/crash"), transport, resource());

  for (let i = 1; i <= 21; i++) {
    hub.crash.breadcrumb("b" + i); // ring of 20: b1 is evicted
  }
  hub.crash.report("boom", "NullRef at ...", "trace_9");

  const body = JSON.parse(transport.requests[0].jsonBody ?? "{}") as Record<string, unknown>;
  assert.equal(body.message, "boom");
  assert.equal(body.stack, "NullRef at ...");
  assert.equal(body.traceId, "trace_9");
  assert.equal(body.platform, "ios");
  assert.equal(body.appVersion, "2.0.0");
  const crumbs = body.breadcrumbs as string[];
  assert.equal(crumbs.length, 20);
  assert.equal(crumbs[0], "b2"); // b1 was evicted
  assert.equal(crumbs[19], "b21");
  assert.equal("osVersion" in body, false); // uncollected fields are not sent (contract: absent means unset)
  assert.equal("deviceModel" in body, false);

  // breadcrumbs are cleared once the report is sent: reporting again carries no crumbs.
  transport.requests.length = 0;
  hub.crash.report("again", "s", null);
  const body2 = JSON.parse(transport.requests[0].jsonBody ?? "{}") as Record<string, unknown>;
  assert.equal((body2.breadcrumbs as string[]).length, 0);
});

test("diagnostics:trace 只记 path 去 query(token 不进诊断);resource 固定集", () => {
  const transport = new FakeTransport();
  const hub = DiagnosticsHub.create(only("trace", "https://diag.example.com/trace"), transport, resource());

  hub.trace.span("support.ticket.create", 42, "/v1/support/tickets?token=secret");

  const body = JSON.parse(transport.requests[0].jsonBody ?? "{}") as Record<string, unknown>;
  assert.equal(body.path, "/v1/support/tickets"); // query stripped
  assert.equal(body.durationMs, 42);
  assert.equal(body.name, "support.ticket.create");
  const res = body.resource as Record<string, string>;
  assert.equal(res["service.name"], "courier.sdk");
  assert.equal(res["courier.game_id"], "game_demo");
  assert.equal(res["courier.env"], "prod");
  assert.equal(res["platform"], "ios");
  assert.equal(res["app.version"], "2.0.0");
});

test("diagnostics:performance 指标注册表;维度只有 platform + appVersion", () => {
  const transport = new FakeTransport();
  const hub = DiagnosticsHub.create(only("performance", "https://diag.example.com/metrics"), transport, resource());

  hub.performance.startup(1820);
  hub.performance.jank(33);
  hub.performance.rtt(95);

  assert.equal(transport.requests.length, 3);
  assert.equal(JSON.parse(transport.requests[0].jsonBody ?? "{}").metric, "startup_duration_ms");
  assert.equal(JSON.parse(transport.requests[1].jsonBody ?? "{}").metric, "frame_jank_ms");
  const body = JSON.parse(transport.requests[2].jsonBody ?? "{}") as Record<string, unknown>;
  assert.equal(body.metric, "network_rtt_ms");
  assert.equal(body.value, 95);
  const dims = body.dims as Record<string, string>;
  assert.equal(dims.platform, "ios"); // dimensions are only platform + appVersion
  assert.equal(dims.appVersion, "2.0.0");
  assert.equal(Object.keys(dims).length, 2);
});

test("diagnostics:analytics 校验是使用方错误(违例一次不发);边界合法原样键", () => {
  const transport = new FakeTransport();
  const hub = DiagnosticsHub.create(only("analytics"), transport, resource());

  assert.throws(() => hub.analytics.track(null as unknown as string, null)); // empty name
  assert.throws(() => hub.analytics.track("   ", null)); // empty after trim
  assert.throws(() => hub.analytics.track("e".repeat(65), null)); // over 64
  // a non-primitive props value / an empty key is a caller error
  assert.throws(() => hub.analytics.track("evt", { obj: { nested: 1 } as unknown as string }));
  assert.throws(() => hub.analytics.track("evt", { "": 1 }));
  // a single entry over 1KB is rejected (no silent truncation)
  assert.throws(() => hub.analytics.track("evt", { blob: "x".repeat(1100) }));
  assert.equal(transport.requests.length, 0); // the violating entry was never sent

  // legal boundary: a 64-char name + verbatim keys (no camelCase rewriting)
  hub.analytics.track("e".repeat(64), { Level_ID: 3, ratio: 0.5, ok: true });
  assert.equal(transport.requests.length, 1);
  const body = JSON.parse(transport.requests[0].jsonBody ?? "{}") as Record<string, unknown>;
  assert.equal(body.eventName, "e".repeat(64));
  assert.equal(body.Level_ID, 3);
  assert.equal(body.ratio, 0.5);
  assert.equal(body.ok, true);
});

test("diagnostics:上报失败(网络错/非 2xx)静默不反噬", async () => {
  const transport = new FakeTransport();
  transport.fallback = () => {
    throw new Error("net down"); // a network-level error
  };
  const hub = DiagnosticsHub.create(only("analytics"), transport, resource());
  hub.analytics.track("evt", null); // does not throw: diagnostics never feed back into the game
  await flush();

  const transport500 = new FakeTransport();
  transport500.fallback = () => ({ statusCode: 500, headers: {}, body: "" });
  const hub2 = DiagnosticsHub.create(only("crash"), transport500, resource());
  hub2.crash.report("boom", "s", null); // a non-2xx is likewise dropped silently
  await flush();
});

test("diagnostics:运行时关闭立即归零;crash 上下文随关闭清空", () => {
  const transport = new FakeTransport();
  const hub = DiagnosticsHub.create(only("analytics"), transport, resource());

  hub.analytics.track("evt", null);
  assert.equal(transport.requests.length, 1);

  hub.setEnabled("analytics", false);
  assert.equal(hub.isEnabled("analytics"), false);
  hub.analytics.track("evt", null);
  assert.equal(transport.requests.length, 1); // zero reports after disable (acceptance)

  // the crash context is cleared on disable: after re-enabling the report has no breadcrumbs.
  const crashHub = DiagnosticsHub.create(only("crash"), transport, resource());
  crashHub.crash.breadcrumb("ctx");
  crashHub.setEnabled("crash", false);
  crashHub.setEnabled("crash", true);
  crashHub.crash.report("boom", "s", null);
  const last = JSON.parse(transport.requests[transport.requests.length - 1].jsonBody ?? "{}") as Record<string, unknown>;
  assert.equal((last.breadcrumbs as string[]).length, 0);
});

test("diagnostics:运行时开启要求端点已配;没端点保持关", () => {
  const transport = new FakeTransport();
  const o = newDiagnosticsOptions();
  o.trace.endpoint = "https://diag.example.com/trace"; // endpoint configured but the switch left off
  const hub = DiagnosticsHub.create(o, transport, resource());
  assert.equal(hub.isEnabled("trace"), false);

  hub.setEnabled("trace", true); // endpoint configured -> can be enabled
  assert.equal(hub.isEnabled("trace"), true);
  hub.trace.span("op", 1, "/p");
  assert.equal(transport.requests.length, 1);

  hub.setEnabled("analytics", true); // no endpoint -> stays off
  assert.equal(hub.isEnabled("analytics"), false);
  hub.analytics.track("evt", null);
  assert.equal(transport.requests.length, 1);
});

test("anyEnabled:开启且配端点才建实例(全关/空端点 no-op)", () => {
  assert.equal(anyEnabled(newDiagnosticsOptions()), false);
  const half = newDiagnosticsOptions();
  half.crash.enabled = true;
  half.crash.endpoint = ""; // enabled but no endpoint: still a no-op
  assert.equal(anyEnabled(half), false);
  half.crash.endpoint = "https://diag.example.com/crash";
  assert.equal(anyEnabled(half), true);
});

test("reporter 空参守卫与 span 去 query", async () => {
  const transport = new FakeTransport();
  const crash = new CrashReporter(transport, resource(), "https://diag.example.com/crash");
  crash.breadcrumb(""); // empty text dropped
  crash.breadcrumb("进入主城");
  crash.report("boom", null, null);
  await flush();
  const payload = JSON.parse(transport.requests[0].jsonBody) as { breadcrumbs: string[] };
  assert.deepEqual(payload.breadcrumbs, ["进入主城"]); // the empty breadcrumb stays out of the report

  const trace = new TraceReporter(transport, resource(), "https://diag.example.com/trace");
  trace.span("", 5, "/x"); // empty name dropped
  await flush();
  assert.equal(transport.requests.length, 1); // not sent

  trace.span("db.query", 5, "/v1/x?a=1&b=2"); // only the path part is kept
  trace.span("boot", 30, ""); // an empty path kept as-is
  await flush();
  const spans = transport.requests.slice(1)
    .map((r) => JSON.parse(r.jsonBody) as { name: string; path: string });
  assert.deepEqual(spans.map((s) => s.name), ["db.query", "boot"]);
  assert.equal(spans[0].path, "/v1/x");
  assert.equal(spans[1].path, "");
});
