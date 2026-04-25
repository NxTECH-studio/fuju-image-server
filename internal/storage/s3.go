package storage

import (
	"context"
	"errors"
)

// S3Backend is a placeholder that will wrap aws-sdk-go-v2's s3.Client.
// Methods intentionally compile to satisfy the Backend interface so that
// build-time the interface contract is enforced for both backends.
type S3Backend struct {
	Bucket string
	// Client *s3.Client (added when wired up)
}

func NewS3Backend(bucket string) *S3Backend {
	return &S3Backend{Bucket: bucket}
}

var errNotImplemented = errors.New("storage: S3Backend not yet implemented")

func (s *S3Backend) PutObject(ctx context.Context, in PutObjectInput) (PutObjectOutput, error) {
	return PutObjectOutput{}, errNotImplemented
}

func (s *S3Backend) GetObject(ctx context.Context, in GetObjectInput) (GetObjectOutput, error) {
	return GetObjectOutput{}, errNotImplemented
}

func (s *S3Backend) HeadObject(ctx context.Context, in HeadObjectInput) (HeadObjectOutput, error) {
	return HeadObjectOutput{}, errNotImplemented
}

func (s *S3Backend) DeleteObject(ctx context.Context, in DeleteObjectInput) error {
	return errNotImplemented
}

func (s *S3Backend) ListObjectsV2(ctx context.Context, in ListObjectsV2Input) (ListObjectsV2Output, error) {
	return ListObjectsV2Output{}, errNotImplemented
}

// ensure interface satisfaction at build time
var _ Backend = (*S3Backend)(nil)
var _ Backend = (*LocalFSBackend)(nil)
