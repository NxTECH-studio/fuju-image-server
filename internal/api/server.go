// Package api wires the HTTP handlers that satisfy the generated
// gen.ServerInterface. The OpenAPI spec is the source of truth — types come
// from internal/api/gen and we adapt them to internal services here.
package api

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fuju/image/internal/api/gen"
	"github.com/fuju/image/internal/auth"
	"github.com/fuju/image/internal/config"
	imagepkg "github.com/fuju/image/internal/image"
	"github.com/fuju/image/internal/metadata"
	"github.com/fuju/image/internal/signer"
	"github.com/fuju/image/internal/storage"
)

const (
	defaultPresignTTL = 600 * time.Second
	maxPresignTTL     = 24 * time.Hour
	minPresignTTL     = 30 * time.Second
)

// Server bundles dependencies for the HTTP handlers.
type Server struct {
	Cfg     *config.Config
	Backend storage.Backend
	Repo    metadata.Repository
	Signer  *signer.Signer
	Tokens  *auth.TokenIssuer
	Clients auth.ClientStore
	BaseURL string
	now     func() time.Time
}

func NewServer(cfg *config.Config, backend storage.Backend, repo metadata.Repository, sgn *signer.Signer, tokens *auth.TokenIssuer, clients auth.ClientStore, baseURL string) *Server {
	return &Server{
		Cfg: cfg, Backend: backend, Repo: repo,
		Signer: sgn, Tokens: tokens, Clients: clients,
		BaseURL: baseURL, now: time.Now,
	}
}

// IssueToken handles POST /v1/oauth/token.
func (s *Server) IssueToken(w http.ResponseWriter, r *http.Request) {
	clientID, clientSecret, ok := r.BasicAuth()
	if !ok {
		writeError(w, http.StatusUnauthorized, "invalid_client", "missing basic credentials")
		return
	}
	if err := r.ParseForm(); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if r.PostForm.Get("grant_type") != "client_credentials" {
		writeError(w, http.StatusBadRequest, "unsupported_grant_type", "only client_credentials is supported")
		return
	}
	if err := auth.VerifyClient(s.Clients, clientID, clientSecret); err != nil {
		writeError(w, http.StatusUnauthorized, "invalid_client", "")
		return
	}
	tok, ttl, err := s.Tokens.Issue(clientID)
	if err != nil {
		s.serverError(w, "server_error", "Tokens.Issue", err)
		return
	}
	writeJSON(w, http.StatusOK, gen.TokenResponse{
		AccessToken: tok,
		TokenType:   gen.Bearer,
		ExpiresIn:   int(ttl.Seconds()),
	})
}

// PresignUpload handles POST /v1/uploads/presign.
func (s *Server) PresignUpload(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireBearer(w, r); !ok {
		return
	}
	var req gen.PresignUploadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if req.Bucket == "" || req.OwnerId == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "bucket and owner_id required")
		return
	}
	if req.Kind != gen.Icon && req.Kind != gen.Post {
		writeError(w, http.StatusBadRequest, "invalid_request", "kind must be icon or post")
		return
	}
	ttl := pickTTL(req.TtlSeconds)
	expiresAt := s.now().Add(ttl)
	key := newObjectKey(req.OwnerId, string(req.Kind))

	q, err := s.Signer.Sign(signer.SignedRequest{
		Method:    "PUT",
		Bucket:    req.Bucket,
		Key:       key,
		Kind:      string(req.Kind),
		OwnerID:   req.OwnerId,
		ExpiresAt: expiresAt,
	})
	if err != nil {
		s.serverError(w, "server_error", "Signer.Sign(PUT)", err)
		return
	}

	writeJSON(w, http.StatusOK, gen.PresignResponse{
		Method:    gen.PUT,
		Url:       buildObjectURL(s.BaseURL, req.Bucket, key, q),
		ExpiresAt: expiresAt.Unix(),
		Bucket:    req.Bucket,
		Key:       key,
		Kind:      req.Kind,
		OwnerId:   req.OwnerId,
	})
}

