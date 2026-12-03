# M3/M4/M5 service-domain unit tests (isomorphic to cocos service2.test.ts): the wire shapes of app/config/branding/player/
# assistant/payment/realname (including consent v1.1), 501 degradation semantics (data:null),
# typed errors, cache criteria. Run (from the repo root):
#   godot --headless --path sdks/godot --script tests/test_service2.gd
extends SceneTree

var failed: int = 0
# GDScript semantics: Callable weak-reference target (if the client is reclaimed, token_provider goes dead and the
# Bearer pre-check fails). The test-case frame keeps the current client alive through this (isomorphic to an integrator holding a CourierClient).
var _client: CourierClient


class FakeTransport extends CourierTransport:
	# Scripted fake transport: records requests, replays responses from a queue; each send yields one frame.
	var tree: SceneTree
	var requests: Array = []
	var queue: Array = []


	func _init(t: SceneTree) -> void:
		tree = t


	func enqueue(status_code: int, body: String) -> void:
		queue.append({"status_code": status_code, "body": body})


	func send(request: Dictionary) -> Dictionary:
		await tree.process_frame
		requests.append(request)
		if queue.is_empty():
			return {"ok": false, "message": "脚本耗尽:" + str(request.get("method", "")) + " " + str(request.get("url", ""))}
		var item: Dictionary = queue.pop_front()
		return {"ok": true, "status_code": int(item["status_code"]), "headers": {}, "body": str(item["body"])}


func check(cond: bool, msg: String) -> void:
	if not cond:
		print("FAIL: " + msg)
		failed += 1


func session_json() -> String:
	return '{"account":{"id":"acc_1","type":"GUEST","status":"ACTIVE","createdAt":"t"},"accessToken":"access-1","accessExpiresAt":"t","refreshToken":"refresh-1","refreshExpiresAt":"t","deviceId":"device-1"}'


func success(raw: String) -> String:
	return '{"data":' + raw + "}"


func disabled_body() -> String:
	return '{"error":{"code":"COMMON_CAPABILITY_DISABLED","message":"not configured","retryable":false}}'


func err_code(r: Dictionary) -> String:
	return str(r.get("error", {}).get("code", ""))


func sent_body(req: Dictionary) -> Variant:
	return JSON.parse_string(str(req.get("jsonBody", "")))


func new_services(transport: FakeTransport) -> CourierServices:
	var options := {
		"config": {"endpoint": "https://api.example.com", "gameId": "game_demo", "env": "prod"},
		"transport": transport,
	}
	_client = CourierClient.new(options)
	transport.enqueue(200, success(session_json()))
	await _client.identity.guest("device-1")
	return CourierServices.new(_client)


# ---- App domain (anonymous allowed, 501 -> data:null) ----

func t_app_anonymous_501() -> void:
	var transport := FakeTransport.new(self)
	var svc := await new_services(transport)

	transport.enqueue(200, success('{"latestVersion":"1.2.0","minVersion":"1.0.0","updateUrl":"https://dl","forceUpdate":false}'))
	var version: Dictionary = await svc.app.check_update("1.1.0", "android")

	check(not transport.requests[1]["headers"].has("Authorization"), "app 域应匿名(无 Bearer)")
	check(str(transport.requests[1]["url"]) == "https://api.example.com/v1/app/version?appVersion=1.1.0&platform=android",
			"版本检查 URL 不符:" + str(transport.requests[1]["url"]))
	check(bool(version["data"]["forceUpdate"]) == false, "forceUpdate 应解析")

	transport.enqueue(501, disabled_body())
	transport.enqueue(501, disabled_body())  # one per endpoint (non-retryable, a single attempt)
	var m: Dictionary = await svc.app.check_maintenance()
	var e: Dictionary = await svc.app.get_environment()
	check(bool(m.get("ok", true)) and m["data"] == null, "维护查询 501 应 data:null")
	check(bool(e.get("ok", true)) and e["data"] == null, "环境回显 501 应 data:null")


