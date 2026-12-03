# Service-layer facade (isomorphic to unity/ts/ue CourierServices): takes the ApiClient from CourierClient and wires up the domain services.
# Dependency direction is service -> core; core is unaware of this layer.
# GDScript has no exceptions: every domain method is a coroutine (await), returning {ok:true, data} / {ok:true, data:null}
# (501 capability not wired, isomorphic to TS null / UE nullopt) / {ok:false, error} (typed).

class_name CourierServices

var announcements: CourierAnnouncementService
var support: CourierSupportService
var app: CourierAppService
var config: CourierAppConfigService
var branding: CourierBrandingService
var player: CourierPlayerService
var assistant: CourierAssistantService
var payments: CourierPaymentService
var realname: CourierRealNameService
var mail: CourierMailService
var cdk: CourierCdkService


func _init(client: CourierClient) -> void:
	announcements = CourierAnnouncementService.new(
			client.api, str(client.config.get("language", "")))
	support = CourierSupportService.new(client.api)
	app = CourierAppService.new(client.api)
	config = CourierAppConfigService.new(client.api)
	branding = CourierBrandingService.new(client.api)
	player = CourierPlayerService.new(client.api)
	assistant = CourierAssistantService.new(client.api)
	payments = CourierPaymentService.new(client.api)
	realname = CourierRealNameService.new(client.api)
	mail = CourierMailService.new(client.api)
	cdk = CourierCdkService.new(client.api)