// PresignDownload handles POST /v1/downloads/presign.
func (s *Server) PresignDownload(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireBearer(w, r); !ok {
		return
	}
	var req gen.PresignDownloadRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if req.Bucket == "" || req.Key == "" {
		writeError(w, http.StatusBadRequest, "invalid_request", "bucket and key required")
		return
	}
	if strings.ContainsAny(req.Key, "/\\") {
		writeError(w, http.StatusBadRequest, "invalid_request", "key must not contain path separators")
		return
	}
	obj, err := s.Repo.GetByKey(r.Context(), req.Bucket, req.Key)
	if err != nil {
		if errors.Is(err, metadata.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "object not found")
			return
		}
		s.serverError(w, "server_error", "Repo.GetByKey", err)
		return
	}
	ttl := pickTTL(req.TtlSeconds)
	expiresAt := s.now().Add(ttl)

	q, err := s.Signer.Sign(signer.SignedRequest{
		Method:    "GET",
		Bucket:    obj.Bucket,
		Key:       obj.Key,
		Kind:      obj.Kind,
		OwnerID:   obj.OwnerID,
		ExpiresAt: expiresAt,
	})
	if err != nil {
		s.serverError(w, "server_error", "Signer.Sign(GET)", err)
		return
	}
	writeJSON(w, http.StatusOK, gen.PresignResponse{
		Method:    gen.GET,
		Url:       buildObjectURL(s.BaseURL, obj.Bucket, obj.Key, q),
		ExpiresAt: expiresAt.Unix(),
		Bucket:    obj.Bucket,
		Key:       obj.Key,
		Kind:      gen.Kind(obj.Kind),
		OwnerId:   obj.OwnerID,
	})
}

// PutObject handles PUT /v1/objects/{bucket}/{key}.
func (s *Server) PutObject(w http.ResponseWriter, r *http.Request, bucket string, key string, params gen.PutObjectParams) {
	if !validKey(key) {
		writeError(w, http.StatusBadRequest, "invalid_request", "key must not contain path separators")
		return
	}
	q := signedParamsToQuery(params.XImgSig, params.XImgExp, params.XImgKind, params.XImgOwner)
	kind, owner, err := s.Signer.Verify("PUT", bucket, key, q)
	if err != nil {
		writeError(w, http.StatusUnauthorized, signerErrCode(err), err.Error())
		return
	}

	maxBytes, ok := s.maxInputBytes(kind)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid_kind", kind)
		return
	}

	decoded, raw, err := imagepkg.Decode(r.Body, maxBytes)
	if err != nil {
		switch {
		case errors.Is(err, imagepkg.ErrTooLarge):
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", err.Error())
		case errors.Is(err, imagepkg.ErrUnsupportedFormat):
			writeError(w, http.StatusUnsupportedMediaType, "unsupported_format", err.Error())
		default:
			writeError(w, http.StatusBadRequest, "decode_failed", err.Error())
		}
		return
	}

	obj := metadata.Object{
		ID:           newID(),
		Bucket:       bucket,
		Key:          key,
		OwnerID:      owner,
		Kind:         kind,
		ContentType:  imagepkg.ContentType(decoded.Format),
		CreatedAt:    s.now().UTC(),
		LastModified: s.now().UTC(),
	}

	switch kind {
	case string(gen.Icon):
		s.putIcon(w, r, obj, decoded, raw)
	case string(gen.Post):
		s.putPost(w, r, obj, decoded, raw)
	}
}

func (s *Server) maxInputBytes(kind string) (int64, bool) {
	switch kind {
	case string(gen.Icon):
		return s.Cfg.IconProfile.MaxBytes, true
	case string(gen.Post):
		return s.Cfg.PostProfile.MaxInputBytes, true
	}
	return 0, false
}

