package nexus

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// The tests in this file share one client between many goroutines, as the
// engine does. Run with -race.

// listable answers every components request with the same fixture: one GAV,
// wherever it is asked for.
func listable(t *testing.T) func(*http.Request) (int, string, bool) {
	body := fixture(t, "nexus3_components.json")
	return func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/rest/v1/components" {
			return 200, body, true
		}
		return 0, "", false
	}
}

// One client detects the Nexus version on its first call. Here the first
// calls happen in 64 goroutines at once.
func TestConcurrentFirstUseDetectsOnce(t *testing.T) {
	f, srv := newFake(t, 200, 404)
	f.onGet = listable(t)
	cl := New(srv.URL, "repo", KindAuto, "u", "p", srv.Client(), nil)

	const workers = 64
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := cl.ListVersion(context.Background(), gav1); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if n := f.hitCount("GET", "/service/rest/v1/status"); n != 1 {
		t.Fatalf("status probed %d times, want once", n)
	}
	if cl.Kind() != KindNexus3 {
		t.Fatalf("Kind = %q", cl.Kind())
	}
}

func TestConcurrentReadAndUpload(t *testing.T) {
	f, srv := newFake(t, 200, 404)
	f.onGet = listable(t)
	cl := New(srv.URL, "repo", KindAuto, "u", "p", srv.Client(), nil)
	ctx := context.Background()

	const workers, perWorker = 16, 10
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker*3)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				path := fmt.Sprintf("com/example/lib-%d/1.0/lib-%d-1.0.jar", w, i)
				body := fmt.Sprintf("content-%d-%d", w, i)
				if err := cl.Upload(ctx, path, strings.NewReader(body), int64(len(body))); err != nil {
					errs <- fmt.Errorf("Upload: %w", err)
				}
				if exists, _, err := cl.Stat(ctx, path); err != nil || !exists {
					errs <- fmt.Errorf("Stat(%s) = %v, %v", path, exists, err)
				}
				rc, _, err := cl.Download(ctx, path)
				if err != nil {
					errs <- fmt.Errorf("Download: %w", err)
					continue
				}
				got, err := io.ReadAll(rc)
				rc.Close()
				if err != nil || string(got) != body {
					errs <- fmt.Errorf("Download(%s) = %q, %v", path, got, err)
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
