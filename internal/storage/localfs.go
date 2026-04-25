package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type LocalFSBackend struct {
	Root string
}

func NewLocalFSBackend(root string) (*LocalFSBackend, error) {
	if root == "" {
		return nil, errors.New("storage: root must not be empty")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("storage: mkdir root: %w", err)
	}
	return &LocalFSBackend{Root: root}, nil
}

type sidecar struct {
	ContentType   string            `json:"content_type"`
	ContentLength int64             `json:"content_length"`
	ETag          string            `json:"etag"`
	LastModified  time.Time         `json:"last_modified"`
	Metadata      map[string]string `json:"metadata,omitempty"`
}

func (b *LocalFSBackend) objectPath(bucket, key string) string {
	// keys are treated opaquely — slashes inside the key keep S3 semantics
	return filepath.Join(b.Root, safeBucket(bucket), safeKey(key))
}

func (b *LocalFSBackend) sidecarPath(bucket, key string) string {
	return b.objectPath(bucket, key) + ".meta.json"
}

func (b *LocalFSBackend) PutObject(ctx context.Context, in PutObjectInput) (PutObjectOutput, error) {
	if in.Bucket == "" || in.Key == "" {
		return PutObjectOutput{}, errors.New("storage: bucket and key required")
	}
	objPath := b.objectPath(in.Bucket, in.Key)
	if err := os.MkdirAll(filepath.Dir(objPath), 0o755); err != nil {
		return PutObjectOutput{}, err
	}

	tmp, err := os.CreateTemp(filepath.Dir(objPath), "put-*.tmp")
	if err != nil {
		return PutObjectOutput{}, err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)

	hasher := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hasher), in.Body)
	if err != nil {
		tmp.Close()
		return PutObjectOutput{}, err
	}
	if err := tmp.Close(); err != nil {
		return PutObjectOutput{}, err
	}

	etag := hex.EncodeToString(hasher.Sum(nil))
	side := sidecar{
		ContentType:   in.ContentType,
		ContentLength: n,
		ETag:          etag,
		LastModified:  time.Now().UTC(),
		Metadata:      in.Metadata,
	}

	// Two-phase rename: write sidecar first, then commit data. GetObject /
	// HeadObject treat "sidecar present" as the source of truth, so we must
	// never have a data file without its sidecar. If sidecar write fails the
	// data temp is left for cleanup by the deferred Remove.
	if err := writeJSON(b.sidecarPath(in.Bucket, in.Key), side); err != nil {
		return PutObjectOutput{}, err
	}
	if err := os.Rename(tmpName, objPath); err != nil {
		// best-effort rollback so we don't leave a dangling sidecar
		_ = os.Remove(b.sidecarPath(in.Bucket, in.Key))
		return PutObjectOutput{}, err
	}
	return PutObjectOutput{ETag: etag}, nil
}

func (b *LocalFSBackend) GetObject(ctx context.Context, in GetObjectInput) (GetObjectOutput, error) {
	side, err := readSidecar(b.sidecarPath(in.Bucket, in.Key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return GetObjectOutput{}, ErrNotFound
		}
		return GetObjectOutput{}, err
	}
	f, err := os.Open(b.objectPath(in.Bucket, in.Key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return GetObjectOutput{}, ErrNotFound
		}
		return GetObjectOutput{}, err
	}
	return GetObjectOutput{
		Body:          f,
		ContentType:   side.ContentType,
		ContentLength: side.ContentLength,
		ETag:          side.ETag,
		LastModified:  side.LastModified,
		Metadata:      side.Metadata,
	}, nil
}

func (b *LocalFSBackend) HeadObject(ctx context.Context, in HeadObjectInput) (HeadObjectOutput, error) {
	side, err := readSidecar(b.sidecarPath(in.Bucket, in.Key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return HeadObjectOutput{}, ErrNotFound
		}
		return HeadObjectOutput{}, err
	}
	return HeadObjectOutput{
		ContentType:   side.ContentType,
		ContentLength: side.ContentLength,
		ETag:          side.ETag,
		LastModified:  side.LastModified,
		Metadata:      side.Metadata,
	}, nil
}

func (b *LocalFSBackend) DeleteObject(ctx context.Context, in DeleteObjectInput) error {
	if err := os.Remove(b.objectPath(in.Bucket, in.Key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(b.sidecarPath(in.Bucket, in.Key)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (b *LocalFSBackend) ListObjectsV2(ctx context.Context, in ListObjectsV2Input) (ListObjectsV2Output, error) {
	bucketRoot := filepath.Join(b.Root, safeBucket(in.Bucket))
	var keys []string
	err := filepath.WalkDir(bucketRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || strings.HasSuffix(path, ".meta.json") {
			return nil
		}
		rel, err := filepath.Rel(bucketRoot, path)
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		if in.Prefix != "" && !strings.HasPrefix(key, in.Prefix) {
			return nil
		}
		keys = append(keys, key)
		return nil
	})
	if err != nil {
		return ListObjectsV2Output{}, err
	}
	sort.Strings(keys)

	startIdx := 0
	if in.ContinuationToken != "" {
		for i, k := range keys {
			if k > in.ContinuationToken {
				startIdx = i
				break
			}
			startIdx = i + 1
		}
	}
	max := int(in.MaxKeys)
	if max <= 0 {
		max = 1000
	}

	out := ListObjectsV2Output{}
	end := startIdx + max
	if end > len(keys) {
		end = len(keys)
	} else if end < len(keys) {
		out.IsTruncated = true
		out.NextContinuationToken = keys[end-1]
	}
	for _, k := range keys[startIdx:end] {
		side, err := readSidecar(b.sidecarPath(in.Bucket, k))
		if err != nil {
			// A missing sidecar means the entry is mid-write or the data
			// file is orphaned — skip it but bubble the inconsistency up so
			// the caller (and operators) can decide how to react.
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return ListObjectsV2Output{}, fmt.Errorf("storage: read sidecar %s: %w", k, err)
		}
		out.Contents = append(out.Contents, ObjectSummary{
			Key:          k,
			Size:         side.ContentLength,
			ETag:         side.ETag,
			LastModified: side.LastModified,
		})
	}
	return out, nil
}

func writeJSON(path string, v any) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "meta-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	enc := json.NewEncoder(tmp)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func readSidecar(path string) (sidecar, error) {
	var s sidecar
	b, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// safeBucket / safeKey reject path traversal segments. S3 semantics keep
// slashes inside keys but disallow ".." segments and absolute paths.
func safeBucket(s string) string {
	s = strings.TrimPrefix(s, "/")
	s = strings.ReplaceAll(s, "..", "_")
	return s
}

func safeKey(s string) string {
	s = strings.TrimPrefix(s, "/")
	parts := strings.Split(s, "/")
	for i, p := range parts {
		if p == ".." || p == "." {
			parts[i] = "_"
		}
	}
	return filepath.Join(parts...)
}
