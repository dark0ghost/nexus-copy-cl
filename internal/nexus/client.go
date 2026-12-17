package nexus

import (
	"context"
	"errors"
	"fmt"
	"io"

	"nexus-copy-cli/internal/gav"
)

type Kind string

const (
	KindAuto   Kind = "auto"
	KindNexus2 Kind = "nexus2"
	KindNexus3 Kind = "nexus3"
	// KindLocal is a repository in a local directory (see internal/localrepo).
	KindLocal Kind = "local"
)

type File struct {
	Path string
	Size int64
	SHA1 string
}

func (f File) Name() string {
	return lastSegment(f.Path)
}

type RepoInfo struct {
	Name          string
	Format        string
	Type          string
	VersionPolicy string
}

var (
	// ErrPermanent marks an error that another attempt cannot fix. An
	// error may wrap it next to its own message.
	ErrPermanent    = errors.New("permanent error")
	ErrNotFound     = errors.New("not found")
	ErrUnauthorized = errors.New("unauthorized")
)

type Client interface {
	Kind() Kind
	RepoInfo(ctx context.Context, repo string) (RepoInfo, error)
	ListVersion(ctx context.Context, g gav.GAV) ([]File, error)
	ReadSmall(ctx context.Context, path string, max int64) ([]byte, error)
	Stat(ctx context.Context, path string) (bool, string, error)
	Download(ctx context.Context, path string) (io.ReadCloser, int64, error)
	Upload(ctx context.Context, path string, r io.Reader, size int64) error
}

func FirstSHA1Token(data []byte) string {
	return sha1Token(data)
}

func lastSegment(p string) string {
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] == '/' {
			return p[i+1:]
		}
	}
	return p
}

type statusError struct {
	Code       int
	Status     string
	URL        string
	Body       string
	RetryAfter int
}

type StatusError = statusError

func (e *statusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("HTTP %d %s from %s: %s", e.Code, e.Status, e.URL, e.Body)
	}
	return fmt.Sprintf("HTTP %d %s from %s", e.Code, e.Status, e.URL)
}

func (e *statusError) Unwrap() error {
	switch e.Code {
	case 401, 403:
		return ErrUnauthorized
	case 404:
		return ErrNotFound
	}
	return nil
}

func (e *statusError) Retryable() bool {
	return e.Code == 408 || e.Code == 429 || e.Code >= 500
}
