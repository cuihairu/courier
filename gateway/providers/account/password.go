package account

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
)

// AlgoPBKDF2SHA256 credential algorithm identifier (contract auth.md: account_credentials.algo).
const AlgoPBKDF2SHA256 = "PBKDF2-SHA256"

// DefaultIterations PBKDF2 iteration count default (OWASP 2023 password storage: 600,000 for PBKDF2-HMAC-SHA256; tests lower it via Options).
const DefaultIterations = 600000

const saltLen = 16
const hashLen = 32

// hashPassword derives PBKDF2-HMAC-SHA256 (random 16B salt); contract: no plaintext, no reversible form.
func hashPassword(password string, iterations int) (hash, salt []byte, err error) {
	salt = make([]byte, saltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, nil, fmt.Errorf("account: 生成 salt: %w", err)
	}
	dk, err := pbkdf2.Key(sha256.New, password, salt, iterations, hashLen)
	if err != nil {
		return nil, nil, fmt.Errorf("account: 派生密码哈希: %w", err)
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