func (s *Server) putIcon(w http.ResponseWriter, r *http.Request, obj metadata.Object, decoded imagepkg.Decoded, raw []byte) {
	if err := imagepkg.ValidateIcon(decoded, s.Cfg.IconProfile); err != nil {
		writeError(w, http.StatusBadRequest, "icon_violation", err.Error())
		return
	}
	put, err := s.Backend.PutObject(r.Context(), storage.PutObjectInput{
		Bucket:        obj.Bucket,
		Key:           obj.Key,
		Body:          bytes.NewReader(raw),
		ContentType:   obj.ContentType,
		ContentLength: int64(len(raw)),
	})
	if err != nil {
		s.serverError(w, "storage_error", "PutObject", err)
		return
	}
	obj.ETag = put.ETag
	obj.ContentLength = int64(len(raw))
	if err := s.Repo.Insert(r.Context(), obj); err != nil {
		// metadata is the source of truth — clean up the orphan blob best-effort.
		_ = s.Backend.DeleteObject(r.Context(), storage.DeleteObjectInput{Bucket: obj.Bucket, Key: obj.Key})
		s.serverError(w, "metadata_error", "Repo.Insert", err)
		return
	}
	writeJSON(w, http.StatusCreated, gen.PutObjectResponse{
		Bucket:        obj.Bucket,
		Key:           obj.Key,
		Kind:          gen.Icon,
		OwnerId:       obj.OwnerID,
		ContentType:   obj.ContentType,
		ContentLength: obj.ContentLength,
		Etag:          obj.ETag,
	})
}

func (s *Server) putPost(w http.ResponseWriter, r *http.Request, obj metadata.Object, decoded imagepkg.Decoded, raw []byte) {
	variants, err := imagepkg.GeneratePostVariants(decoded.Image, s.Cfg.PostProfile)
	if err != nil {
		s.serverError(w, "convert_error", "GeneratePostVariants", err)
		return
	}

	// Track every successful Put so we can roll back on later failures.
	written := []storage.DeleteObjectInput{}
	rollback := func() {
		for _, d := range written {
			_ = s.Backend.DeleteObject(r.Context(), d)
		}
	}

	put, err := s.Backend.PutObject(r.Context(), storage.PutObjectInput{
		Bucket:        obj.Bucket,
		Key:           obj.Key,
		Body:          bytes.NewReader(raw),
		ContentType:   obj.ContentType,
		ContentLength: int64(len(raw)),
	})
	if err != nil {
		s.serverError(w, "storage_error", "PutObject(original)", err)
		return
	}
	written = append(written, storage.DeleteObjectInput{Bucket: obj.Bucket, Key: obj.Key})
	obj.ETag = put.ETag
	obj.ContentLength = int64(len(raw))

	respVariants := make([]gen.ObjectVariant, 0, len(variants))
	for _, v := range variants {
		vKey := variantKey(obj.Key, v.Name, string(v.Format))
		if _, err := s.Backend.PutObject(r.Context(), storage.PutObjectInput{
			Bucket:        obj.Bucket,
			Key:           vKey,
			Body:          bytes.NewReader(v.Body),
			ContentType:   imagepkg.ContentType(v.Format),
			ContentLength: int64(len(v.Body)),
		}); err != nil {
			rollback()
			s.serverError(w, "storage_error", "PutObject(variant)", err)
			return
		}
		written = append(written, storage.DeleteObjectInput{Bucket: obj.Bucket, Key: vKey})
		obj.Variants = append(obj.Variants, metadata.Variant{
			ID:            newID(),
			Variant:       v.Name,
			Bucket:        obj.Bucket,
			Key:           vKey,
			Width:         v.Width,
			Height:        v.Height,
			ContentLength: int64(len(v.Body)),
			Format:        string(v.Format),
		})
		respVariants = append(respVariants, gen.ObjectVariant{
			Variant:       gen.ObjectVariantVariant(v.Name),
			Key:           vKey,
			Width:         v.Width,
			Height:        v.Height,
			ContentLength: int64(len(v.Body)),
			Format:        gen.ObjectVariantFormat(v.Format),
		})
	}
	if err := s.Repo.Insert(r.Context(), obj); err != nil {
		rollback()
		s.serverError(w, "metadata_error", "Repo.Insert", err)
		return
	}
	writeJSON(w, http.StatusCreated, gen.PutObjectResponse{
		Bucket:        obj.Bucket,
		Key:           obj.Key,
		Kind:          gen.Post,
		OwnerId:       obj.OwnerID,
		ContentType:   obj.ContentType,
		ContentLength: obj.ContentLength,
		Etag:          obj.ETag,
		Variants:      &respVariants,
	})
}

