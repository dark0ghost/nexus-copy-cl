package report

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/nexus"
	"nexus-copy-cli/internal/transfer"
)

var benchSink int

func benchItems(n int) []*transfer.PlanItem {
	items := make([]*transfer.PlanItem, n)
	for i := range items {
		items[i] = &transfer.PlanItem{
			GAV:      gav.GAV{GroupID: "com.example.commons", ArtifactID: "commons-lib", Version: "1.2.3"},
			File:     nexus.File{Path: fmt.Sprintf("com/example/commons/commons-lib/1.2.3/commons-lib-1.2.3-%03d.jar", i), Size: 1536 + int64(i)},
			DestRepo: "maven-releases",
		}
	}
	return items
}

// benchEvents feeds 1000 events (700 copied, 200 skipped, 50 failed, 50 dropped)
// to a fresh reporter, like a full copy run would.
func benchEvents(w io.Writer, quiet bool, items []*transfer.PlanItem, out *bytes.Buffer) {
	r := New(w, quiet)
	if out != nil {
		out.Reset()
	}
	for i, it := range items {
		switch {
		case i%2 == 0:
			r.Copied(it, it.File.Size, 12*time.Millisecond+time.Duration(i)*time.Microsecond)
		case i%4 == 1:
			r.Skipped(it)
		case i%20 == 19:
			r.Failed(it, errors.New("sha1 mismatch: got 0000, want 1111"))
		default:
			r.Dropped(it)
		}
	}
	r.Summary()
	benchSink = r.copied + r.skipped + r.failed + r.dropped
}

func BenchmarkReporter1000Events(b *testing.B) {
	items := benchItems(1000)
	var buf bytes.Buffer
	b.Run("Discard", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchEvents(io.Discard, false, items, nil)
		}
	})
	b.Run("Buffer", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchEvents(&buf, false, items, &buf)
		}
	})
	b.Run("DiscardQuiet", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchEvents(io.Discard, true, items, nil)
		}
	})
}

func BenchmarkHumanBytes(b *testing.B) {
	sizes := []int64{0, 999, 1536, 5 * 1024 * 1024, 3 * 1024 * 1024 * 1024, 1 << 40}
	var s string
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		s = HumanBytes(sizes[i%len(sizes)])
	}
	_ = s
}
