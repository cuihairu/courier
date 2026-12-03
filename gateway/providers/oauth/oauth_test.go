// oauth registry unit tests: precedence of by-name registration / same-name overwrite / explicit deregistration / default fallback.
// wire behavior consistency is covered by e2e/identity_conformance_test.go running the same scenarios against both account-domain implementations.
package oauth

import "testing"

type stubVerifier struct{ subject string }

func (v stubVerifier) Verify(_, token, _ string) (string, error) { return v.subject + ":" + token, nil }

func TestRegisterOverwriteAndLookupPrecedence(t *testing.T) {
	// The registry is global state: restore it after the test (nothing registered by name + no default).
	defer func() { Register("wx", nil); Register("nilp", nil); SetDefault(nil) }()

	if _, ok := Lookup("wx"); ok {
		t.Fatal("未注册应 miss")
	}

	Register("wx", stubVerifier{subject: "wx_user"})
	v, ok := Lookup("wx")
	if !ok {
		t.Fatal("按名注册后应命中")
	}
	if subject, err := v.Verify("wx", "tok", ""); err != nil || subject != "wx_user:tok" {
		t.Fatalf("verify = %s/%v", subject, err)
	}

	// Same-name overwrite: the later registration wins (admin-face replacement semantics).
	Register("wx", stubVerifier{subject: "wx_user2"})
	v, _ = Lookup("wx")
	if subject, _ := v.Verify("wx", "", ""); subject != "wx_user2:" {
		t.Fatalf("同名覆盖后 = %s", subject)
	}

	// Default fallback: by-name first, unregistered ones use the default.
	SetDefault(stubVerifier{subject: "fallback"})
	if v, ok := Lookup("wx"); !ok {
		t.Fatal("按名应优先命中")
	} else if subject, _ := v.Verify("", "", ""); subject != "wx_user2:" {
		t.Fatalf("按名优先被破坏 = %s", subject)
	}
	if v, ok := Lookup("other"); !ok {
		t.Fatal("缺省兜底应命中")
	} else if subject, _ := v.Verify("", "", ""); subject != "fallback:" {
		t.Fatalf("兜底 = %s", subject)
	}

	// Explicit deregistration (registering nil) = unregistered → falls back to the default.
	Register("nilp", nil)
	if v, ok := Lookup("nilp"); !ok {
		t.Fatal("注销后应回落缺省(有缺省时命中)")
	} else if subject, _ := v.Verify("", "", ""); subject != "fallback:" {
		t.Fatalf("注销后回落 = %s", subject)
	}
}
