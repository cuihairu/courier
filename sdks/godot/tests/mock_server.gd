# Test harness: a raw HTTP/1.1 mock (a real TCPServer listener). Records the parsed requests
# (method/path/headers/body, header keys lowercased); replays responses in order (an "HTTP/-prefixed string is sent
# verbatim, a bare string is wrapped into a 200 JSON response). enqueue_stream queues an SSE stream response and
# holds the connection, pushes feeds it segment by segment, hangup() disconnects; non-stream mode drops right after the response.
# Framing: stream_chunked defaults to true -- Godot HTTPClient does not support a close-delimited body without Content-Length
# (once headers are collected it declares the response complete, never entering STATUS_BODY), so SSE must be chunked;
# a self-hosted gateway (Go net/http adds chunked automatically when Content-Length is absent) satisfies this by nature.
extends RefCounted

const SSE_HEAD := "HTTP/1.1 200 OK\r\nContent-Type: text/event-stream\r\nTransfer-Encoding: chunked\r\n\r\n"

var srv: TCPServer
var responses: Array = []
var seen: Array = []
var port: int = 0
var stream_chunked: bool = true
var held: StreamPeerTCP = null  # the current long-lived connection (held after the SSE response)
var pushes: Array = []  # raw text segments awaiting push to the long-lived connection (how the cross-chunk line-split case is built)
var close_requested: bool = false


func _init() -> void:
	srv = TCPServer.new()
	for p in range(18092, 18097):
		if srv.listen(p, "127.0.0.1") == OK:
			port = p
			break


func stop() -> void:
	srv.stop()


## Queue an SSE stream response; first is the initial batch of frame text (may be empty, sent in the same segment as the response headers).
func enqueue_stream(first: String = "") -> void:
	responses.append("__SSE__" + first)


func hangup() -> void:
	close_requested = true


func _chunk(text: String) -> PackedByteArray:
	var body := text.to_utf8_buffer()
	var out := PackedByteArray()
	out.append_array(("%x\r\n" % body.size()).to_utf8_buffer())
	out.append_array(body)
	out.append_array("\r\n".to_utf8_buffer())
	return out


func _wire(text: String) -> PackedByteArray:
	if stream_chunked:
		return _chunk(text)
	return text.to_utf8_buffer()


## Coroutine: pump one step. During the long-lived hold, flush backlog first and disconnect when asked;
## otherwise serve one request (reply after reading all headers + the Content-Length body). The caller awaits.
func pump(tree: SceneTree) -> void:
	if held != null:
		var pending := PackedByteArray()
		while not pushes.is_empty():
			pending.append_array(_wire(str(pushes.pop_front())))
		if pending.size() > 0:
			held.put_data(pending)
		if close_requested:
			if stream_chunked:
				held.put_data("0\r\n\r\n".to_utf8_buffer())  # the chunked terminator chunk
			held.disconnect_from_host()
			held = null
			close_requested = false
		await tree.process_frame
		return
	if not srv.is_connection_available():
		await tree.process_frame
		return
	var c := srv.take_connection()
	var raw := ""
	while not raw.contains("\r\n\r\n"):
		c.poll()
		var n := c.get_available_bytes()
		if n > 0:
			raw += c.get_utf8_string(n)
		else:
			await tree.process_frame
	var head_end := raw.find("\r\n\r\n") + 4
	var cl := _content_length(raw)
	while raw.length() - head_end < cl:
		c.poll()
		var n2 := c.get_available_bytes()
		if n2 > 0:
			raw += c.get_utf8_string(n2)
		else:
			await tree.process_frame
	seen.append(_parse_request(raw))
	var resp := "HTTP/1.1 500 Bad Script\r\nContent-Length: 0\r\n\r\n"
	var stream_first := ""
	var is_stream := false
	if not responses.is_empty():
		resp = str(responses.pop_front())
		if resp.begins_with("__SSE__"):
			is_stream = true
			stream_first = resp.substr(7)
		elif not resp.begins_with("HTTP/"):
			# A bare body was queued: wrap it into a 200 JSON response (the envelope JSON is pre-wrapped by the test case).
			resp = "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s" % [resp.length(), resp]
	if is_stream:
		var head := SSE_HEAD if stream_chunked else SSE_HEAD.replace("Transfer-Encoding: chunked\r\n", "")
		var wire := head.to_utf8_buffer()
		if stream_first != "":
			wire.append_array(_wire(stream_first))  # the first batch of frames is sent in the same segment as the headers
		c.put_data(wire)
		held = c  # an SSE long-lived connection: do not disconnect, later pumps push / hang up
	else:
		c.put_data(resp.to_utf8_buffer())
		c.disconnect_from_host()


func _content_length(raw: String) -> int:
	for line in raw.split("\r\n"):
		if line.to_lower().begins_with("content-length:"):
			return int(line.substr(15).strip_edges())
	return 0


func _parse_request(raw: String) -> Dictionary:
	var head := raw.substr(0, raw.find("\r\n\r\n"))
	var lines := head.split("\r\n")
	var parts := (lines[0] as String).split(" ")
	var headers := {}
	for i in range(1, lines.size()):
		var colon := (lines[i] as String).find(":")
		if colon > 0:
			headers[(lines[i] as String).substr(0, colon).to_lower()] = (lines[i] as String).substr(colon + 1).strip_edges()
	var body := raw.substr(raw.find("\r\n\r\n") + 4)
	return {"method": parts[0], "path": parts[1], "headers": headers, "body": body}
