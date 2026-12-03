// Minimal runnable Courier laybox SDK example: connect -> login -> read announcements -> open a ticket.
//
// Running it (zero dependencies, Node 24 runs TS directly):
//   1) start the local gateway (the repo gateway module, no external dependencies):
//      cd gateway && go build -o /tmp/courier-gateway ./cmd/gateway && /tmp/courier-gateway
//      it listens on :8080 by default, overridable via COURIER_GATEWAY_ADDR=:18099
//   2) run the example:
//      node examples/laybox/example.ts
//      COURIER_ENDPOINT=http://127.0.0.1:18099 node examples/laybox/example.ts
//
// There are only two integration points: config (gameId/env = the scope headers) + Transport
// (fetch default; under Node that applies; in a project, swap Transport for the platform implementation and point the import path at your own package).
import { CourierClient } from "../../sdks/laybox/src/core/courierClient.ts";
import { FetchTransport } from "../../sdks/laybox/src/core/transport.ts";
import { CourierServices } from "../../sdks/laybox/src/service/courierServices.ts";

const endpoint = process.env.COURIER_ENDPOINT ?? "http://127.0.0.1:8080";

async function main(): Promise<void> {
  // 1) Connect: config carries the scope (gameId/env); the transport is WHATWG fetch by default.
  const client = new CourierClient({
    config: { endpoint, gameId: "game_demo", env: "prod" },
    transport: new FetchTransport(),
  });
  client.init();
  const services = new CourierServices(client);

  // 2) Login: a silent guest login (never blocks entering the game).
  const session = await client.guestLoginAsync({ deviceId: "example-device-1" });
  console.log("login: type=" + session.account.type + " id=" + session.account.id);

  // 3) Read announcements: visible anonymously; an empty list is normal when the local gateway has no published data.
  const page = await services.announcements.listAsync(20);
  console.log("announcements: " + page.items.length);
  for (const item of page.items) {
    console.log("  [" + item.severity + "] " + item.title);
  }

  // 4) Open a ticket: after submitting, fetch the detail — its messages include the player's first body.
  const ticket = await services.support.createTicketAsync({
    title: "示例:闪退反馈",
    body: "启动即崩溃,登录账号 " + session.account.id,
  });
  console.log("ticket: id=" + ticket.id + " status=" + ticket.status);
  const detail = await services.support.getTicketAsync(ticket.id);
  console.log("detail: messages=" + detail.messages.length);
}

main().then(() => console.log("example: done")).catch((err) => {
  console.error("example failed: " + String(err));
  process.exit(1);
});
