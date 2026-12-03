// Minimal runnable Courier miniprogram SDK example: wire-up -> login -> fetch announcements -> file a ticket.
//
// Run (zero dependencies, Node 24 runs TS directly):
//   1) Start the local gateway (the repo's gateway module, no external dependencies):
//      cd gateway && go build -o /tmp/courier-gateway ./cmd/gateway && /tmp/courier-gateway
//      listens on :8080 by default; override with COURIER_GATEWAY_ADDR=:18099
//   2) Run the example:
//      node examples/miniprogram/example.ts
//      COURIER_ENDPOINT=http://127.0.0.1:18099 node examples/miniprogram/example.ts
//
// There are only two integration points: config (gameId/env = the scope header) + Transport (default fetch, swap in a platform implementation);
// Node direct runs use the fetch default transport; in a project, swap Transport for the platform implementation and adjust the import path to your own package.
import { CourierClient } from "../../sdks/miniprogram/src/core/courierClient.ts";
import { FetchTransport } from "../../sdks/miniprogram/src/core/transport.ts";
import { CourierServices } from "../../sdks/miniprogram/src/service/courierServices.ts";

const endpoint = process.env.COURIER_ENDPOINT ?? "http://127.0.0.1:8080";

async function main(): Promise<void> {
  // 1) Wire-up: config is the scope (gameId/env); transport defaults to WHATWG fetch.
  const client = new CourierClient({
    config: { endpoint, gameId: "game_demo", env: "prod" },
    transport: new FetchTransport(),
  });
  client.init();
  const services = new CourierServices(client);

  // 2) Login: silent guest login (does not block entering the game).
  const session = await client.guestLoginAsync({ deviceId: "example-device-1" });
  console.log("login: type=" + session.account.type + " id=" + session.account.id);

  // 3) Fetch announcements: visible anonymously; an empty list is normal when the local gateway has no published data.
  const page = await services.announcements.listAsync(20);
  console.log("announcements: " + page.items.length);
  for (const item of page.items) {
    console.log("  [" + item.severity + "] " + item.title);
  }

  // 4) File a ticket: fetch the detail after submitting; the messages include the player's first message body.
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