func t_app_maintenance_typed() -> void:
	var transport := FakeTransport.new(self)
	var svc := await new_services(transport)
	transport.enqueue(503, '{"error":{"code":"APP_MAINTENANCE","message":"维护中","retryable":false}}')

	var r: Dictionary = await svc.app.check_maintenance()
	check(err_code(r) == "AppMaintenance", "维护中应照常 typed(APP_MAINTENANCE,实得 %s)" % err_code(r))
	check(int(r.get("error", {}).get("http", 0)) == 503, "http 应 503")


# ---- Config domain (caching + refetch criteria + 501 -> empty result) ----

func t_config_cache() -> void:
	var transport := FakeTransport.new(self)
	var svc := await new_services(transport)

	check(svc.config.needs_refetch(7), "从未拉到应一律重拉")
	transport.enqueue(200, success('{"configVersion":7,"items":{"shop_banner":"https://cdn/x.png","limit":3}}'))
	var snapshot: Dictionary = await svc.config.fetch("android", "1.1.0")

	check(str(transport.requests[1]["url"]) == "https://api.example.com/v1/app/config?platform=android&appVersion=1.1.0",
			"配置 URL 不符:" + str(transport.requests[1]["url"]))
	check(int(snapshot["data"]["configVersion"]) == 7, "configVersion 应解析")
	check(int(svc.config.cached_config["configVersion"]) == 7, "快照应入缓存")
	check(str(svc.config.get_value("shop_banner")) == "https://cdn/x.png", "取值应命中")
	check(int(svc.config.get_value("limit")) == 3, "数值取值应命中(JSON 浮点收窄)")
	check(svc.config.get_value("missing") == null, "键缺失应为 null")

	check(not svc.config.needs_refetch(7), "相同 version 应忽略")
	check(svc.config.needs_refetch(8), "不同 version 应重拉")

	transport.enqueue(501, disabled_body())
	var empty: Dictionary = await svc.config.fetch()
	check(empty["data"] == {"configVersion": 0, "items": {}}, "501 应 v0 空 items(不进报错路径)")
	check(int(svc.config.cached_config["configVersion"]) == 7, "失败应沿用缓存")


# ---- Branding domain (anonymous, 501 -> data:null, version criterion) ----

func t_branding() -> void:
	var transport := FakeTransport.new(self)
	var svc := await new_services(transport)

	check(svc.branding.needs_refetch(3), "从未拉到应一律重拉")
	transport.enqueue(200, success('{"version":3,"companyName":"Demo","primaryColor":"#00FF00"}'))
	var r: Dictionary = await svc.branding.fetch()

	check(not transport.requests[1]["headers"].has("Authorization"), "branding 应匿名")
	check(int(r["data"]["version"]) == 3, "version 应解析")
	check(str(r["data"]["companyName"]) == "Demo", "业务字段应透传(SDK 零解释)")
	check(not svc.branding.needs_refetch(3), "相同 version 应忽略")
	check(svc.branding.needs_refetch(4), "不同 version 应重拉")

	transport.enqueue(501, disabled_body())
	var off: Dictionary = await svc.branding.fetch()
	check(bool(off.get("ok", true)) and off["data"] == null, "501 应 data:null(UI 全默认)")


# ---- Player domain ----

func t_player() -> void:
	var transport := FakeTransport.new(self)
	var svc := await new_services(transport)
	transport.enqueue(200, success('{"displayName":"Player","createdAt":"t1","updatedAt":"t1"}'))

	var profile: Dictionary = await svc.player.get_profile()
	check(str(profile["data"]["displayName"]) == "Player", "档案应解析(懒建)")
	check(not profile["data"].has("avatarUrl"), "可选字段缺省即缺键")

	transport.enqueue(200, success('{"displayName":"新名字","avatarUrl":"https://cdn/a.png","createdAt":"t1","updatedAt":"t2"}'))
	var updated: Dictionary = await svc.player.update_profile("新名字", "https://cdn/a.png")
	check(sent_body(transport.requests[2]) == {"displayName": "新名字", "avatarUrl": "https://cdn/a.png"},
			"PATCH body 不符")
	check(str(updated["data"]["displayName"]) == "新名字", "以响应体为准刷新 UI")

	transport.enqueue(501, disabled_body())
	var off: Dictionary = await svc.player.list_characters()
	check(bool(off.get("ok", true)) and off["data"] == null, "501 应 data:null(隐藏档案 UI)")


