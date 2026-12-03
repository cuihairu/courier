// Audit trail (F33) warden-side acceptance: key actions produce events, a nil sink produces nothing, S2S auth failures and
// invalid inputs leave no trail, plus the realname.md red line — events never carry name/ID-number plaintext or fingerprints.
// Sink-side (LogSink/HTTPSink) unit tests live in gateway/audit/audit_test.go.
package warden

import (
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/cuihairu/courier/gateway/audit"
)

// captureSink captures events for assertions.
type captureSink struct{ events []audit.AuditEvent }

func (s *captureSink) Record(e audit.AuditEvent) { s.events = append(s.events, e) }

func newWardenWithSink(clock func() time.Time, sink audit.AuditSink) *Warden {
	return New(Options{Clock: clock, RequireAuth: newAuthW, S2SToken: "s2s", AuditSink: sink})
}

// hitAll walks the four audited endpoints (verify uses a minor's ID to trigger the denied side of curfew/charge).
func hitAll(t *testing.T, w *Warden) {
	t.Helper()
	code, _ := post(t, w, "/v1/realname/verify", "tok", `{"name":"张敏","idNumber":"`+minorID+`"}`)
	if code != 200 {
		t.Fatalf("verify: %d", code)
	}
	if code, _ := get(t, w, "/v1/realname/curfew", "tok"); code != 200 {
		t.Fatalf("curfew: %d", code)
	}
	if code, _ := post(t, w, "/v1/realname/charge-check", "tok", `{"amountCents":100}`); code != 200 {
		t.Fatalf("charge-check: %d", code)
	}
	if code, _ := post(t, w, "/v1/realname/playtime-report", "s2s",
		`{"accountId":"acc_1","date":"2026-10-08","playMinutes":30,"chargeAmountCents":0}`); code != 200 {
		t.Fatalf("playtime-report: %d", code)
	}
}

func TestAudit_KeyActionsEmitted(t *testing.T) {
	sink := &captureSink{}
	w := newWardenWithSink(fixedClock(nowThursday), sink)
	hitAll(t, w)

	want := []struct{ action, outcome string }{
		{audit.AuditActionVerify, stateVerified},
		{audit.AuditActionCurfew, audit.AuditOutcomeDenied}, // minor @ Thursday 15:00 → not playable
		{audit.AuditActionChargeCheck, audit.AuditOutcomeAllowed},
		{audit.AuditActionPlaytimeReport, audit.AuditOutcomeOK},
	}
	if len(sink.events) != len(want) {
		t.Fatalf("事件数: %d, want %d (%v)", len(sink.events), len(want), sink.events)
	}
	for i, e := range sink.events {
		if e.Action != want[i].action || e.Outcome != want[i].outcome {
			t.Errorf("事件[%d] = %s/%s, want %s/%s", i, e.Action, e.Outcome, want[i].action, want[i].outcome)
		}
		if e.AccountID != "acc_1" {
			t.Errorf("事件[%d] 账号 = %q", i, e.AccountID)
		}
		if !e.At.Equal(nowThursday) {
			t.Errorf("事件[%d] At = %v, want Clock 口径 %v", i, e.At, nowThursday)
		}
		// TraceID is always non-empty (generated on the spot without middleware, 32-bit hex).
		if b, err := hex.DecodeString(e.TraceID); err != nil || len(b) != 16 {
			t.Errorf("事件[%d] TraceID = %q", i, e.TraceID)
		}
	}
}

func TestAudit_StatusIsPureRead_NoEvent(t *testing.T) {
	sink := &captureSink{}
	w := newWardenWithSink(fixedClock(nowThursday), sink)
	if code, _ := get(t, w, "/v1/realname/status", "tok"); code != 200 {
		t.Fatalf("status: %d", code)
	}
	if len(sink.events) != 0 {
		t.Fatalf("纯读不应留痕: %v", sink.events)
	}
}

func TestAudit_NilSink_NoPanicNoEvents(t *testing.T) {
	w := New(Options{Clock: fixedClock(nowThursday), RequireAuth: newAuthW, S2SToken: "s2s"})
	hitAll(t, w) // nil sink: no output and no panic
}

func TestAudit_AuthFailureAndInvalidInput_NoEvent(t *testing.T) {
	sink := &captureSink{}
	w := newWardenWithSink(fixedClock(nowThursday), sink)
	// Wrong S2S credential → 401, the action never happened, no trail.
	if code, _ := post(t, w, "/v1/realname/playtime-report", "wrong",
		`{"accountId":"acc_1","date":"2026-10-08","playMinutes":1}`); code != 401 {
		t.Fatalf("s2s 401: %d", code)
	}
	// Invalid input is stopped at the edge (400): structured error + trace already cover it; no audit event is produced.
	if code, _ := post(t, w, "/v1/realname/verify", "tok", `{"name":"","idNumber":"x"}`); code != 400 {
		t.Fatalf("verify 400: %d", code)
	}
	if code, _ := post(t, w, "/v1/realname/charge-check", "tok", `{"amountCents":-1}`); code != 400 {
		t.Fatalf("charge-check 400: %d", code)
	}
	if len(sink.events) != 0 {
		t.Fatalf("失败路径不应留痕: %v", sink.events)
	}
}

// Red line (realname.md): audit events carry only account-level metadata — name/ID-number plaintext and
// SHA-256 fingerprints must not appear in the event or its serialized shape.
func TestAudit_RedLine_NeverCarriesIdentityInput(t *testing.T) {
	sink := &captureSink{}
	w := newWardenWithSink(fixedClock(nowThursday), sink)
	if code, _ := post(t, w, "/v1/realname/verify", "tok",
		`{"name":"张敏","idNumber":"`+minorID+`"}`); code != 200 {
		t.Fatalf("verify: %d", code)
	}
	if len(sink.events) != 1 {
		t.Fatalf("事件数: %d", len(sink.events))
	}
	encoded, err := json.Marshal(sink.events[0])
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	shape := string(encoded)
	for _, banned := range []string{"张敏", minorID, "idNumber", "name", "fingerprint"} {
		if strings.Contains(shape, banned) {
			t.Errorf("事件携带违禁内容 %q: %s", banned, shape)
		}
	}
}

// A sink failure must not break the compliance action in reverse: verify still returns 200 when the sink errors.
func TestAudit_FailingSink_DoesNotBreakVerifyPath(t *testing.T) {
	w := New(Options{
		Clock: fixedClock(nowThursday), RequireAuth: newAuthW, S2SToken: "s2s",
		AuditSink: audit.HTTPSink{Endpoint: "http://127.0.0.1:1/x", Logger: log.New(io.Discard, "", 0)},
	})
	if code, _ := post(t, w, "/v1/realname/verify", "tok",
		`{"name":"张敏","idNumber":"`+minorID+`"}`); code != 200 {
		t.Fatalf("sink 失败不应影响 verify: %d", code)
	}
}
