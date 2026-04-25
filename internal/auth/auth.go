// Package auth implements OAuth2 client_credentials authentication for
// service-to-service callers, plus a short-lived bearer token (JWT-style HMAC)
// used on subsequent presign requests.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/argon2"
)

var (
	ErrInvalidClient = errors.New("auth: invalid client credentials")
	ErrInvalidToken  = errors.New("auth: invalid token")
	ErrExpiredToken  = errors.New("auth: token expired")
)

type ClientStore interface {
	// SecretHash returns the stored Argon2id hash for clientID, or "" if unknown.
	SecretHash(clientID string) string
}

// MapClientStore is a tiny ClientStore backed by a map. The map is the same
// shape produced by config.parseOAuthClients.
type MapClientStore struct{ Clients map[string]string }

func (m MapClientStore) SecretHash(id string) string { return m.Clients[id] }

// VerifyClient checks (clientID, clientSecret) against the store using
// constant-time comparison after computing the Argon2id hash.
func VerifyClient(store ClientStore, clientID, clientSecret string) error {
	hash := store.SecretHash(clientID)
	if hash == "" {
		// run a dummy comparison to keep timing roughly uniform
		_ = verifyArgon2id("dummy", "$argon2id$v=19$m=65536,t=1,p=1$AAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
		return ErrInvalidClient
	}
	if !verifyArgon2id(clientSecret, hash) {
		return ErrInvalidClient
	}
	return nil
}

// HashSecret returns a PHC-encoded Argon2id hash for storage / config.
func HashSecret(secret string) (string, error) {
	salt, err := randBytes(16)
	if err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(secret), salt, argonIterations, argonMemKiB, argonParallelism, argonKeyLen)
	return fmt.Sprintf(
		"$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s",
		argonMemKiB, argonIterations, argonParallelism,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

// Argon2id parameters chosen per OWASP 2024 guidance for "interactive"
// authentication on a server-class CPU. Tune via benchmark before production.
const (
	argonMemKiB      uint32 = 64 * 1024
	argonIterations  uint32 = 3
	argonParallelism uint8  = 1
	argonKeyLen      uint32 = 32
)

func verifyArgon2id(secret, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var mem, iter uint32
	var par uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &iter, &par); err != nil {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false
	}
	want, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false
	}
	got := argon2.IDKey([]byte(secret), salt, iter, mem, par, uint32(len(want)))
	return hmac.Equal(got, want)
}

// --------------------------------------------------------------------------
// Access token: a small HMAC-signed JSON envelope, JWT-shaped (h.p.s base64)
// to keep on-the-wire familiarity for clients without pulling a JWT library.
// --------------------------------------------------------------------------

type TokenIssuer struct {
	secret []byte
	ttl    time.Duration
	now    func() time.Time
}

func NewTokenIssuer(secret []byte, ttl time.Duration) *TokenIssuer {
	return &TokenIssuer{secret: secret, ttl: ttl, now: time.Now}
}

type tokenClaims struct {
	Sub string `json:"sub"`
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp"`
}

func (t *TokenIssuer) Issue(clientID string) (string, time.Duration, error) {
	now := t.now().UTC()
	claims := tokenClaims{
		Sub: clientID,
		Iat: now.Unix(),
		Exp: now.Add(t.ttl).Unix(),
	}
	body, err := json.Marshal(claims)
	if err != nil {
		return "", 0, err
	}
	header := []byte(`{"alg":"HS256","typ":"JWT"}`)
	h := base64.RawURLEncoding.EncodeToString(header)
	p := base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, t.secret)
	mac.Write([]byte(h + "." + p))
	s := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return h + "." + p + "." + s, t.ttl, nil
}

// Verify returns the subject (client_id) on success.
func (t *TokenIssuer) Verify(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", ErrInvalidToken
	}
	mac := hmac.New(sha256.New, t.secret)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	want := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(want), []byte(parts[2])) {
		return "", ErrInvalidToken
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", ErrInvalidToken
	}
	var c tokenClaims
	if err := json.Unmarshal(body, &c); err != nil {
		return "", ErrInvalidToken
	}
	if t.now().UTC().Unix() > c.Exp {
		return "", ErrExpiredToken
	}
	return c.Sub, nil
}

func randBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	_, err := cryptoRandRead(b)
	return b, err
}