# ---- Assistant domain ----

func t_assistant() -> void:
	var transport := FakeTransport.new(self)
	var svc := await new_services(transport)

	transport.enqueue(200, success('{"matched":true,"answer":{"id":"faq_1","question":"怎么找回账号","answer":"点忘记密码","keywords":["找回"]},"suggestTransfer":false}'))
	var hit: Dictionary = await svc.assistant.query("账号怎么找回")

	check(str(transport.requests[1]["url"]) == "https://api.example.com/v1/assistant/query", "查询 URL 不符")
	check(sent_body(transport.requests[1]) == {"text": "账号怎么找回"}, "查询 body 应只含 text")
	check(bool(hit["data"]["matched"]), "命中应 matched")
	check(str(hit["data"]["answer"]["question"]) == "怎么找回账号", "命中原样快照")

	transport.enqueue(200, success('{"matched":false,"suggestTransfer":true}'))
	var miss: Dictionary = await svc.assistant.query("如何下载游戏")
	check(not bool(miss["data"]["matched"]), "未命中非错误")
	check(bool(miss["data"]["suggestTransfer"]), "未命中应建议转人工")
	check(not miss["data"].has("answer"), "未命中 answer 缺省")

	transport.enqueue(501, disabled_body())
	var off: Dictionary = await svc.assistant.query("q")
	check(bool(off.get("ok", true)) and off["data"] == null, "501 应 data:null(隐藏入口)")


# ---- Payment domain ----

func t_payment_flow() -> void:
	var transport := FakeTransport.new(self)
	var svc := await new_services(transport)

	transport.enqueue(200, success('{"items":[{"id":"sku_gem_60","productId":"com.demo.gem60","form":"DIRECT_PURCHASE","amountCents":600,"currency":"CNY"}],"nextCursor":""}'))
	var skus: Dictionary = await svc.payments.get_skus()
	check(int(skus["data"]["items"][0]["amountCents"]) == 600, "SKU 价格应解析")

	transport.enqueue(200, success('{"id":"order_1","status":"CREATED","skuId":"sku_gem_60","productId":"com.demo.gem60","form":"DIRECT_PURCHASE","amountCents":600,"currency":"CNY","payToken":"sbox_abc","createdAt":"t","updatedAt":"t"}'))
	var created: Dictionary = await svc.payments.create_order("sku_gem_60")

	check(str(transport.requests[2]["url"]) == "https://api.example.com/v1/payments/orders", "下单 URL 不符")
	check(sent_body(transport.requests[2]) == {"skuId": "sku_gem_60"}, "下单只发 skuId(服务端定价红线)")
	check(str(created["data"]["status"]) == "CREATED", "订单应 CREATED")
	check(str(created["data"]["payToken"]) == "sbox_abc", "payToken 仅下单响应出现")

	transport.enqueue(200, success('{"id":"order_1","status":"DELIVERED","skuId":"sku_gem_60","amountCents":600,"currency":"CNY","createdAt":"t","updatedAt":"t2","paidAt":"t1","deliveredAt":"t2"}'))
	var detail: Dictionary = await svc.payments.get_order("order_1")
	check(str(detail["data"]["status"]) == "DELIVERED", "轮询详情应 DELIVERED")
	check(not detail["data"].has("payToken"), "详情不下发 payToken")


func t_payment_typed() -> void:
	var transport := FakeTransport.new(self)
	var svc := await new_services(transport)
	transport.enqueue(404, '{"error":{"code":"PAYMENT_ORDER_NOT_FOUND","message":"订单不存在","retryable":false}}')

	var r: Dictionary = await svc.payments.get_order("order_other")
	check(err_code(r) == "PaymentOrderNotFound", "他人订单应 typed 不泄露存在性(实得 %s)" % err_code(r))
	check(transport.requests.size() == 2, "404 不重试(实际 %d)" % transport.requests.size())

	transport.enqueue(501, disabled_body())
	var off: Dictionary = await svc.payments.get_skus()
	check(bool(off.get("ok", true)) and off["data"] == null, "501 应 data:null(隐藏商城)")


