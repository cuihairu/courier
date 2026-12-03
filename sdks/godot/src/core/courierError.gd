# Contract error (error body code/message/retryable + traceId, errors.md Frozen v1).
# Branching recognizes only the wire code (errors.md: message is human-readable and mutable, must not be used for branching);
# unregistered codes are tolerated and fall through to the fallback branch (contract versioning.md: tolerate unknowns).
# GDScript has no exceptions: the error object is a Dictionary and getters only read fields (safe on absence).

class_name CourierApiError


# Build an error object: {wire, code, message, http, retryable, traceId, retryAfterMs}.
# code is the registered enum name (unregistered = "" -> caller falls through to the fallback); traceId/retryAfterMs default to placeholders.
static func make(wire: String, message: String, http_code: int, retryable: bool) -> Dictionary:
	return {
		"wire": wire,
		"code": CourierErrorCode.name_of(wire),
		"message": message,
		"http": http_code,
		"retryable": retryable,
		"traceId": "",
		"retryAfterMs": -1,
	}


static func wire(e: Dictionary) -> String:
	return str(e.get("wire", ""))


static func code(e: Dictionary) -> String:
	return str(e.get("code", ""))


static func http_code(e: Dictionary) -> int:
	return int(e.get("http", 0))


static func retryable(e: Dictionary) -> bool:
	return bool(e.get("retryable", false))


static func message(e: Dictionary) -> String:
	return str(e.get("message", ""))


static func trace_id(e: Dictionary) -> String:
	return str(e.get("traceId", ""))


static func retry_after_ms(e: Dictionary) -> int:
	return int(e.get("retryAfterMs", -1))


# Degradation signal check: 501 COMMON_CAPABILITY_DISABLED (capability not wired up; caller hides the entry point).
static func is_capability_disabled(e: Variant) -> bool:
	if typeof(e) != TYPE_DICTIONARY:
		return false
	return str((e as Dictionary).get("wire", "")) == "COMMON_CAPABILITY_DISABLED"
