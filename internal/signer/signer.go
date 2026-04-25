// Package signer issues and verifies HMAC-SHA256 pre-signed URLs.
//
// The query parameters intentionally use an "x-img-" prefix so the URLs can
// coexist with future S3 SigV4 (X-Amz-*) URLs on the same endpoint.
package signer

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	QuerySig   = "x-img-sig"
	QueryExp   = "x-img-exp"
	QueryKind  = "x-img-kind"
	QueryOwner = "x-img-owner"
)

var (
	ErrExpired   = errors.New("signer: url expired")
	ErrBadSig    = errors.New("signer: signature mismatch")
	ErrMalformed = errors.New("signer: malformed parameters")
)

type Signer struct {
	secret []byte
	now    func() time.Time
}

func New(secret []byte) *Signer {
	return &Signer{secret: secret, now: time.Now}
}

// SignedRequest captures everything needed to PUT/GET a presigned URL.
type SignedRequest struct {
	Method    string
	Bucket    string
	Key       string
	Kind      string
	OwnerID   string
	ExpiresAt time.Time
}

// Sign returns the query string portion that must be appended (after "?")
// to a path of the form "/v1/objects/{bucket}/{key}".
func (s *Signer) Sign(req SignedRequest) (url.Values, error) {
	if !validMethod(req.Method) {
		return nil, fmt.Errorf("%w: invalid method %q", ErrMalformed, req.Method)
	}
	if req.Bucket == "" || req.Key == "" || req.Kind == "" || req.OwnerID == "" {
		return nil, fmt.Errorf("%w: missing field", ErrMalformed)
	}
	exp := req.ExpiresAt.UTC().Unix()
	mac := s.compute(req.Method, req.Bucket, req.Key, exp, req.Kind, req.OwnerID)

	v := url.Values{}
	v.Set(QueryExp, strconv.FormatInt(exp, 10))
	v.Set(QueryKind, req.Kind)
	v.Set(QueryOwner, req.OwnerID)
	v.Set(QuerySig, mac)
	return v, nil
}

// Verify checks an incoming request's query parameters against the URL path.
// On success returns the bound (kind, owner) so callers can apply
// authorization without re-trusting client-supplied values.
func (s *Signer) Verify(method, bucket, key string, q url.Values) (kind, owner string, err error) {
	if !validMethod(method) {
		return "", "", fmt.Errorf("%w: invalid method %q", ErrMalformed, method)
	}
	expStr := q.Get(QueryExp)
	sig := q.Get(QuerySig)
	kind = q.Get(QueryKind)
	owner = q.Get(QueryOwner)
	if expStr == "" || sig == "" || kind == "" || owner == "" {
		return "", "", ErrMalformed
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil {
		return "", "", fmt.Errorf("%w: exp %v", ErrMalformed, err)
	}
	if s.now().UTC().Unix() > exp {
		return "", "", ErrExpired
	}
	expected := s.compute(method, bucket, key, exp, kind, owner)
	if !hmac.Equal([]byte(expected), []byte(sig)) {
		return "", "", ErrBadSig
	}
	return kind, owner, nil
}

func (s *Signer) compute(method, bucket, key string, exp int64, kind, owner string) string {
	mac := hmac.New(sha256.New, s.secret)
	parts := []string{
		strings.ToUpper(method),
		bucket,
		key,
		strconv.FormatInt(exp, 10),
		kind,
		owner,
	}
	mac.Write([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(mac.Sum(nil))
}

func validMethod(m string) bool {
	switch strings.ToUpper(m) {
	case "PUT", "GET":
		return true
	}
	return false
}
