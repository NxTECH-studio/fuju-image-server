// Package storage defines an S3/R2-compatible object storage abstraction.
//
// Method names and shapes intentionally mirror github.com/aws/aws-sdk-go-v2/service/s3
// so that LocalFSBackend can later be swapped for an S3 / R2 backed implementation
// without touching call sites.
package storage

import (
	"context"
	"errors"
	"io"
	"time"
)

var (
	ErrNotFound      = errors.New("storage: object not found")
	ErrAlreadyExists = errors.New("storage: object already exists")
)

type PutObjectInput struct {
	Bucket        string
	Key           string
	Body          io.Reader
	ContentType   string
	ContentLength int64
	Metadata      map[string]string
}

type PutObjectOutput struct {
	ETag string // hex sha256
}

type GetObjectInput struct {
	Bucket string
	Key    string
}

type GetObjectOutput struct {
	Body          io.ReadCloser
	ContentType   string
	ContentLength int64
	ETag          string
	LastModified  time.Time
	Metadata      map[string]string
}

type HeadObjectInput struct {
	Bucket string
	Key    string
}

type HeadObjectOutput struct {
	ContentType   string
	ContentLength int64
	ETag          string
	LastModified  time.Time
	Metadata      map[string]string
}

type DeleteObjectInput struct {
	Bucket string
	Key    string
}

type ListObjectsV2Input struct {
	Bucket            string
	Prefix            string
	ContinuationToken string
	MaxKeys           int32
}

type ObjectSummary struct {
	Key          string
	Size         int64
	ETag         string
	LastModified time.Time
}

type ListObjectsV2Output struct {
	Contents              []ObjectSummary
	IsTruncated           bool
	NextContinuationToken string
}

type Backend interface {
	PutObject(ctx context.Context, in PutObjectInput) (PutObjectOutput, error)
	GetObject(ctx context.Context, in GetObjectInput) (GetObjectOutput, error)
	HeadObject(ctx context.Context, in HeadObjectInput) (HeadObjectOutput, error)
	DeleteObject(ctx context.Context, in DeleteObjectInput) error
	ListObjectsV2(ctx context.Context, in ListObjectsV2Input) (ListObjectsV2Output, error)
}
