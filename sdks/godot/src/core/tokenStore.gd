# Session token storage abstraction (isomorphic to unity ITokenStore / cocos TokenStore): integrators
# implement it per platform (Godot platform storage; plaintext global caching is forbidden). Empty dictionary = not authenticated.

class_name CourierTokenStore


func load() -> Dictionary:
	return {}


func save(_session: Dictionary) -> void:
	pass


func clear() -> void:
	pass


class MemoryTokenStore extends CourierTokenStore:
	## In-memory implementation (the default for tests and non-persistent scenarios; lost when the process ends).
	var session: Dictionary = {}

	func load() -> Dictionary:
		return session

	func save(s: Dictionary) -> void:
		session = s

	func clear() -> void:
		session = {}
