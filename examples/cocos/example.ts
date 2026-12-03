// Minimal runnable example for the Courier Cocos Creator SDK: connect -> login -> receive announcements -> file a ticket.
//
// Running it (zero dependencies, Node 24 runs the TS directly):
//   1) start a local gateway (the repo's gateway module, no external dependencies):
//      cd gateway && go build -o /tmp/courier-gateway ./cmd/gateway && /tmp/courier-gateway
//      it listens on :8080 by default; override with COURIER_GATEWAY_ADDR=:18099
//   2) run the example:
//      node examples/cocos/example.ts
//      COURIER_ENDPOINT=http://127.0.0.1:18099 node examples/cocos/example.ts
//
// There are only two integration points: config (gameId/env = the scope header) + Transport (fetch as the default implementation);
// inside a Cocos project, swap the import paths for your package import paths and keep everything else as is.
import { CourierClient } from "../../sdks/cocos/src/core/courierClient.ts";
import { FetchTransport } from "../../sdks/cocos/src/core/transport.ts";
import { CourierServices } from "../../sdks/cocos/src/service/courierServices.ts";

const endpoint = process.env.COURIER_ENDPOINT ?? "http://127.0.0.1:8080";

async function main(): Promise<void> {
  // 1) Connect: config carries the scope (gameId/env); transport uses WHATWG fetch by default.
  const client = new CourierClient({
    config: { endpoint, gameId: "game_demo", env: "prod" },
    transport: new FetchTransport(),
  });
  client.init();
  const services = new CourierServices(client);

  // 2) Login: silent guest login (does not block entering the game).
  const session = await client.guestLoginAsync({ deviceId: "example-device-1" });
  console.log("login: type=" + session.account.type + " id=" + session.account.id);

  // 3) Receive announcements: visible anonymously; an empty list is normal when the local gateway has no published data.
  const page = await services.announcements.listAsync(20);
  console.log("announcements: " + page.items.length);
  for (const item of page.items) {
    console.log("  [" + item.severity + "] " + item.title);
  }

  // 4) File a ticket: fetch the detail after submitting; the messages include the player's first body.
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
