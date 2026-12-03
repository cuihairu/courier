# M2 announcements-domain client (contract announcement.md: the player-side read-only projection).
# list/detail go through ApiClient (scope headers, Bearer, envelope, retries all owned by L2).
# GDScript has no exceptions: returns {ok:true, data} or {ok:false, error} (typed, coroutine must be awaited).

class_name CourierAnnouncementService

const PREFIX := "/v1/announcements"

var api: CourierApiClient
var default_language: String


func _init(a: CourierApiClient, language: String = "") -> void:
	api = a
	default_language = language


## List visible announcements (paginated; limit defaults to 20, max 100, cursor returns nextCursor).
## query is the v1.1 targeting parameters: {platform, appVersion, region, language}, absent keys are not filtered;
## an announcement filtered out of detail -> typed ANNOUNCEMENT_NOT_FOUND.
func list(limit: int, cursor: String = "", query: Dictionary = {}) -> Dictionary:
	var path := PREFIX + "?limit=" + str(limit)
	if cursor != "":
		path += "&cursor=" + cursor.uri_encode()
	for key in ["platform", "appVersion", "region", "language"]:
		var value: String = str(query.get(key, ""))
		if value != "":
			path += "&%s=%s" % [key, value.uri_encode()]
	# F76 multilingual content: the configured locale auto-attaches language (list only); an explicit query.language
	# overrides it, a default of none attaches nothing (consistent with v1 behavior). Row-level language metadata does not participate in matching.
	if str(query.get("language", "")) == "" and default_language != "":
		path += "&language=" + default_language.uri_encode()
	return await api.request("GET", path, null, true)


## Announcement detail; not visible / nonexistent -> typed ANNOUNCEMENT_NOT_FOUND (404, not retried).
func get_announcement(announcement_id: String) -> Dictionary:
	return await api.request("GET", PREFIX + "/" + announcement_id.uri_encode(), null, true)
