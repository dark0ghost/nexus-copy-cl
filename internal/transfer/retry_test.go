package transfer

import (
	"context"
	"errors"
	"testing"
	"time"

	"nexus-copy-cli/internal/nexus"
)

func TestRetryableClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"not found", nexus.ErrNotFound, false},
		{"unauthorized", nexus.ErrUnauthorized, false},
		{"canceled", context.Canceled, false},
		{"503", &nexus.StatusError{Code: 503}, true},
		{"429", &nexus.StatusError{Code: 429}, true},
		{"408", &nexus.StatusError{Code: 408}, true},
		{"500", &nexus.StatusError{Code: 500}, true},
		{"400", &nexus.StatusError{Code: 400}, false},
		{"deadline", context.DeadlineExceeded, true},
		{"sha mismatch", &shaMismatch{Got: "a", Want: "b"}, true},
		{"wrapped sha mismatch", fmtWrap(&shaMismatch{Got: "a", Want: "b"}), true},
		{"generic", errors.New("boom"), true},
	}
	for _, c := range cases {
		if got := Retryable(c.err); got != c.want {
			t.Fatalf("%s: Retryable = %v, want %v", c.name, got, c.want)
		}
	}
}

func fmtWrap(err error) error {
	return errors.Join(errors.New("download failed"), err)
}

func TestRetrierRetries5xx(t *testing.T) {
	r := &Retrier{Max: 3, Base: time.Millisecond, MaxDelay: 5 * time.Millisecond}
	attempts := 0
	err := r.Do(context.Background(), func(ctx context.Context) error {
		attempts++
		if attempts < 3 {
			return &nexus.StatusError{Code: 503, Status: "503", URL: "fake"}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
}

func TestRetrierNoRetry4xx(t *testing.T) {
	r := &Retrier{Max: 3, Base: time.Millisecond, MaxDelay: 5 * time.Millisecond}
	attempts := 0
	err := r.Do(context.Background(), func(ctx context.Context) error {
		attempts++
		return errors.Join(errors.New("upload failed"), nexus.ErrUnauthorized)
	})
	if err == nil {
		t.Fatal("want error")
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1 (no retry)", attempts)
	}
}

func TestRetrierExhausted(t *testing.T) {
	r := &Retrier{Max: 2, Base: time.Millisecond, MaxDelay: 5 * time.Millisecond}
	attempts := 0
	want := &nexus.StatusError{Code: 503, Status: "503", URL: "fake"}
	err := r.Do(context.Background(), func(ctx context.Context) error {
		attempts++
		return want
	})
	if err == nil {
		t.Fatal("want error after exhausting retries")
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3 (1 + 2 retries)", attempts)
	}
}

func TestRetrierHonorsRetryAfter(t *testing.T) {
	r := &Retrier{Max: 2, Base: time.Second, MaxDelay: 30 * time.Second, Jitter: true}
	d := r.delay(0, 5*time.Second)
	if d < 5*time.Second || d > 6*time.Second {
		t.Fatalf("delay = %v, want ~5s (Retry-After must win over backoff)", d)
	}
	d2 := r.delay(0, 0)
	if d2 < 800*time.Millisecond || d2 > 1200*time.Millisecond {
		t.Fatalf("delay = %v, want ~1s with jitter ±20%%", d2)
	}
}

func TestRetrierStopsOnCancel(t *testing.T) {
	r := &Retrier{Max: 5, Base: 50 * time.Millisecond, MaxDelay: time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	attempts := 0
	err := r.Do(ctx, func(ctx context.Context) error {
		attempts++
		cancel()
		return &nexus.StatusError{Code: 503, Status: "503", URL: "fake"}
	})
	if err == nil {
		t.Fatal("want error after cancellation")
	}
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}
