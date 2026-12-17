package report

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"nexus-copy-cli/internal/transfer"
)

type Reporter struct {
	mu    sync.Mutex
	w     io.Writer
	quiet bool
	start time.Time

	copied, skipped, failed, dropped int
	bytes                            int64
}

func New(w io.Writer, quiet bool) *Reporter {
	return &Reporter{w: w, quiet: quiet, start: time.Now()}
}

func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func (r *Reporter) Copied(item *transfer.PlanItem, size int64, d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.copied++
	r.bytes += size
	if !r.quiet {
		fmt.Fprintf(r.w, "COPIED  %s (%s, %s)\n", item.File.Path, HumanBytes(size), d.Round(time.Millisecond))
	}
}

func (r *Reporter) Skipped(item *transfer.PlanItem) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.skipped++
	if !r.quiet {
		fmt.Fprintf(r.w, "SKIPPED %s\n", item.File.Path)
	}
}

func (r *Reporter) Failed(item *transfer.PlanItem, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failed++
	fmt.Fprintf(r.w, "FAILED  %s: %v\n", item.File.Path, err)
}

func (r *Reporter) Dropped(item *transfer.PlanItem) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dropped++
}

func (r *Reporter) GAVFailed(gav string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failed++
	fmt.Fprintf(r.w, "FAILED  %s: %v\n", gav, err)
}

func (r *Reporter) Message(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(r.w, strings.TrimRight(format, "\n")+"\n", args...)
}

func (r *Reporter) Summary() {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(r.w, "copied: %d (%s), skipped: %d, failed: %d, duration: %s\n",
		r.copied, HumanBytes(r.bytes), r.skipped, r.failed, time.Since(r.start).Round(time.Millisecond))
}
