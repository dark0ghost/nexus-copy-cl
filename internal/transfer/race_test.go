package transfer

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/nexus"
)

// The tests in this file exist for the race detector: they put many goroutines
// on the paths the engine runs in parallel. Run them with -race.

// snapshotGAVs returns n SNAPSHOT GAVs over artifacts distinct artifacts, with
// several versions per artifact.
func snapshotGAVs(n, artifacts int) []gav.GAV {
	gs := make([]gav.GAV, 0, n)
	for i := 0; i < n; i++ {
		gs = append(gs, gav.GAV{
			GroupID:    "org.example",
			ArtifactID: fmt.Sprintf("lib-%d", i%artifacts),
			Version:    fmt.Sprintf("%d.0-SNAPSHOT", i/artifacts+1),
		})
	}
	return gs
}

// addSnapshotWithoutMetadata fills the source with a snapshot version whose
// current build is told by the file names only.
func addSnapshotWithoutMetadata(src *fakeRepo, g gav.GAV) {
	dir := g.DirPath()
	base := g.ArtifactID + "-" + g.Version
	ts := g.ArtifactID + "-" + g.Version[:len(g.Version)-len("-SNAPSHOT")] + "-20261215.101500-7"
	old := g.ArtifactID + "-" + g.Version[:len(g.Version)-len("-SNAPSHOT")] + "-20261214.090000-6"
	src.listing[dir] = []nexus.File{
		{Path: dir + "/" + ts + ".jar", Size: 7},
		{Path: dir + "/" + base + ".jar", Size: 7},
		{Path: dir + "/" + old + ".jar", Size: 7},
	}
	src.files[dir+"/"+ts+".jar"] = []byte("current")
	src.files[dir+"/"+base+".jar"] = []byte("current")
	src.files[dir+"/"+old+".jar"] = []byte("stale!!")
}

func TestResolveAllConcurrentSnapshotsWithoutMetadata(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	gs := snapshotGAVs(240, 80)
	for _, g := range gs {
		addSnapshotWithoutMetadata(src, g)
	}
	dest := Dest{Client: dst, Repo: "rel"}

	// Each artifact:version gets its own entry in the regex cache of the
	// snapshot package, and every entry is shared by several goroutines.
	plan, err := ResolveAll(context.Background(), src, gs, dest, 32)
	if err != nil {
		t.Fatalf("ResolveAll: %v", err)
	}
	if len(plan.GAVErrors) != 0 {
		t.Fatalf("GAVErrors = %+v", plan.GAVErrors)
	}
	// The stale build of every version must be left out.
	for _, it := range plan.Items {
		if strings.Contains(it.File.Name(), "20261214") {
			t.Fatalf("stale build %s was planned", it.File.Path)
		}
	}
	// Per GAV: the timestamped jar, the base-named jar, and a .sha1 and a .md5
	// item for each.
	if want := len(gs) * 6; len(plan.Items) != want {
		t.Fatalf("items = %d, want %d", len(plan.Items), want)
	}
}

func TestResolveAllConcurrentReleasesAndErrors(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	var gs []gav.GAV
	for i := 0; i < 120; i++ {
		g := gav.GAV{GroupID: "org.example", ArtifactID: fmt.Sprintf("rel-%d", i), Version: "1.0.0"}
		dir := g.DirPath()
		switch i % 3 {
		case 0: // resolvable
			src.listing[dir] = []nexus.File{{Path: dir + "/" + g.ArtifactID + "-1.0.0.jar", Size: 3}}
			src.files[dir+"/"+g.ArtifactID+"-1.0.0.jar"] = []byte("jar")
		case 1: // missing on the source
		default: // a snapshot without metadata, resolved from names
			g.Version = "2.0-SNAPSHOT"
			addSnapshotWithoutMetadata(src, g)
		}
		gs = append(gs, g)
	}
	dest := Dest{Client: dst, Repo: "rel"}

	plan, err := ResolveAll(context.Background(), src, gs, dest, 32)
	if err != nil {
		t.Fatalf("ResolveAll: %v", err)
	}
	if len(plan.GAVErrors) != 40 {
		t.Fatalf("GAVErrors = %d, want 40", len(plan.GAVErrors))
	}
	// Errors and items stay attached to their GAV, whatever goroutine resolved them.
	for _, ge := range plan.GAVErrors {
		if ge.GAV.Version != "1.0.0" || ge.GAV.ArtifactID == "" {
			t.Fatalf("misattributed error %+v", ge)
		}
	}
	for _, it := range plan.Items {
		if it.GAV.ArtifactID == "" || it.DestRepo != "rel" {
			t.Fatalf("misattributed item %+v", it)
		}
	}
}

