# L3 platform stream transport (Godot HTTPClient): the long-lived SSE read surface for the contract
# messages.md GET /v1/messages/stream endpoint. The body is read incrementally by poll, a line buffer spans
# chunks into CourierSseParser, and complete frames are raised through on_event. Everything the client
# needs is built in: 501 -> capability_disabled (the caller falls back to pure polling), 401 -> unauthenticated, both terminal and never retried;
# disconnects reconnect with exponential backoff (from 1s, capped at 60s, Retry-After seconds taking priority); a connection that received
# events resets the backoff once it drops (a healthy connection is not a failed one); the stop callback is polled every round
# and stops cleanly as soon as it is true. Authorization is fetched per attempt via token_provider (contract: a new connection is validated against the current token).
# Hard framing constraint (measured): HTTPClient does not support a close-delimited body without Content-Length --
# it declares the response complete as soon as headers are collected, never enters STATUS_BODY, and the body data stays unreadable.
# An SSE stream response must therefore carry Transfer-Encoding: chunked; a self-hosted gateway (Go net/http adds chunked automatically when Content-Length is absent)
# satisfies this by nature, while dialing straight into another unframed SSE endpoint is unusable.

class_name CourierSseStream
extends RefCounted

const BACKOFF_BASE_MS := 1000
const BACKOFF_MAX_MS := 60000

var frame_f: Callable = Callable()  # () -> void coroutine: yield one frame (test injection via --script)
var sleep_f: Callable = Callable()  # (ms:int) -> void coroutine: backoff wait (defaults to the main-loop Timer)
var backoff_base_ms: int = BACKOFF_BASE_MS
var backoff_max_ms: int = BACKOFF_MAX_MS
var connect_timeout_ms: int = 15000


## Long-lived connection coroutine: runs until stop becomes true or a terminal state (501/401) ends it. The caller must await, or fire and forget.
## headers = the base headers (scope etc., excluding Authorization); on_event receives the parsed frames
## {type, data[, id]}; on_closed receives the terminal reason.
func stream(url: String, headers: Dictionary, token_provider: Callable, on_event: Callable, on_closed: Callable, stop: Callable) -> void:
	var attempt := 0
	while not bool(stop.call()):
		var r: Dictionary = await _read_once(url, headers, token_provider, on_event, stop)
		var reason := str(r.get("reason", ""))
		if reason == "stopped":
			return
		if reason == "capability_disabled" or reason == "unauthenticated":
			on_closed.call(reason)
			return
		if bool(r.get("healthy", false)):
			attempt = 0  # a healthy connection dropped: reset the backoff and reconnect immediately
		else:
			attempt += 1
		await _sleep(_backoff_ms(attempt, int(r.get("retry_after_ms", 0))))


