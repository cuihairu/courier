// Audit trail (F33) wardenalt-side acceptance: trails in the same shape as warden (sharing the gateway/audit seam) —
// key actions produce events, a nil sink produces nothing, S2S auth failures and invalid inputs leave no trail, the red line (events
// never carry name/ID-number plaintext or fingerprints), and a sink failure does not break the compliance action in reverse.
// Isomorphic to warden/audit_test.go: identical event surfaces across both implementations are one of the behavioral faces of "same contract, swappable".
package wardenalt

import (
	"encoding/json"
	"io"
	"log"
	"strings"
	"testing"

	"github.com/cuihairu/courier/gateway/audit"
)

// captureSink captures events for assertions.
type captureSink struct{ events []audit.AuditEvent }

func (s *captureSink) Record(e audit.AuditEvent) { s.events = append(s.events, e) }

func newProviderWithSink(sink audit.AuditSink) *Provider {
	return New(Options{Clock: fixedClock(nowThursday), RequireAuth: newAuth,
		Cloud: scriptedVerdicts(), S2SToken: "s2s-secret", AuditSink: sink})
}

// hitAll walks the four audited endpoints (verify uses a minor's ID to trigger the denied side of curfew/charge).
func hitAll(t *testing.T, p *Provider) {
	t.Helper()
	code, _ := post(t, p, "/v1/realname/verify", "tok", verifyBody(minorID))
	if code != 200 {
		t.Fatalf("verify: %d", code)
	}
	if code, _ := get(t, p, "/v1/realname/curfew", "tok"); code != 200 {
		t.Fatalf("curfew: %d", code)
	}
	if code, _ := post(t, p, "/v1/realname/charge-check", "tok", `{"amountCents":100}`); code != 200 {
		t.Fatalf("charge-check: %d", code)
	}
	if code, _ := post(t, p, "/v1/realname/playtime-report", "s2s-secret",
		`{"accountId":"acc_1","date":"2026-10-08","playMinutes":30,"chargeAmountCents":0}`); code != 200 {
		t.Fatalf("playtime-report: %d", code)
	}
}

func TestAudit_KeyActionsEmitted(t *testing.T) {
	sink := &captureSink{}
	p := newProviderWithSink(sink)
	hitAll(t, p)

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
		if e.TraceID == "" {
			t.Errorf("事件[%d] TraceID 空", i)
		}
	}
}

func TestAudit_StatusIsPureRead_NoEvent(t *testing.T) {
	sink := &captureSink{}
	p := newProviderWithSink(sink)
	if code, _ := get(t, p, "/v1/realname/status", "tok"); code != 200 {
		t.Fatalf("status: %d", code)
	}
	if len(sink.events) != 0 {
		t.Fatalf("纯读不应留痕: %v", sink.events)
	}
}

func TestAudit_NilSink_NoPanicNoEvents(t *testing.T) {
	p := newProviderWithSink(nil)
	hitAll(t, p) // nil sink: no output and no panic
}

func TestAudit_AuthFailureAndInvalidInput_NoEvent(t *testing.T) {
	sink := &captureSink{}
	p := newProviderWithSink(sink)
	// Wrong S2S credential → 401, the action never happened, no trail.
	if code, _ := post(t, p, "/v1/realname/playtime-report", "wrong",
		`{"accountId":"acc_1","date":"2026-10-08","playMinutes":1}`); code != 401 {
		t.Fatalf("s2s 401: %d", code)
	}
	// Invalid input is stopped at the edge (400): no audit event is produced.
	if code, _ := post(t, p, "/v1/realname/verify", "tok", `{"name":"","idNumber":"x"}`); code != 400 {
		t.Fatalf("verify 400: %d", code)
	}
	if code, _ := post(t, p, "/v1/realname/charge-check", "tok", `{"amountCents":-1}`); code != 400 {
		t.Fatalf("charge-check 400: %d", code)
	}
	if len(sink.events) != 0 {
		t.Fatalf("失败路径不应留痕: %v", sink.events)
	}
}

// Red line (realname.md): audit events carry only account-level metadata — name/ID-number plaintext must not appear in
// the event or its serialized shape.
func TestAudit_RedLine_NeverCarriesIdentityInput(t *testing.T) {
	sink := &captureSink{}
	p := newProviderWithSink(sink)
	if code, _ := post(t, p, "/v1/realname/verify", "tok", verifyBody(minorID)); code != 200 {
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
	for _, banned := range []string{"张三", minorID, "idNumber", "name"} {
		if strings.Contains(shape, banned) {
			t.Errorf("事件携带违禁内容 %q: %s", banned, shape)
		}
	}
}

// A sink failure must not break the compliance action in reverse: verify still returns 200 when the sink errors.
func TestAudit_FailingSink_DoesNotBreakVerifyPath(t *testing.T) {
	p := New(Options{
		Clock: fixedClock(nowThursday), RequireAuth: newAuth, Cloud: scriptedVerdicts(),
		S2SToken:  "s2s-secret",
		AuditSink: audit.HTTPSink{Endpoint: "http://127.0.0.1:1/x", Logger: log.New(io.Discard, "", 0)},
	})
	if code, _ := post(t, p, "/v1/realname/verify", "tok", verifyBody(minorID)); code != 200 {
		t.Fatalf("sink 失败不应影响 verify: %d", code)
	}
}