func TestEngineConcurrentWorkers(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	var items []*PlanItem
	for i := 0; i < 300; i++ {
		path := fmt.Sprintf("com/example/lib-%d/1.0.0/lib-%d-1.0.0.jar", i%40, i)
		content := fmt.Sprintf("content-%d", i)
		src.files[path] = []byte(content)
		items = append(items, mkItem(gav.GAV{GroupID: "com.example", ArtifactID: fmt.Sprintf("lib-%d", i%40), Version: "1.0.0"}, path, content, "rel"))
	}
	progress := newFakeProgress()
	e := newEngine(src, dst, progress, t.TempDir())
	e.Concurrency = 32

	stats := e.Run(context.Background(), planOf(items...))
	if stats.Copied != len(items) || stats.Failed != 0 || stats.Cancelled != 0 {
		t.Fatalf("stats = %+v, want %d copied", stats, len(items))
	}
	for _, it := range items {
		if got := string(dst.files[it.File.Path]); got != string(src.files[it.File.Path]) {
			t.Fatalf("%s on destination = %q", it.File.Path, got)
		}
	}
	if got := len(dst.uploads); got != len(items) {
		t.Fatalf("uploads = %d, want %d", got, len(items))
	}
}

func TestEngineConcurrentAbortAndCancel(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int // upload status on the destination; 0 for cancel
	}{
		{name: "unauthorized", status: 403},
		{name: "cancel", status: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, dst := newFakeRepo(), newFakeRepo()
			var items []*PlanItem
			for i := 0; i < 200; i++ {
				path := fmt.Sprintf("com/example/lib-%d/1.0.0/lib-%d-1.0.0.jar", i, i)
				src.files[path] = []byte("content")
				items = append(items, mkItem(relGAV, path, "content", "rel"))
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			e := newEngine(src, dst, newFakeProgress(), t.TempDir())
			e.Concurrency = 32
			if tc.status != 0 {
				for _, it := range items {
					dst.upErrs[it.File.Path] = 1
					dst.upStatus[it.File.Path] = tc.status
				}
			}
			go func() {
				if tc.status == 0 {
					cancel()
				}
			}()
			stats := e.Run(ctx, planOf(items...))
			if tc.status != 0 && !stats.Aborted {
				t.Fatalf("stats = %+v, want Aborted", stats)
			}
			if stats.Copied+stats.Failed+stats.Cancelled > len(items) {
				t.Fatalf("stats = %+v count more files than planned (%d)", stats, len(items))
			}
			// The abort and the cancel flags are plain reads of shared state:
			// every worker must see the same run.
			if tc.status == 0 && stats.Failed != 0 {
				t.Fatalf("cancelled run must not report failures, stats = %+v", stats)
			}
		})
	}
}

func TestConcurrentRetrierAndReportAreSafe(t *testing.T) {
	// Retrier is shared by all workers of an engine.
	r := DefaultRetrier(1)
	r.Base = time.Millisecond
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			n := 0
			_ = r.Do(context.Background(), func(context.Context) error {
				n++
				if n == 1 && i%2 == 0 {
					return fmt.Errorf("temporary")
				}
				return nil
			})
		}(i)
	}
	wg.Wait()
}

// A full disk and a missing disk do not recover in a second: their errors
// are reported at once instead of after the retries.
func TestEngineDoesNotRetryDiskErrors(t *testing.T) {
	src := newFakeRepo()
	var items []*PlanItem
	for i := 0; i < 3; i++ {
		path := fmt.Sprintf("com/example/lib/1.0.0/lib-%d-1.0.0.jar", i)
		src.files[path] = []byte("content")
		items = append(items, mkItem(relGAV, path, "content", "rel"))
	}
	e := newEngine(src, newFakeRepo(), newFakeProgress(), filepath.Join(t.TempDir(), "missing"))
	started := time.Now()
	stats := e.Run(context.Background(), planOf(items...))
	if stats.Failed != len(items) || stats.Copied != 0 {
		t.Fatalf("stats = %+v", stats)
	}
	if took := time.Since(started); took > 2*time.Second {
		t.Fatalf("disk errors took %s: they must not be retried", took)
	}
	for _, it := range items {
		if !errors.Is(it.Err, nexus.ErrPermanent) {
			t.Fatalf("error of %s = %v, want a permanent error", it.File.Path, it.Err)
		}
	}
	if Retryable(&diskError{Err: errors.New("no space left on device")}) {
		t.Fatal("a disk error must not be retryable")
	}
}
