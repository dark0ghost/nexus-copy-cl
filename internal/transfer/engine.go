package transfer

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"nexus-copy-cli/internal/nexus"
)

type Progress interface {
	Copied(item *PlanItem, size int64, d time.Duration)
	Skipped(item *PlanItem)
	Failed(item *PlanItem, err error)
	Dropped(item *PlanItem)
}

type Stats struct {
	Copied      int
	CopiedBytes int64
	Skipped     int
	Failed      int
	Dropped     int
	Cancelled   int
	Aborted     bool
}

type Engine struct {
	Src         nexus.Client
	Dst         nexus.Client
	DstSnapshot nexus.Client
	Retrier     *Retrier
	TempDir     string
	Timeout     time.Duration
	Concurrency int
	Overwrite   bool
	Progress    Progress
}

func (e *Engine) dstFor(item *PlanItem) nexus.Client {
	if item.GAV.IsSnapshot() && e.DstSnapshot != nil {
		return e.DstSnapshot
	}
	return e.Dst
}

func (e *Engine) Run(ctx context.Context, plan *Plan) Stats {
	if e.Retrier == nil {
		e.Retrier = DefaultRetrier(3)
	}
	if e.Timeout <= 0 {
		e.Timeout = 30 * time.Minute
	}
	if e.Concurrency < 1 {
		e.Concurrency = 1
	}
	var stats Stats
	var mu sync.Mutex
	var abort atomic.Bool

	fail := func(item *PlanItem, err error) {
		mu.Lock()
		defer mu.Unlock()
		if errors.Is(err, context.Canceled) {
			stats.Cancelled++
			return
		}
		stats.Failed++
		item.Err = err
		if e.Progress != nil {
			e.Progress.Failed(item, err)
		}
		if errors.Is(err, nexus.ErrUnauthorized) {
			abort.Store(true)
			stats.Aborted = true
		}
	}

	jobs := make(chan *PlanItem)
	var wg sync.WaitGroup
	feedDone := make(chan struct{})
	go func() {
		defer close(feedDone)
		defer close(jobs)
		for _, item := range plan.Items {
			if abort.Load() {
				continue
			}
			select {
			case jobs <- item:
			case <-ctx.Done():
				return
			}
		}
	}()
	for w := 0; w < e.Concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range jobs {
				if abort.Load() || ctx.Err() != nil {
					continue
				}
				e.process(ctx, item, fail, &stats, &mu)
			}
		}()
	}
	<-feedDone
	wg.Wait()
	return stats
}

func (e *Engine) process(ctx context.Context, item *PlanItem, fail func(*PlanItem, error), stats *Stats, mu *sync.Mutex) {
	pctx, cancel := context.WithTimeout(ctx, e.Timeout)
	defer cancel()
	dst := e.dstFor(item)
	if !e.Overwrite {
		var exists bool
		var sha string
		err := e.Retrier.Do(pctx, func(ctx context.Context) error {
			var err error
			exists, sha, err = dst.Stat(ctx, item.File.Path)
			return err
		})
		if err != nil {
			fail(item, err)
			return
		}
		if exists && (sha == "" || item.File.SHA1 == "" || sha == item.File.SHA1) {
			mu.Lock()
			stats.Skipped++
			mu.Unlock()
			if e.Progress != nil {
				e.Progress.Skipped(item)
			}
			return
		}
	}
	tmp, size, err := e.downloadVerified(pctx, item)
	if err != nil {
		if item.Optional && errors.Is(err, nexus.ErrNotFound) {
			mu.Lock()
			stats.Dropped++
			mu.Unlock()
			if e.Progress != nil {
				e.Progress.Dropped(item)
			}
			return
		}
		fail(item, err)
		return
	}
	defer os.Remove(tmp)
	started := time.Now()
	err = e.Retrier.Do(pctx, func(ctx context.Context) error {
		f, ferr := os.Open(tmp)
		if ferr != nil {
			return ferr
		}
		defer f.Close()
		return dst.Upload(ctx, item.File.Path, f, size)
	})
	if err != nil {
		fail(item, err)
		return
	}
	mu.Lock()
	stats.Copied++
	stats.CopiedBytes += size
	mu.Unlock()
	if e.Progress != nil {
		e.Progress.Copied(item, size, time.Since(started))
	}
}

func (e *Engine) downloadVerified(ctx context.Context, item *PlanItem) (string, int64, error) {
	var tmpPath string
	var size int64
	err := e.Retrier.Do(ctx, func(ctx context.Context) error {
		if tmpPath != "" {
			os.Remove(tmpPath)
			tmpPath = ""
		}
		rc, _, err := e.Src.Download(ctx, item.File.Path)
		if err != nil {
			return err
		}
		defer rc.Close()
		tf, terr := os.CreateTemp(e.TempDir, "nxcopy-*")
		if terr != nil {
			return &diskError{Err: terr}
		}
		tmpPath = tf.Name()
		h := sha1.New()
		_, err = io.Copy(io.MultiWriter(tf, h), rc)
		if err != nil {
			tf.Close()
			if isDiskError(err) {
				return &diskError{Err: err}
			}
			return err
		}
		if err := tf.Close(); err != nil {
			if isDiskError(err) {
				return &diskError{Err: err}
			}
			return err
		}
		if item.File.SHA1 != "" {
			got := hex.EncodeToString(h.Sum(nil))
			if got != item.File.SHA1 {
				return &shaMismatch{Got: got, Want: item.File.SHA1}
			}
		}
		size = item.File.Size
		if size <= 0 {
			if fi, ferr := os.Stat(tmpPath); ferr == nil {
				size = fi.Size()
			}
		}
		return nil
	})
	if err != nil {
		if tmpPath != "" {
			os.Remove(tmpPath)
		}
		return "", 0, err
	}
	return tmpPath, size, nil
}

func isDiskError(err error) bool {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Op == "write" || pe.Op == "close"
	}
	return false
}

// diskError is a failure to write the temp file: the disk is full or went
// away. Another attempt runs into the same disk, so it is permanent.
type diskError struct {
	Err error
}

func (e *diskError) Error() string {
	return "cannot write temp file: " + e.Err.Error()
}

func (e *diskError) Unwrap() error {
	return e.Err
}

func (e *diskError) Is(target error) bool {
	return target == nexus.ErrPermanent
}
