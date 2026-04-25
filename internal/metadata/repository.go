// Package metadata is the durable record of every stored object.
//
// The DB row is authoritative — the storage backend is treated as the body
// store only, so future swaps to S3/R2 can leave this layer untouched.
package metadata

import (
	"context"
	"errors"
	"sync"
	"time"
)

var ErrNotFound = errors.New("metadata: not found")

type Object struct {
	ID            string
	Bucket        string
	Key           string
	OwnerID       string
	Kind          string
	ContentType   string
	ContentLength int64
	ETag          string
	Metadata      map[string]string
	CreatedAt     time.Time
	LastModified  time.Time
	Variants      []Variant
}

type Variant struct {
	ID            string
	Variant       string
	Bucket        string
	Key           string
	Width         int
	Height        int
	ContentLength int64
	Format        string
}

type Repository interface {
	Insert(ctx context.Context, obj Object) error
	GetByKey(ctx context.Context, bucket, key string) (Object, error)
	ListVariants(ctx context.Context, objectID string) ([]Variant, error)
	Delete(ctx context.Context, bucket, key string) error
}

// MemoryRepository is an in-memory implementation used for tests and for the
// initial PoC. The Postgres-backed implementation will land in a follow-up
// task and must satisfy the same Repository interface.
type MemoryRepository struct {
	mu      sync.RWMutex
	objects map[string]Object // key = bucket + "/" + key
}

func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{objects: map[string]Object{}}
}

func indexKey(bucket, key string) string { return bucket + "/" + key }

func (r *MemoryRepository) Insert(_ context.Context, obj Object) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.objects[indexKey(obj.Bucket, obj.Key)] = obj
	return nil
}

func (r *MemoryRepository) GetByKey(_ context.Context, bucket, key string) (Object, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	obj, ok := r.objects[indexKey(bucket, key)]
	if !ok {
		return Object{}, ErrNotFound
	}
	return obj, nil
}

func (r *MemoryRepository) ListVariants(_ context.Context, objectID string) ([]Variant, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, obj := range r.objects {
		if obj.ID == objectID {
			return obj.Variants, nil
		}
	}
	return nil, ErrNotFound
}

func (r *MemoryRepository) Delete(_ context.Context, bucket, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.objects, indexKey(bucket, key))
	return nil
}

var _ Repository = (*MemoryRepository)(nil)
