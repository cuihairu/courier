# L2 Core: lifecycle state machine (architecture.md "SDK lifecycle state machine"; event-surface contract is
# events.md Frozen v1). The machine is platform-agnostic: platform differences (foreground/background, process
# signals) are injected as Triggers by the L3 Adapter (isomorphic to unity Lifecycle.cs / cocos lifecycle.ts).
#
#   Uninitialized → Initializing → Ready → Authenticating → Authenticated → PlayerReady
#                                    ▲                        │              │
#                                    │        ┌───────────────┘              │
#                                    │        ▼                              ▼
#                                    └── SignedOut                Suspended ⇄ Resuming

class_name CourierLifecycle


# --- States ---

const UNINITIALIZED := "Uninitialized"
const INITIALIZING := "Initializing"
const READY := "Ready"
const AUTHENTICATING := "Authenticating"
const AUTHENTICATED := "Authenticated"
const PLAYER_READY := "PlayerReady"
const SUSPENDED := "Suspended"
const RESUMING := "Resuming"
const SIGNED_OUT := "SignedOut"


# --- Triggers (the single entry point for platform signals and business actions) ---

const INIT_STARTED := "InitStarted"
const INIT_COMPLETED := "InitCompleted"
const AUTH_STARTED := "AuthStarted"
const AUTH_SUCCEEDED := "AuthSucceeded"
const AUTH_FAILED := "AuthFailed"
const ENTER_PLAYER_READY := "EnterPlayerReady"
const SIGNED_OUT_TRIGGER := "SignedOut"
const SUSPENDED_TRIGGER := "Suspended"
const RESUME_STARTED := "ResumeStarted"
const RESUME_COMPLETED := "ResumeCompleted"


const STATES: Array = [UNINITIALIZED, INITIALIZING, READY, AUTHENTICATING, AUTHENTICATED,
		PLAYER_READY, SUSPENDED, RESUMING, SIGNED_OUT]


# Legal transition table (the full table from the architecture.md state diagram; anything outside it is illegal).
const TRANSITIONS: Dictionary = {
	UNINITIALIZED + ">" + INIT_STARTED: INITIALIZING,
	INITIALIZING + ">" + INIT_COMPLETED: READY,
	READY + ">" + AUTH_STARTED: AUTHENTICATING,
	AUTHENTICATING + ">" + AUTH_SUCCEEDED: AUTHENTICATED,
	AUTHENTICATING + ">" + AUTH_FAILED: READY,
	AUTHENTICATED + ">" + ENTER_PLAYER_READY: PLAYER_READY,
	AUTHENTICATED + ">" + SIGNED_OUT_TRIGGER: SIGNED_OUT,
	AUTHENTICATED + ">" + SUSPENDED_TRIGGER: SUSPENDED,
	PLAYER_READY + ">" + SIGNED_OUT_TRIGGER: SIGNED_OUT,
	PLAYER_READY + ">" + SUSPENDED_TRIGGER: SUSPENDED,
	SUSPENDED + ">" + RESUME_STARTED: RESUMING,
	# Resuming -> ResumeCompleted returns to the stable pre-suspend state (special-cased outside the table via _pre_suspend).
	SIGNED_OUT + ">" + AUTH_STARTED: AUTHENTICATING,
}


# Contract lifecycle events (the five from events.md "lifecycle events";
# token_expired is emitted by SessionService when the automatic refresh begins).
const EVENT_INITIALIZED := "lifecycle.initialized"
const EVENT_SIGNED_OUT := "lifecycle.signed_out"
const EVENT_SUSPENDED := "lifecycle.suspended"
const EVENT_RESUMED := "lifecycle.resumed"
const EVENT_ACCOUNT_SWITCHED := "lifecycle.account_switched"
const EVENT_TOKEN_EXPIRED := "lifecycle.token_expired"


var state: String = UNINITIALIZED
var pre_suspend: String = UNINITIALIZED  # the stable state before Suspended
var last_account_id: String = ""  # account-switch detection (contract events.md account_switched)
var listeners: Array[Callable] = []


# Subscribe to contract lifecycle events; returns an unsubscribe Callable.
func on_event(listener: Callable) -> Callable:
	listeners.append(listener)
	return func(): listeners.erase(listener)


# Advance the state machine; returns the new state on success. An illegal transition pushes an error and returns "" (strict table).
func fire(trigger: String) -> String:
	if not try_fire(trigger):
		push_error("invalid lifecycle transition: %s --%s--> ?" % [state, trigger])
		return ""
	return state


# Non-throwing variant: an illegal transition returns false and leaves the state unchanged (used for Adapter platform-signal idempotency).
func try_fire(trigger: String) -> bool:
	if state == RESUMING and trigger == RESUME_COMPLETED:
		_transition(trigger, pre_suspend)
		return true
	if not TRANSITIONS.has(state + ">" + trigger):
		return false
	_transition(trigger, TRANSITIONS[state + ">" + trigger])
	return true


func _transition(trigger: String, target: String) -> void:
	if target == SUSPENDED:
		pre_suspend = state
	var from := state
	state = target
	var etype := _event_of(trigger)
	if etype != "":
		_emit_event({"type": etype, "from": from, "to": target})


# State-machine trigger -> contract event type mapping; non-contract triggers return "" (not emitted outward).
func _event_of(trigger: String) -> String:
	if trigger == INIT_COMPLETED:
		return EVENT_INITIALIZED  # Init completed, entering Ready
	if trigger == SIGNED_OUT_TRIGGER:
		return EVENT_SIGNED_OUT  # logout / kicked (unauthenticated)
	if trigger == SUSPENDED_TRIGGER:
		return EVENT_SUSPENDED  # backgrounded / network loss
	if trigger == RESUME_COMPLETED:
		return EVENT_RESUMED  # resumed, usable again
	return ""


# Account-switch detection: a new account differs from the last one -> account_switched (called by SessionService).
# The first login does not count as a switch; re-login with the same account does not either.
func report_account_id(account_id: String) -> bool:
	var switched := last_account_id != "" and account_id != "" and last_account_id != account_id
	if account_id != "":
		last_account_id = account_id
	if switched:
		_emit_event({"type": EVENT_ACCOUNT_SWITCHED, "from": state, "to": state})
	return switched


# access expired, the automatic refresh begins (called by SessionService); the state is unchanged.
func raise_token_expired() -> void:
	_emit_event({"type": EVENT_TOKEN_EXPIRED, "from": state, "to": state})


func _emit_event(event: Dictionary) -> void:
	# Iterate a copy: unsubscribing inside a listener does not affect this broadcast.
	for listener in listeners.duplicate():
		if listener.is_valid():
			listener.call(event)