# ---- RealName domain ----

func t_realname() -> void:
	var transport := FakeTransport.new(self)
	var svc := await new_services(transport)

	transport.enqueue(200, success('{"state":"VERIFIED","isMinor":true,"verifiedAt":"t"}'))
	var status_r: Dictionary = await svc.realname.submit("张三", "110101199001011234")

	check(str(transport.requests[1]["url"]) == "https://api.example.com/v1/realname/verify", "核验 URL 不符")
	check(sent_body(transport.requests[1]) == {"name": "张三", "idNumber": "110101199001011234"},
			"核验 body 不符(字段只在传输链)")
	check(str(status_r["data"]["state"]) == "VERIFIED", "核验状态应解析")

	transport.enqueue(200, success('{"playable":false,"nextWindowAt":"t2"}'))
	var curfew_r: Dictionary = await svc.realname.curfew()
	check(not bool(curfew_r["data"]["playable"]), "可玩时段应解析")
	check(str(curfew_r["data"]["nextWindowAt"]) == "t2", "下一窗口应解析")

	transport.enqueue(200, success('{"allowed":true,"singleLimitCents":10000,"monthlyLimitCents":100000,"monthlyUsedCents":600}'))
	var charge_r: Dictionary = await svc.realname.charge_check(600)
	var charge_body: Variant = sent_body(transport.requests[3])
	check(charge_body != null and int(charge_body["amountCents"]) == 600, "充值校验 body 应只含 amountCents")
	check(bool(charge_r["data"]["allowed"]), "额度校验应解析")

	transport.enqueue(501, disabled_body())
	var off: Dictionary = await svc.realname.status()
	check(bool(off.get("ok", true)) and off["data"] == null, "501 应 data:null(隐藏实名 UI)")


# ---- RealName.Consent domain (v1.1, F31) ----

func t_realname_consent() -> void:
	var transport := FakeTransport.new(self)
	var svc := await new_services(transport)

	# Declaration is the verdict: the response data is the consent state (the six states are sent down verbatim, the SDK does not infer).
	transport.enqueue(200, success('{"state":"PENDING_PARENT","declaredAt":"t1"}'))
	var declared: Dictionary = await svc.realname.consent.declare_age("2015-06-20")

	check(str(transport.requests[1]["method"]) == "POST", "申报应为 POST")
	check(str(transport.requests[1]["url"]) == "https://api.example.com/v1/realname/consent/declare-age",
			"申报 URL 不符:" + str(transport.requests[1]["url"]))
	check(sent_body(transport.requests[1]) == {"birthDate": "2015-06-20"},
			"申报 body 不符(出生日期只在传输链)")
	check(str(declared["data"]["state"]) == "PENDING_PARENT", "申报即判定应解析")
	check(str(declared["data"]["declaredAt"]) == "t1", "申报时间应透传")

	transport.enqueue(200, success('{"state":"GRANTED","declaredAt":"t1","grantedAt":"t2"}'))
	var status_r: Dictionary = await svc.realname.consent.status()
	check(str(transport.requests[2]["url"]) == "https://api.example.com/v1/realname/consent/status",
			"状态 URL 不符:" + str(transport.requests[2]["url"]))
	check(str(status_r["data"]["state"]) == "GRANTED", "同意状态应解析")
	check(str(status_r["data"]["grantedAt"]) == "t2", "grantedAt 应透传")
	check(not status_r["data"].has("revokedAt") and not status_r["data"].has("requestExpiresAt"),
			"非对应态字段缺省即缺键")

	# VPC request: empty body; the receipt carries requestId + requestExpiresAt (idempotent while PENDING_PARENT).
	transport.enqueue(200, success('{"requestId":"req_1","requestExpiresAt":"exp"}'))
	var vpc: Dictionary = await svc.realname.consent.request_parent_consent()
	check(str(transport.requests[3]["url"]) == "https://api.example.com/v1/realname/consent/parent-consent/request",
			"VPC URL 不符:" + str(transport.requests[3]["url"]))
	check(sent_body(transport.requests[3]) == {}, "VPC 请求应空体")
	check(str(vpc["data"]["requestId"]) == "req_1", "requestId 应回传")
	check(str(vpc["data"]["requestExpiresAt"]) == "exp", "到期点应回传")

	# 501 -> data:null (hides the age-gate UI, never enters the error path).
	transport.enqueue(501, disabled_body())
	var consent_off: Dictionary = await svc.realname.consent.status()
	check(bool(consent_off.get("ok", true)) and consent_off["data"] == null,
			"501 应 data:null(隐藏年龄门 UI)")

	# Non-degradation errors are still typed (never swallowed, same as the realname domain v1).
	transport.enqueue(400, '{"error":{"code":"COMMON_INVALID_ARGUMENT","message":"bad birthDate","retryable":false}}')
	var bad: Dictionary = await svc.realname.consent.declare_age("bad")
	check(not bool(bad.get("ok", true)) and err_code(bad) == "CommonInvalidArgument",
			"非降级错误应照常 typed(实得 %s)" % err_code(bad))
	check(int(bad.get("error", {}).get("http", 0)) == 400, "http 应 400")


