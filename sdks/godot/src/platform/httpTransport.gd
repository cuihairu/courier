# L3 platform transport (Godot HTTPClient): the platform implementation of the L2 Transport abstraction.
# HTTPClient is a poll-based incremental model (no Node dependency, runs headless): each poll advances one step,
# and frame_f yields between frames (defaults to the Engine main loop; injected in the --script test environment).
# Returns the TransportResult contract (see src/core/transport.gd): response header keys normalized to lowercase.

class_name CourierHTTPTransport
extends CourierTransport

const DEFAULT_TIMEOUT_MS := 15000

var frame_f: Callable = Callable()  # () -> void coroutine: yield one frame (test injection; defaults to the Engine main loop)
var timeout_ms: int = DEFAULT_TIMEOUT_MS


## Coroutine send; the caller must await.
func send(request: Dictionary) -> Dictionary:
	var u: Dictionary = _split_url(str(request.get("url", "")))
	if str(u["host"]) == "":
		return {"ok": false, "message": "courier: url 无效:" + str(request.get("url", ""))}
	var hc := HTTPClient.new()
	var err: int
	if bool(u["tls"]):
		err = hc.connect_to_host(str(u["host"]), int(u["port"]), TLSOptions.client())
	else:
		err = hc.connect_to_host(str(u["host"]), int(u["port"]))
	if err != OK:
		return {"ok": false, "message": "courier: connect 失败(%d)" % err}
	var deadline := Time.get_ticks_msec() + timeout_ms
	while hc.get_status() == HTTPClient.STATUS_RESOLVING or hc.get_status() == HTTPClient.STATUS_CONNECTING:
		if Time.get_ticks_msec() > deadline:
			return {"ok": false, "message": "courier: connect 超时"}
		await _frame()
		hc.poll()
	if hc.get_status() != HTTPClient.STATUS_CONNECTED:
		return {"ok": false, "message": "courier: 连接失败(status %d)" % hc.get_status()}

	var headers := PackedStringArray()
	var req_headers: Dictionary = request.get("headers", {})
	for k in req_headers:
		headers.append(str(k) + ": " + str(req_headers[k]))
	var body_str := str(request["jsonBody"]) if request.has("jsonBody") else ""
	err = hc.request(_method(str(request.get("method", "GET"))), str(u["path"]), headers, body_str)
	if err != OK:
		return {"ok": false, "message": "courier: request 失败(%d)" % err}

	var resp_body := PackedByteArray()
	var resp_headers := {}
	var expected := -1  # expected body length (Content-Length); -1 = headers not yet received
	deadline = Time.get_ticks_msec() + timeout_ms
	while true:
		hc.poll()
		var st := hc.get_status()
		# Response headers are readable only while the body is being received (the engine clears them afterwards), so they must be captured inside the loop.
		if resp_headers.is_empty() and hc.has_response():
			resp_headers = _response_headers(hc)
			var cl := str(resp_headers.get("content-length", ""))
			if cl.is_valid_int():
				expected = int(cl)
		if st == HTTPClient.STATUS_BODY:
			var chunk := hc.read_response_body_chunk()
			if chunk.size() > 0:
				resp_body.append_array(chunk)
		# Completeness is counted via Content-Length, not inferred from the terminal state: when the peer disconnects
		# right after sending, EOF can arrive in the same poll as the last byte, the state jumps straight to DISCONNECTED, and CONNECTED may never be observable.
		if expected >= 0 and resp_body.size() >= expected:
			break
		if st == HTTPClient.STATUS_CONNECTED and hc.has_response() and expected < 0:
			break  # no CL header and already fully received (e.g. a zero-body response): done once headers arrive
		if st == HTTPClient.STATUS_CONNECTION_ERROR:
			return {"ok": false, "message": "courier: 连接错误"}
		if st == HTTPClient.STATUS_DISCONNECTED:
			if expected < 0 and hc.has_response():
				break  # no CL: terminated by disconnect (close-delimited)
			return {"ok": false, "message": "courier: 连接错误"}
		if Time.get_ticks_msec() > deadline:
			return {"ok": false, "message": "courier: 响应超时"}
		await _frame()
	return {
		"ok": true,
		"status_code": hc.get_response_code(),
		"headers": resp_headers,
		"body": resp_body.get_string_from_utf8(),
	}


# Yield one frame (coroutine): an injected frame_f takes priority; otherwise the Engine main loop.
func _frame() -> void:
	if frame_f.is_valid():
		await frame_f.call()
		return
	var ml: Variant = Engine.get_main_loop()
	if ml is SceneTree:
		await (ml as SceneTree).process_frame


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


# Method name -> HTTPClient enum (unknowns tolerated and fall back to GET).
func _method(m: String) -> int:
	match m:
		"POST":
			return HTTPClient.METHOD_POST
		"PUT":
			return HTTPClient.METHOD_PUT
		"PATCH":
			return HTTPClient.METHOD_PATCH
		"DELETE":
			return HTTPClient.METHOD_DELETE
		_:
			return HTTPClient.METHOD_GET


# Response headers -> Dictionary (keys normalized to lowercase, contract transport.gd).
func _response_headers(hc: HTTPClient) -> Dictionary:
	var out := {}
	for line in hc.get_response_headers():
		var colon := line.find(":")
		if colon > 0:
			out[line.substr(0, colon).to_lower()] = line.substr(colon + 1).strip_edges()
	return out
