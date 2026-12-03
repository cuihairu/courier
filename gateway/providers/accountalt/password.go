// password.go credential derivation (PBKDF2-SHA256, same family as the self-built implementation, identical security posture).
package accountalt

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
)

const saltLen = 16
const hashLen = 32

// hashPassword derives PBKDF2-HMAC-SHA256 (random 16B salt); contract: no plaintext, no reversible form.
func hashPassword(password string, iterations int) (hash, salt []byte, err error) {
	salt = make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, fmt.Errorf("accountalt: 生成 salt: %w", err)
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt, iterations, hashLen)
	if err != nil {
		return nil, nil, fmt.Errorf("accountalt: 派生密码哈希: %w", err)
	}
	return dk, salt, nil
}

// verifyPassword constant-time comparison.
func verifyPassword(password string, salt, want []byte, iterations int) bool {
	got, err := pbkdf2.Key(sha256.New, password, salt, iterations, hashLen)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}
