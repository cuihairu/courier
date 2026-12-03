package telleralt

import (
	"crypto/rand"
	"fmt"
	"time"
)

// newUUIDv7 generates an RFC 9562 UUIDv7 (time-ordered; contract payment.md "Order IDs").
// Isomorphic to the account/croupier package implementations (no private cross-package imports; consistency guarded by contract tests).
// Entropy failure returns an error, never a zero-fill degrade (audit 2026-12-03).
func newUUIDv7(t time.Time) (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("uuidv7: crypto/rand: %w", err)
	}
	ms := t.UnixMilli()
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	b[6] = (b[6] & 0x0f) | 0x70 // version 7
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10xx
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