// GetObject handles GET /v1/objects/{bucket}/{key}.
func (s *Server) GetObject(w http.ResponseWriter, r *http.Request, bucket string, key string, params gen.GetObjectParams) {
	if !validKey(key) {
		writeError(w, http.StatusBadRequest, "invalid_request", "key must not contain path separators")
		return
	}
	q := signedParamsToQuery(params.XImgSig, params.XImgExp, params.XImgKind, params.XImgOwner)
	if _, _, err := s.Signer.Verify("GET", bucket, key, q); err != nil {
		writeError(w, http.StatusUnauthorized, signerErrCode(err), err.Error())
		return
	}
	out, err := s.Backend.GetObject(r.Context(), storage.GetObjectInput{Bucket: bucket, Key: key})
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "not_found", "")
			return
		}
		s.serverError(w, "storage_error", "Backend.GetObject", err)
		return
	}
	defer out.Body.Close()

	if out.ContentType != "" {
		w.Header().Set("Content-Type", out.ContentType)
	}
	if out.ContentLength > 0 {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", out.ContentLength))
	}
	if out.ETag != "" {
		w.Header().Set("ETag", `"`+out.ETag+`"`)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, out.Body)
}

// --- helpers ---

func (s *Server) requireBearer(w http.ResponseWriter, r *http.Request) (string, bool) {
	hdr := r.Header.Get("Authorization")
	if !strings.HasPrefix(hdr, "Bearer ") {
		writeError(w, http.StatusUnauthorized, "invalid_token", "missing bearer")
		return "", false
	}
	sub, err := s.Tokens.Verify(strings.TrimPrefix(hdr, "Bearer "))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid_token", err.Error())
		return "", false
	}
	return sub, true
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	var msg *string
	if message != "" {
		m := message
		msg = &m
	}
	writeJSON(w, status, gen.Error{Error: code, Message: msg})
}

// serverError logs the underlying error server-side and returns a 500 with no
// internal detail in the response body, to avoid leaking storage paths,
// codec internals, or DB structure to clients.
func (s *Server) serverError(w http.ResponseWriter, code, op string, err error) {
	slog.Error("server_error", "op", op, "code", code, "err", err)
	writeError(w, http.StatusInternalServerError, code, "")
}

func pickTTL(reqTTL *int) time.Duration {
	if reqTTL == nil {
		return defaultPresignTTL
	}
	d := time.Duration(*reqTTL) * time.Second
	if d < minPresignTTL {
		return minPresignTTL
	}
	if d > maxPresignTTL {
		return maxPresignTTL
	}
	return d
}

func signedParamsToQuery(sig string, exp int64, kind, owner string) url.Values {
	q := url.Values{}
	q.Set(signer.QuerySig, sig)
	q.Set(signer.QueryExp, fmt.Sprintf("%d", exp))
	q.Set(signer.QueryKind, kind)
	q.Set(signer.QueryOwner, owner)
	return q
}

func buildObjectURL(base, bucket, key string, q url.Values) string {
	return strings.TrimRight(base, "/") + "/v1/objects/" + url.PathEscape(bucket) + "/" + url.PathEscape(key) + "?" + q.Encode()
}

func newObjectKey(owner, kind string) string {
	return fmt.Sprintf("%s-%s-%s", kind, sanitizeForKey(owner), randHex(12))
}

func variantKey(base, variant, format string) string {
	return fmt.Sprintf("%s.%s.%s", base, variant, format)
}

// validKey enforces opaque single-segment keys. Slashes would be silently
// truncated by net/http.ServeMux's single-segment {key} pattern, so reject
// them at the boundary instead of letting collisions occur deeper in.
func validKey(k string) bool {
	if k == "" {
		return false
	}
	return !strings.ContainsAny(k, "/\\")
}

func sanitizeForKey(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ' ' {
			return '_'
		}
		return r
	}, s)
}

func newID() string { return randHex(16) }

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func signerErrCode(err error) string {
	switch {
	case errors.Is(err, signer.ErrExpired):
		return "expired"
	case errors.Is(err, signer.ErrBadSig):
		return "invalid_signature"
	default:
		return "invalid_request"
	}
}

// Compile-time check that Server satisfies the OpenAPI-generated interface.
var _ gen.ServerInterface = (*Server)(nil)