# ---- Mail domain (F62, contract mail.md Frozen v1): list/detail/claim attachment + 501 degradation ----

func t_mail() -> void:
	var transport := FakeTransport.new(self)
	var svc := await new_services(transport)

	# List (personal + broadcast, newest first).
	transport.enqueue(200, success('{"items":[{"id":"mail_1","title":"t","body":"b"}],"nextCursor":null}'))
	var page: Dictionary = await svc.mail.list(20)
	check(str(transport.requests[1]["method"]) == "GET", "列表应 GET")
	check(str(transport.requests[1]["url"]) == "https://api.example.com/v1/mail?limit=20",
			"列表 URL 不符:" + str(transport.requests[1]["url"]))
	check(bool(page["data"]["items"][0]["id"] == "mail_1"), "列表项应解析")

	# Detail (via get_mail; the native Object.get must never be shadowed).
	transport.enqueue(200, success('{"id":"mail_1","title":"t","body":"b"}'))
	var detail: Dictionary = await svc.mail.get_mail("mail_1")
	check(str(transport.requests[2]["url"]) == "https://api.example.com/v1/mail/mail_1",
			"详情 URL 不符:" + str(transport.requests[2]["url"]))
	check(bool(detail.get("ok", true)) and str(detail["data"]["id"]) == "mail_1",
			"详情应解析")

	# Claim attachment (idempotent).
	transport.enqueue(200, success('{"id":"mail_1","title":"t","body":"b","claimed":true}'))
	var claimed: Dictionary = await svc.mail.claim("mail_1")
	check(str(transport.requests[3]["method"]) == "POST", "领取应 POST")
	check(str(transport.requests[3]["url"]) == "https://api.example.com/v1/mail/mail_1/claim",
			"领取 URL 不符:" + str(transport.requests[3]["url"]))
	check(bool(claimed["data"]["claimed"]) == true, "领取应回传")

	# 501 -> data:null (capability not wired, hides the mail entry).
	transport.enqueue(501, disabled_body())
	var off: Dictionary = await svc.mail.list(20)
	check(bool(off.get("ok", true)) and off["data"] == null, "邮件 501 应 data:null")


func _init() -> void:
	await t_app_anonymous_501()
	await t_app_maintenance_typed()
	await t_config_cache()
	await t_branding()
	await t_player()
	await t_assistant()
	await t_payment_flow()
	await t_payment_typed()
	await t_realname()
	await t_realname_consent()
	await t_mail()
	print("godot service2 tests: %s (%d failed)" % ["all green" if failed == 0 else "FAILED", failed])
	quit(1 if failed > 0 else 0)
