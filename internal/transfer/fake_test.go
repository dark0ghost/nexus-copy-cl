package transfer

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/nexus"
)

type fakeRepo struct {
	mu       sync.Mutex
	kind     nexus.Kind
	files    map[string][]byte
	noSHA    map[string]bool
	missing  map[string]bool
	listing  map[string][]nexus.File
	meta     map[string]string
	repos    map[string]nexus.RepoInfo
	policy   map[string]string
	dlErrs   map[string]int
	upErrs   map[string]int
	upStatus map[string]int
	delay    time.Duration

	downloads      map[string]int
	uploads        map[string]int
	uploadAttempts map[string]int
	inflight       int32
	maxInflight    int32
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		kind:           nexus.KindNexus3,
		files:          map[string][]byte{},
		noSHA:          map[string]bool{},
		missing:        map[string]bool{},
		listing:        map[string][]nexus.File{},
		meta:           map[string]string{},
		repos:          map[string]nexus.RepoInfo{},
		policy:         map[string]string{},
		dlErrs:         map[string]int{},
		upErrs:         map[string]int{},
		upStatus:       map[string]int{},
		downloads:      map[string]int{},
		uploads:        map[string]int{},
		uploadAttempts: map[string]int{},
	}
}

func (f *fakeRepo) Kind() nexus.Kind { return f.kind }

func (f *fakeRepo) RepoInfo(ctx context.Context, repo string) (nexus.RepoInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	info, ok := f.repos[repo]
	if !ok {
		return nexus.RepoInfo{}, fmt.Errorf("repository %q: %w", repo, nexus.ErrNotFound)
	}
	info.VersionPolicy = f.policy[repo]
	return info, nil
}

func (f *fakeRepo) ListVersion(ctx context.Context, g gav.GAV) ([]nexus.File, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	files, ok := f.listing[g.DirPath()]
	if !ok {
		return nil, fmt.Errorf("component %s: %w", g.String(), nexus.ErrNotFound)
	}
	out := make([]nexus.File, len(files))
	copy(out, files)
	return out, nil
}

func (f *fakeRepo) ReadSmall(ctx context.Context, path string, max int64) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if data, ok := f.meta[path]; ok {
		return []byte(data), nil
	}
	if strings.HasSuffix(path, ".sha1") {
		base := strings.TrimSuffix(path, ".sha1")
		if data, ok := f.files[base]; ok && !f.noSHA[path] {
			return []byte(hex.EncodeToString(sha1Sum(data))), nil
		}
		return nil, fmt.Errorf("path %s: %w", path, nexus.ErrNotFound)
	}
	if f.noSHA[path] {
		return nil, fmt.Errorf("path %s: %w", path, nexus.ErrNotFound)
	}
	if data, ok := f.files[path]; ok {
		return []byte(hex.EncodeToString(sha1Sum(data))), nil
	}
	if f.missing[path] {
		return nil, fmt.Errorf("path %s: %w", path, nexus.ErrNotFound)
	}
	return nil, fmt.Errorf("path %s: %w", path, nexus.ErrNotFound)
}

func sha1Sum(b []byte) []byte {
	h := sha1.Sum(b)
	return h[:]
}

func (f *fakeRepo) Stat(ctx context.Context, path string) (bool, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.missing[path] {
		return false, "", nil
	}
	if data, ok := f.files[path]; ok {
		if f.noSHA[path] {
			return true, "", nil
		}
		return true, hex.EncodeToString(sha1Sum(data)), nil
	}
	return false, "", nil
}

func (f *fakeRepo) Download(ctx context.Context, path string) (io.ReadCloser, int64, error) {
	cur := atomic.AddInt32(&f.inflight, 1)
	for {
		max := atomic.LoadInt32(&f.maxInflight)
		if cur <= max || atomic.CompareAndSwapInt32(&f.maxInflight, max, cur) {
			break
		}
	}
	defer atomic.AddInt32(&f.inflight, -1)
	if f.delay > 0 {
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-time.After(f.delay):
		}
	}
	f.mu.Lock()
	f.downloads[path]++
	errs := f.dlErrs[path]
	if errs > 0 {
		f.dlErrs[path] = errs - 1
		f.mu.Unlock()
		return nil, 0, &nexus.StatusError{Code: 503, Status: "503 Service Unavailable", URL: "fake://" + path}
	}
	data, ok := f.files[path]
	f.mu.Unlock()
	if !ok {
		return nil, 0, fmt.Errorf("path %s: %w", path, nexus.ErrNotFound)
	}
	return io.NopCloser(bytes.NewReader(data)), int64(len(data)), nil
}

func (f *fakeRepo) Upload(ctx context.Context, path string, r io.Reader, size int64) error {
	body, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploadAttempts[path]++
	if n := f.upErrs[path]; n > 0 {
		f.upErrs[path] = n - 1
		code := f.upStatus[path]
		if code == 0 {
			code = 503
		}
		return &nexus.StatusError{Code: code, Status: fmt.Sprintf("%d", code), URL: "fake://" + path}
	}
	f.files[path] = body
	f.uploads[path]++
	return nil
}

func (f *fakeRepo) uploadCount(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.uploadAttempts[path]
}

func (f *fakeRepo) uploadStored(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.uploads[path] > 0
}

func (f *fakeRepo) downloadCount(path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.downloads[path]
}

type fakeProgress struct {
	mu      sync.Mutex
	copied  []string
	skipped []string
	failed  map[string]error
	dropped []string
}

func newFakeProgress() *fakeProgress {
	return &fakeProgress{failed: map[string]error{}}
}

func (p *fakeProgress) Copied(item *PlanItem, _ int64, _ time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.copied = append(p.copied, item.File.Path)
}

func (p *fakeProgress) Skipped(item *PlanItem) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.skipped = append(p.skipped, item.File.Path)
}

func (p *fakeProgress) Failed(item *PlanItem, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.failed[item.File.Path] = err
}

func (p *fakeProgress) Dropped(item *PlanItem) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dropped = append(p.dropped, item.File.Path)
}

func mkItem(g gav.GAV, path string, content string, destRepo string, opts ...func(*PlanItem)) *PlanItem {
	item := &PlanItem{
		GAV:      g,
		File:     nexus.File{Path: path, Size: int64(len(content)), SHA1: hex.EncodeToString(sha1Sum([]byte(content)))},
		DestRepo: destRepo,
	}
	for _, o := range opts {
		o(item)
	}
	return item
}

func fill(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}
