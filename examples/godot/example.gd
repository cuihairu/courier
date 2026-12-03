# Minimal runnable Courier Godot SDK example: integrate -> log in -> read announcements -> send a ticket.
#
# The SDK's pure-logic layer (core/service) has zero engine scene dependencies, so the full flow is testable
# headless; transport uses the platform piece CourierHTTPTransport (Godot HTTPClient), the same code shipped in games.
#
# Run (from the repo root):
#   1) Start a local gateway: cd gateway && go build -o /tmp/courier-gateway ./cmd/gateway
#      && /tmp/courier-gateway (defaults to :8080, overridable via COURIER_GATEWAY_ADDR)
#   2) godot --headless --path sdks/godot \
#        --script <repo absolute path>/examples/godot/example.gd
#      (--script relative paths resolve against res://, so the script must be an absolute path outside the project;
#       the endpoint defaults to http://127.0.0.1:8080, overridable via the COURIER_ENDPOINT environment variable.)
#
# Integration has exactly two seams: config (gameId/env = scope headers) + Transport/TokenStore adapters.
extends SceneTree


func _yield_frame() -> void:
	await process_frame  # HTTPClient is a poll-based incremental model; yield between frames (--script has no main loop)


func _init() -> void:
	var endpoint := OS.get_environment("COURIER_ENDPOINT")
	if endpoint == "":
		endpoint = "http://127.0.0.1:8080"

	# 1) Integrate: config is the scope (gameId/env) and transport is the platform piece; tokenStore defaults to in-memory
	#    storage, swap in FileTokenStore for real integration (architectural red line: no plaintext preference storage of tokens).
	var transport := CourierHTTPTransport.new()
	transport.frame_f = Callable(self, "_yield_frame")
	var client := CourierClient.new({
		"config": {"endpoint": endpoint, "gameId": "game_demo", "env": "prod"},
		"transport": transport,
	})
	var services := CourierServices.new(client)

	# Initialization: empty storage sends no requests, it only puts the lifecycle machine in Ready (the later login orchestration needs it).
	client.init()

	# 2) Log in: guest silent login (does not block entering the game).
	var login: Dictionary = await client.guest_login("example-device-1")
	if not bool(login.get("ok", false)):
		print("login failed: ", login.get("error", {}).get("wire", "?"))
		quit(1)
		return
	var account: Dictionary = login["data"].get("account", {})
	print("login: type=%s id=%s" % [account.get("type", ""), account.get("id", "")])

	# 3) Read announcements: visible anonymously; an empty list is normal when the local gateway has no published data.
	var page: Dictionary = await services.announcements.list(20)
	if not bool(page.get("ok", false)):
		print("announcements failed: ", page.get("error", {}).get("wire", "?"))
		quit(1)
		return
	var items: Array = page["data"].get("items", [])
	print("announcements: %d" % items.size())
	for item in items:
		print("  [%s] %s" % [item.get("severity", ""), item.get("title", "")])

	# 4) Send a ticket: after submitting, fetch the detail; the message includes the player's first body text.
	var ticket: Dictionary = await services.support.create_ticket({
		"title": "示例:闪退反馈",
		"body": "启动即崩溃,登录账号 %s" % account.get("id", ""),
	})
	if not bool(ticket.get("ok", false)):
		print("create ticket failed: ", ticket.get("error", {}).get("wire", "?"))
		quit(1)
		return
	print("ticket: id=%s status=%s" % [ticket["data"].get("id", ""), ticket["data"].get("status", "")])
	var detail: Dictionary = await services.support.get_ticket(ticket["data"]["id"])
	if not bool(detail.get("ok", false)):
		print("ticket detail failed: ", detail.get("error", {}).get("wire", "?"))
		quit(1)
		return
	print("detail: messages=%d" % detail["data"].get("messages", []).size())
	print("example: done")
	quit(0)
