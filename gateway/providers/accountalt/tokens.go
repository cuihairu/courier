// tokens.go signed-token codec: HMAC-SHA256 self-verifying tokens (deliberately unlike the
// self-built 64-hex opaque random tokens — the contract does not freeze the token format, only behavior).
//
// Shape: at1.<b64url(payload)>.<hex hmac> / rt1.<b64url(payload)>.<hex hmac>
// access payload: v1|sessionID|accountID|deviceID|gameID|env|expUnix|nonce
// refresh payload: v1|sessionID|gen|expUnix|nonce
// nonce 8B random: a same-second rotation / same-claim reissue still yields a different token (rotation = a new token is the behavioral contract).
package accountalt

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	accessPrefix  = "at1"
	refreshPrefix = "rt1"
	secretLen     = 32
)

// ErrTokenMalformed token shape/signature mismatch (verifiers treat it as "not found").
var ErrTokenMalformed = errors.New("accountalt: 令牌形状或签名不符")

// SigningKey overrides the signing key (for tests / instances sharing a key; default is a random 32B).
type SigningKey []byte

type codec struct {
	secret []byte
}

func newCodec(key SigningKey) (*codec, error) {
	if len(key) == 0 {
		secret := make([]byte, secretLen)
		if _, err := rand.Read(secret); err != nil {
			return nil, fmt.Errorf("accountalt: 生成签名密钥: %w", err)
		}
		return &codec{secret: secret}, nil
	}
	if len(key) < 16 {
		return nil, errors.New("accountalt: 签名密钥至少 16B")
	}
	return &codec{secret: append([]byte(nil), key...)}, nil
}

func (c *codec) sign(payload string) string {
	mac := hmac.New(sha256.New, c.secret)
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}

// nonce 8B random hex (different on every issue, guaranteeing rotations produce fresh tokens).
func nonce() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		// rand failing means issuing failed; panicking beats silently reusing tokens
		panic(fmt.Sprintf("accountalt: rand: %v", err))
	}
	return hex.EncodeToString(b)
}

// issueAccess issues an access token (session facts embedded in the claim, verification needs no
// table lookup; n is the current access marker held by the storage side — rotation swaps it, voiding the old token).
func (c *codec) issueAccess(sessID, accountID, deviceID, gameID, env string, exp time.Time, n string) string {
	payload := strings.Join([]string{
		"v1", sessID, accountID, deviceID, gameID, env,
		strconv.FormatInt(exp.Unix(), 10), n,
	}, "|")
	enc := base64.RawURLEncoding.EncodeToString([]byte(payload))
	return accessPrefix + "." + enc + "." + c.sign(enc)
}

// issueRefresh issues a refresh token (generation count embedded, replay detection needs no history row lookup).
func (c *codec) issueRefresh(sessID string, gen int, exp time.Time) string {
	payload := strings.Join([]string{
		"v1", sessID, strconv.Itoa(gen), strconv.FormatInt(exp.Unix(), 10), nonce(),
	}, "|")
	enc := base64.RawURLEncoding.EncodeToString([]byte(payload))
	return refreshPrefix + "." + enc + "." + c.sign(enc)
}

type accessClaims struct {
	sessionID string
	accountID string
	deviceID  string
	gameID    string
	env       string
	expiresAt time.Time
	nonce     string // unique marker of the current access; the old token dies after rotation (a nonce mismatch voids it)
}

type refreshClaims struct {
	sessionID string
	gen       int
	expiresAt time.Time
}

// parseAccess verifies the signature and decodes the claim; signature mismatch/shape errors are always ErrTokenMalformed.
func (c *codec) parseAccess(token string) (accessClaims, error) {
	enc, err := c.parse(accessPrefix, token)
	if err != nil {
		return accessClaims{}, err
	}
	f := strings.Split(enc, "|")
	if len(f) != 8 || f[0] != "v1" {
		return accessClaims{}, ErrTokenMalformed
	}
	exp, err := strconv.ParseInt(f[6], 10, 64)
	if err != nil {
		return accessClaims{}, ErrTokenMalformed
	}
	return accessClaims{
		sessionID: f[1], accountID: f[2], deviceID: f[3],
		gameID: f[4], env: f[5], expiresAt: time.Unix(exp, 0), nonce: f[7],
	}, nil
}

// parseRefresh verifies the signature and decodes the claim.
func (c *codec) parseRefresh(token string) (refreshClaims, error) {
	enc, err := c.parse(refreshPrefix, token)
	if err != nil {
		return refreshClaims{}, err
	}
	f := strings.Split(enc, "|")
	if len(f) != 5 || f[0] != "v1" {
		return refreshClaims{}, ErrTokenMalformed
	}
	gen, err := strconv.Atoi(f[2])
	if err != nil {
		return refreshClaims{}, ErrTokenMalformed
	}
	exp, err := strconv.ParseInt(f[3], 10, 64)
	if err != nil {
		return refreshClaims{}, ErrTokenMalformed
	}
	return refreshClaims{sessionID: f[1], gen: gen, expiresAt: time.Unix(exp, 0)}, nil
}

// parse splits the three segments and verifies the signature in constant time.
func (c *codec) parse(prefix, token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != prefix {
		return "", ErrTokenMalformed
	}
	want := c.sign(parts[1])
	if !hmac.Equal([]byte(want), []byte(parts[2])) {
		return "", ErrTokenMalformed
	}
	enc, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", ErrTokenMalformed
	}
	return string(enc), nil
}
