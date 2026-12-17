package transfer

import (
	"context"
	"errors"
	"math/rand/v2"
	"net"
	"time"

	"nexus-copy-cli/internal/nexus"
)

type Retrier struct {
	Max      int
	Base     time.Duration
	MaxDelay time.Duration
	Jitter   bool
}

func DefaultRetrier(retries int) *Retrier {
	return &Retrier{Max: retries, Base: time.Second, MaxDelay: 30 * time.Second, Jitter: true}
}

type shaMismatch struct {
	Got  string
	Want string
}

func (e *shaMismatch) Error() string {
	return "sha1 mismatch: got " + e.Got + ", want " + e.Want
}

func Retryable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, nexus.ErrNotFound) || errors.Is(err, nexus.ErrUnauthorized) || errors.Is(err, nexus.ErrPermanent) {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	var se *nexus.StatusError
	if errors.As(err, &se) {
		return se.Retryable()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	var sm *shaMismatch
	if errors.As(err, &sm) {
		return true
	}
	return true
}

func RetryAfter(err error) time.Duration {
	var se *nexus.StatusError
	if errors.As(err, &se) && se.RetryAfter > 0 {
		return time.Duration(se.RetryAfter) * time.Second
	}
	return 0
}

func (r *Retrier) Do(ctx context.Context, fn func(context.Context) error) error {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := fn(ctx)
		if err == nil {
			return nil
		}
		if !Retryable(err) {
			return err
		}
		if attempt >= r.Max {
			return err
		}
		if cerr := ctx.Err(); cerr != nil {
			return cerr
		}
		delay := r.delay(attempt, RetryAfter(err))
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (r *Retrier) delay(attempt int, retryAfter time.Duration) time.Duration {
	d := r.Base << attempt
	if d <= 0 || d > r.MaxDelay {
		d = r.MaxDelay
	}
	if r.Jitter {
		d = time.Duration(float64(d) * (0.8 + 0.4*rand.Float64()))
	}
	if retryAfter > d {
		d = retryAfter
	}
	return d
}