# A single connection: connect -> validate the response code -> stream read. Returns {reason[, retry_after_ms][, healthy]}.
func _read_once(url: String, headers: Dictionary, token_provider: Callable, on_event: Callable, stop: Callable) -> Dictionary:
	var u: Dictionary = _split_url(url)
	if str(u["host"]) == "":
		return {"reason": "error", "message": "courier: url 无效:" + url}
	var hc := HTTPClient.new()
	var err: int
	if bool(u["tls"]):
		err = hc.connect_to_host(str(u["host"]), int(u["port"]), TLSOptions.client())
	else:
		err = hc.connect_to_host(str(u["host"]), int(u["port"]))
	if err != OK:
		return {"reason": "error"}
	var deadline := Time.get_ticks_msec() + connect_timeout_ms
	while hc.get_status() == HTTPClient.STATUS_RESOLVING or hc.get_status() == HTTPClient.STATUS_CONNECTING:
		if bool(stop.call()):
			return {"reason": "stopped"}
		if Time.get_ticks_msec() > deadline:
			return {"reason": "error"}
		await _frame()
		hc.poll()
	if hc.get_status() != HTTPClient.STATUS_CONNECTED:
		return {"reason": "error"}

	var hs := PackedStringArray()
	for k in headers:
		hs.append(str(k) + ": " + str(headers[k]))
	if token_provider.is_valid():
		var tok := str(token_provider.call())
		if tok != "":
			hs.append("Authorization: Bearer " + tok)
	err = hc.request(HTTPClient.METHOD_GET, str(u["path"]), hs, "")
	if err != OK:
		return {"reason": "error"}

	# Wait for response headers (judged via has_response -- the first poll after request may still report CONNECTED;
	# the engine clears the headers as soon as they are collected, so snapshot them here).
	deadline = Time.get_ticks_msec() + connect_timeout_ms
	var resp_headers := {}
	while true:
		hc.poll()
		var st := hc.get_status()
		if resp_headers.is_empty() and hc.has_response():
			resp_headers = _response_headers(hc)
		if not resp_headers.is_empty() and (st == HTTPClient.STATUS_CONNECTED or st == HTTPClient.STATUS_BODY):
			break
		if st == HTTPClient.STATUS_CONNECTION_ERROR or st == HTTPClient.STATUS_DISCONNECTED:
			return {"reason": "disconnected"}
		if Time.get_ticks_msec() > deadline:
			return {"reason": "error"}
		await _frame()

	var code := hc.get_response_code()
	if code == 501:
		return {"reason": "capability_disabled"}  # channel closed: the SDK falls back to pure polling, no retry
	if code == 401:
		return {"reason": "unauthenticated"}
	if code != 200:
		var ra := str(resp_headers.get("retry-after", ""))
		var r := {"reason": "error", "status_code": code}
		if ra.is_valid_int():
			r["retry_after_ms"] = int(ra) * 1000  # the Retry-After header takes priority (contract semantic rule 3)
		return r

	# Stream read: a line buffer (a line split across chunks stays buffered), an empty line settles the frame, comment lines are dropped by the parser itself.
	var parser := CourierSseParser.new()
	var buf := ""
	var healthy := false
	var saw_body := false
	while true:
		if bool(stop.call()):
			return {"reason": "stopped", "healthy": healthy}
		hc.poll()
		var st := hc.get_status()
		if st == HTTPClient.STATUS_BODY:
			saw_body = true
			var chunk := hc.read_response_body_chunk()
			if chunk.size() > 0:
				buf += chunk.get_string_from_utf8()
				while true:
					var nl := buf.find("\n")
					if nl < 0:
						break
					var evt: Variant = parser.feed_line(buf.substr(0, nl))
					buf = buf.substr(nl + 1)
					if evt != null:
						healthy = true
						on_event.call(evt)
			# A stream response with Content-Length fully received (rare): cut the stream and reconnect
			if hc.get_status() == HTTPClient.STATUS_CONNECTED:
				return {"reason": "disconnected", "healthy": healthy}
		elif st == HTTPClient.STATUS_CONNECTED:
			if saw_body:
				return {"reason": "disconnected", "healthy": healthy}
			# Otherwise headers are in but the body has not arrived: the long-connection quiet period, keep waiting
		elif st == HTTPClient.STATUS_CONNECTION_ERROR or st == HTTPClient.STATUS_DISCONNECTED:
			return {"reason": "disconnected", "healthy": healthy}
		await _frame()
	return {"reason": "disconnected", "healthy": healthy}


# Backoff: base * 2^(attempt-1), capped; Retry-After (ms) wins over the computed value.
func _backoff_ms(attempt: int, retry_after_ms: int) -> int:
	if retry_after_ms > 0:
		return retry_after_ms
	var d := backoff_base_ms
	for i in range(attempt - 1):
		d = mini(d * 2, backoff_max_ms)
		if d >= backoff_max_ms:
			break
	return clampi(d, backoff_base_ms, backoff_max_ms)


# Yield one frame (coroutine): an injected frame_f takes priority; otherwise the Engine main loop.
func _frame() -> void:
	if frame_f.is_valid():
		await frame_f.call()
		return
	var ml: Variant = Engine.get_main_loop()
	if ml is SceneTree:
		await (ml as SceneTree).process_frame


# Backoff wait (coroutine): an injected sleep_f takes priority; otherwise the main-loop Timer.
func _sleep(ms: int) -> void:
	if ms <= 0:
		return
	if sleep_f.is_valid():
		await sleep_f.call(ms)
		return
	var ml: Variant = Engine.get_main_loop()
	if ml is SceneTree:
		await (ml as SceneTree).create_timer(ms / 1000.0).timeout


# Split a url -> {host, port, path, tls} (default port follows the scheme).
func _split_url(url: String) -> Dictionary:
	var rest := url
	var tls := false
	if rest.begins_with("https://"):
		tls = true
		rest = rest.substr(8)
	elif rest.begins_with("http://"):
		rest = rest.substr(7)
	var slash := rest.find("/")
	var hostport := rest if slash < 0 else rest.substr(0, slash)
	var path := "/" if slash < 0 else rest.substr(slash)
	var host := hostport
	var port := 443 if tls else 80
	var colon := hostport.rfind(":")
	if colon > 0:
		host = hostport.substr(0, colon)
		var p := int(hostport.substr(colon + 1))
		if p > 0:
			port = p
	return {"host": host, "port": port, "path": path, "tls": tls}


# Response headers -> Dictionary (keys normalized to lowercase, contract transport.gd).
func _response_headers(hc: HTTPClient) -> Dictionary:
	var out := {}
	for line in hc.get_response_headers():
		var colon := line.find(":")
		if colon > 0:
			out[line.substr(0, colon).to_lower()] = line.substr(colon + 1).strip_edges()
	return out
