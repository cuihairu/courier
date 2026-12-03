# M2 push-channel frame parsing (contract messages.md: SSE text/event-stream).
# Pure logic, platform-agnostic: feed in the lines read from the stream, complete frames yield events.
# Heartbeat comments (: ping) are ignored; an unknown event type is emitted as-is -- the caller tolerates unknowns per contract.
# GDScript has no exceptions: feed_line returns Variant (an event {type, data[, id]} or null).

class_name CourierSseParser

var _data: PackedStringArray = PackedStringArray()
var _type: String = ""
var _id: String = ""
var _in_frame: bool = false


## Feed in one line (without the newline). Returns the event when a complete frame settles; null otherwise.
func feed_line(line: Variant = null) -> Variant:
	var l := "" if line == null else str(line)
	if l.is_empty():
		# Empty line = end of frame.
		if not _in_frame:
			return null  # an empty line with no content after a heartbeat / connection init (: connected)
		var evt := {"type": _type, "data": "\n".join(_data)}
		if _id != "":
			evt["id"] = _id
		_type = ""
		_id = ""
		_data = PackedStringArray()
		_in_frame = false
		# A pure-comment frame (heartbeat) yields no event: comment lines do not set inFrame.
		if str(evt["data"]).is_empty() and str(evt["type"]).is_empty():
			return null
		return evt
	if l.begins_with(":"):
		return null  # a comment frame (: ping / : connected) -- keep-alive semantics, no business payload
	_in_frame = true
	var colon := l.find(":")
	var field := l if colon < 0 else l.substr(0, colon)
	var value := "" if colon < 0 else l.substr(colon + 1)
	if value.begins_with(" "):
		value = value.substr(1)  # SSE spec: strip one single leading space after the colon
	match field:
		"event":
			_type = value
		"data":
			_data.append(value)
		"id":
			_id = value
		_:
			pass  # unknown fields tolerated (contract versioning.md)
	return null


## Reset (reused after a disconnect and reconnect).
func reset() -> void:
	_type = ""
	_id = ""
	_data = PackedStringArray()
	_in_frame = false
