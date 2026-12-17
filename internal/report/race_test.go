package report

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"nexus-copy-cli/internal/nexus"
	"nexus-copy-cli/internal/transfer"
)

// The engine reports from all of its workers at once. Run with -race.
func TestReporterConcurrentEvents(t *testing.T) {
	const workers, perWorker = 32, 52 // perWorker is a multiple of the four event kinds
	for _, quiet := range []bool{false, true} {
		r := New(io.Discard, quiet)
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				for i := 0; i < perWorker; i++ {
					item := &transfer.PlanItem{File: nexus.File{Path: fmt.Sprintf("p/%d/%d.jar", i, w)}}
					switch i % 4 {
					case 0:
						r.Copied(item, 10, time.Millisecond)
					case 1:
						r.Skipped(item)
					case 2:
						r.Failed(item, errors.New("boom"))
					default:
						r.Dropped(item)
					}
				}
			}(w)
		}
		wg.Wait()
		want := workers * perWorker / 4
		if r.copied != want || r.skipped != want || r.failed != want || r.dropped != want || r.bytes != int64(want*10) {
			t.Fatalf("quiet=%v: counters = copied %d, skipped %d, failed %d, dropped %d, bytes %d; want %d each",
				quiet, r.copied, r.skipped, r.failed, r.dropped, r.bytes, want)
		}
	}
}

func TestSummaryLinesAreWhole(t *testing.T) {
	// Lines of different events must not interleave inside one line.
	var mu sync.Mutex
	var lines []string
	sink := writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		lines = append(lines, string(p))
		return len(p), nil
	})
	r := New(sink, false)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				r.Copied(&transfer.PlanItem{File: nexus.File{Path: fmt.Sprintf("p/%d/%d.jar", i, j)}}, 1, time.Second)
			}
		}(i)
	}
	wg.Wait()
	for _, l := range lines {
		if strings.Count(l, "\n") != 1 || !strings.HasSuffix(l, "\n") {
			t.Fatalf("a write carried more than one line or no final newline: %q", l)
		}
		if !strings.HasPrefix(l, "COPIED  ") {
			t.Fatalf("unexpected line %q", l)
		}
	}
	if len(lines) != 16*200 {
		t.Fatalf("lines = %d, want %d", len(lines), 16*200)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
