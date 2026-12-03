# L3 platform lifecycle (Godot): foreground/background signals -> state machine events (layers.md L3 "lifecycle"),
# isomorphic to Unity ApplicationLifecycleMonitor / cocos LifecycleMonitor. Two drives are merged:
# engine notifications (NOTIFICATION_APPLICATION_PAUSED/RESUMED mobile foreground/background,
# FOCUS_OUT/IN desktop focus) + a per-frame visibility probe poll (injected via visibility_probe; when none is
# injected it defaults to visible and notifications win), all deduplicated idempotently through _set_visible --
# mobile and desktop signals often fire in pairs; only after dedup does a change reach the state machine.
# Verified and recorded: Godot 4.3 has no DisplayServer.screen_is_visible and SceneTree has no
# visibility_changed signal, so no signal is used. When a transition is rejected (e.g. Uninitialized cannot
# be suspended) the baseline visibility is not updated, and the next frame retries: a hidden startup whose
# state machine becomes ready later does not lose the suspension. Contract messages.md semantic rule 4:
# backgrounding may actively cut the stream to save power and resume reconnects, handed to the channel owner via the on_suspended / on_resumed callbacks (this class holds no channel).
class_name CourierLifecycleMonitor
extends Node

var lifecycle: CourierLifecycle = null  # injected by bind(); unbound is an all-around no-op
var on_suspended: Callable = Callable()  # () -> void background: the channel may cut the stream
var on_resumed: Callable = Callable()    # () -> void foreground: the channel may reconnect
var visibility_probe: Callable = Callable()  # () -> bool visibility probe (injecting it enables polling)

var _suspended: bool = false
var _last_visible: bool = true


func bind(machine: CourierLifecycle) -> void:
	lifecycle = machine


func _notification(what: int) -> void:
	match what:
		Node.NOTIFICATION_APPLICATION_PAUSED, Node.NOTIFICATION_APPLICATION_FOCUS_OUT:
			_set_visible(false)
		Node.NOTIFICATION_APPLICATION_RESUMED, Node.NOTIFICATION_APPLICATION_FOCUS_IN:
			_set_visible(true)


func _process(_delta: float) -> void:
	_set_visible(_visible())


func _visible() -> bool:
	if visibility_probe.is_valid():
		return bool(visibility_probe.call())
	return true  # no injected probe: engine notifications are authoritative, visibility is never guessed


func _set_visible(visible: bool) -> void:
	if visible == _last_visible:
		return
	var applied := _resume() if visible else _suspend()
	if applied:
		_last_visible = visible  # baseline not updated on rejection: retried next frame, the suspension is not lost


func _suspend() -> bool:
	if _suspended or lifecycle == null:
		return false
	if not lifecycle.try_fire(CourierLifecycle.SUSPENDED_TRIGGER):
		return false  # illegal transition: the state is untouched, no callback fired
	_suspended = true
	if on_suspended.is_valid():
		on_suspended.call()
	return true


func _resume() -> bool:
	if not _suspended or lifecycle == null:
		return false
	if not (lifecycle.try_fire(CourierLifecycle.RESUME_STARTED) and lifecycle.try_fire(CourierLifecycle.RESUME_COMPLETED)):
		return false
	_suspended = false
	if on_resumed.is_valid():
		on_resumed.call()
	return true
