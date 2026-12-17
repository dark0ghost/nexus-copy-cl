package transfer

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func newEngine(src, dst *fakeRepo, progress *fakeProgress, tempDir string) *Engine {
	return &Engine{
		Src:         src,
		Dst:         dst,
		Retrier:     &Retrier{Max: 2, Base: time.Millisecond, MaxDelay: 5 * time.Millisecond, Jitter: false},
		TempDir:     tempDir,
		Timeout:     10 * time.Second,
		Concurrency: 4,
		Progress:    progress,
	}
}

func planOf(items ...*PlanItem) *Plan {
	return &Plan{Items: items}
}

func TestEngineCopiesAndLimitsConcurrency(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	temp := fill(t)
	var items []*PlanItem
	for i := 0; i < 6; i++ {
		path := "com/example/lib-a/1.0.0/file" + string(rune('a'+i)) + ".jar"
		src.files[path] = []byte("content-" + path)
		items = append(items, mkItem(relGAV, path, "content-"+path, "rel"))
	}
	src.delay = 30 * time.Millisecond
	prog := newFakeProgress()
	e := newEngine(src, dst, prog, temp)
	e.Concurrency = 2
	stats := e.Run(context.Background(), planOf(items...))

	if stats.Copied != 6 || stats.Failed != 0 || stats.Skipped != 0 {
		t.Fatalf("stats = %+v, want 6 copied", stats)
	}
	if max := src.maxInflight; max > 2 {
		t.Fatalf("max inflight = %d, want <= 2 with concurrency 2", max)
	}
	for _, item := range items {
		if dst.files[item.File.Path] == nil {
			t.Fatalf("file %s not uploaded", item.File.Path)
		}
	}
}

func TestEngineConcurrencyRespected(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	temp := fill(t)
	var items []*PlanItem
	for i := 0; i < 8; i++ {
		path := "com/example/lib-a/1.0.0/batch" + string(rune('a'+i)) + ".jar"
		src.files[path] = []byte("c")
		items = append(items, mkItem(relGAV, path, "c", "rel"))
	}
	src.delay = 25 * time.Millisecond
	e := newEngine(src, dst, newFakeProgress(), temp)
	e.Concurrency = 3
	stats := e.Run(context.Background(), planOf(items...))
	if stats.Copied != 8 {
		t.Fatalf("stats = %+v", stats)
	}
	if max := src.maxInflight; max > 3 {
		t.Fatalf("max inflight = %d, want <= 3", max)
	}
	if max := src.maxInflight; max < 2 {
		t.Fatalf("max inflight = %d, want parallelism > 1", max)
	}
}

func TestEngineSkipsExisting(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	temp := fill(t)
	path := "com/example/lib-a/1.0.0/lib-a-1.0.0.jar"
	dst.files[path] = []byte("jar-content")
	item := mkItem(relGAV, path, "jar-content", "rel")
	prog := newFakeProgress()
	stats := newEngine(src, dst, prog, temp).Run(context.Background(), planOf(item))

	if stats.Skipped != 1 || stats.Copied != 0 {
		t.Fatalf("stats = %+v, want 1 skipped", stats)
	}
	if src.downloadCount(path) != 0 {
		t.Fatal("skipped file must not be downloaded from source")
	}
	if len(prog.skipped) != 1 {
		t.Fatalf("progress skipped = %v", prog.skipped)
	}
}

func TestEngineReuploadsDifferentContent(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	temp := fill(t)
	path := "com/example/lib-a/1.0.0/lib-a-1.0.0.jar"
	src.files[path] = []byte("jar-content")
	dst.files[path] = []byte("stale-content")
	item := mkItem(relGAV, path, "jar-content", "rel")
	stats := newEngine(src, dst, newFakeProgress(), temp).Run(context.Background(), planOf(item))

	if stats.Copied != 1 || stats.Skipped != 0 {
		t.Fatalf("stats = %+v, want 1 copied", stats)
	}
	if string(dst.files[path]) != "jar-content" {
		t.Fatalf("dest content = %q, want jar-content", dst.files[path])
	}
}

func TestEngineSkipsWithoutDestSHA(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	temp := fill(t)
	path := "com/example/lib-a/1.0.0/lib-a-1.0.0.jar"
	dst.files[path] = []byte("jar-content")
	dst.noSHA[path] = true
	item := mkItem(relGAV, path, "jar-content", "rel")
	stats := newEngine(src, dst, newFakeProgress(), temp).Run(context.Background(), planOf(item))

	if stats.Skipped != 1 {
		t.Fatalf("stats = %+v, want 1 skipped when dest sha1 unavailable", stats)
	}
}

func TestEngineOverwrite(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	temp := fill(t)
	path := "com/example/lib-a/1.0.0/lib-a-1.0.0.jar"
	src.files[path] = []byte("jar-content")
	dst.files[path] = []byte("jar-content")
	item := mkItem(relGAV, path, "jar-content", "rel")
	e := newEngine(src, dst, newFakeProgress(), temp)
	e.Overwrite = true
	stats := e.Run(context.Background(), planOf(item))

	if stats.Copied != 1 || stats.Skipped != 0 {
		t.Fatalf("stats = %+v, want 1 copied with overwrite", stats)
	}
}

func TestEngineSha1MismatchRetriedThenFailed(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	temp := fill(t)
	path := "com/example/lib-a/1.0.0/lib-a-1.0.0.jar"
	src.files[path] = []byte("corrupt-content")
	item := mkItem(relGAV, path, "jar-content", "rel")
	prog := newFakeProgress()
	stats := newEngine(src, dst, prog, temp).Run(context.Background(), planOf(item))

	if stats.Failed != 1 || stats.Copied != 0 {
		t.Fatalf("stats = %+v, want 1 failed", stats)
	}
	if n := src.downloadCount(path); n != 3 {
		t.Fatalf("downloads = %d, want 3 (1 + 2 retries)", n)
	}
	if dst.uploadCount(path) != 0 {
		t.Fatal("mismatched file must not be uploaded")
	}
	err := prog.failed[path]
	if err == nil || !strings.Contains(err.Error(), "sha1 mismatch") {
		t.Fatalf("failure must mention sha1 mismatch, got: %v", err)
	}
	entries, _ := os.ReadDir(temp)
	if len(entries) != 0 {
		t.Fatalf("temp dir must be empty, got %d entries", len(entries))
	}
}

func TestEngineOptionalDropped(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	temp := fill(t)
	path := "com/example/lib-a/1.0.0/lib-a-1.0.0.jar.sha1"
	item := mkItem(relGAV, path, "abc", "rel")
	item.Optional = true
	prog := newFakeProgress()
	stats := newEngine(src, dst, prog, temp).Run(context.Background(), planOf(item))

	if stats.Dropped != 1 || stats.Failed != 0 || stats.Copied != 0 {
		t.Fatalf("stats = %+v, want 1 dropped", stats)
	}
	if len(prog.dropped) != 1 {
		t.Fatalf("progress dropped = %v", prog.dropped)
	}
}

func TestEngineOptionalCopied(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	temp := fill(t)
	path := "com/example/lib-a/1.0.0/lib-a-1.0.0.jar.md5"
	src.files[path] = []byte("md5hex")
	item := mkItem(relGAV, path, "md5hex", "rel")
	item.Optional = true
	stats := newEngine(src, dst, newFakeProgress(), temp).Run(context.Background(), planOf(item))

	if stats.Copied != 1 {
		t.Fatalf("stats = %+v, want 1 copied", stats)
	}
	if string(dst.files[path]) != "md5hex" {
		t.Fatalf("dest content = %q, want md5hex", dst.files[path])
	}
}

func TestEngineUploadAuthAborts(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	temp := fill(t)
	paths := []string{"com/example/lib-a/1.0.0/one.jar", "com/example/lib-a/1.0.0/two.jar", "com/example/lib-a/1.0.0/three.jar"}
	var items []*PlanItem
	for i, p := range paths {
		src.files[p] = []byte("c")
		item := mkItem(relGAV, p, "c", "rel")
		if i == 0 {
			dst.upErrs[p] = 1
			dst.upStatus[p] = 401
		}
		items = append(items, item)
	}
	e := newEngine(src, dst, newFakeProgress(), temp)
	e.Concurrency = 1
	stats := e.Run(context.Background(), planOf(items...))

	if !stats.Aborted {
		t.Fatalf("stats = %+v, want aborted", stats)
	}
	if stats.Failed != 1 {
		t.Fatalf("failed = %d, want 1", stats.Failed)
	}
	if n := dst.uploadCount(paths[1]) + dst.uploadCount(paths[2]); n != 0 {
		t.Fatalf("remaining items must not be uploaded after auth failure, got %d uploads", n)
	}
	if src.downloadCount(paths[1])+src.downloadCount(paths[2]) != 0 {
		t.Fatal("remaining items must not be downloaded after auth failure")
	}
}

func TestEngineCancelCleansTemp(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	temp := fill(t)
	var items []*PlanItem
	for i := 0; i < 4; i++ {
		path := "com/example/lib-a/1.0.0/cancel" + string(rune('a'+i)) + ".jar"
		src.files[path] = []byte("content")
		items = append(items, mkItem(relGAV, path, "content", "rel"))
	}
	src.delay = 300 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	e := newEngine(src, dst, newFakeProgress(), temp)
	go func() {
		time.Sleep(80 * time.Millisecond)
		cancel()
	}()
	stats := e.Run(ctx, planOf(items...))

	if stats.Failed != 0 {
		t.Fatalf("cancelled files must not be counted as failed, stats = %+v", stats)
	}
	entries, _ := os.ReadDir(temp)
	if len(entries) != 0 {
		t.Fatalf("temp dir must be empty after cancel, got %d entries", len(entries))
	}
}

func TestEngineIsolatedFailure(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	temp := fill(t)
	bad := "com/example/lib-a/1.0.0/bad.jar"
	src.dlErrs[bad] = 100
	good := "com/example/lib-a/1.0.0/good.jar"
	src.files[good] = []byte("content")
	items := []*PlanItem{mkItem(relGAV, bad, "x", "rel"), mkItem(relGAV, good, "content", "rel")}
	prog := newFakeProgress()
	stats := newEngine(src, dst, prog, temp).Run(context.Background(), planOf(items...))

	if stats.Failed != 1 || stats.Copied != 1 {
		t.Fatalf("stats = %+v, want 1 failed + 1 copied", stats)
	}
	if !strings.Contains(prog.failed[bad].Error(), "503") {
		t.Fatalf("failure must mention the status, got: %v", prog.failed[bad])
	}
}

func TestEngineSnapshotRouting(t *testing.T) {
	src, dstRel, dstSnap := newFakeRepo(), newFakeRepo(), newFakeRepo()
	temp := fill(t)
	relPath := "com/example/lib-a/1.0.0/lib-a-1.0.0.jar"
	snapPath := "com/example/lib-a/1.0-SNAPSHOT/lib-a-1.0-SNAPSHOT.jar"
	src.files[relPath] = []byte("rel-content")
	src.files[snapPath] = []byte("snap-content")
	relItem := mkItem(relGAV, relPath, "rel-content", "rel")
	snapItem := mkItem(snapGAV, snapPath, "snap-content", "snap")
	e := newEngine(src, dstRel, newFakeProgress(), temp)
	e.DstSnapshot = dstSnap
	stats := e.Run(context.Background(), planOf(relItem, snapItem))

	if stats.Copied != 2 || stats.Failed != 0 {
		t.Fatalf("stats = %+v, want 2 copied", stats)
	}
	if dstRel.files[snapPath] != nil {
		t.Fatal("snapshot item must not be uploaded to the release destination")
	}
	if dstSnap.files[snapPath] == nil {
		t.Fatal("snapshot item must be uploaded to the snapshot destination")
	}
	if dstSnap.files[relPath] != nil {
		t.Fatal("release item must not be uploaded to the snapshot destination")
	}
}

func TestEngineUploadServerErrorRetried(t *testing.T) {
	src, dst := newFakeRepo(), newFakeRepo()
	temp := fill(t)
	path := "com/example/lib-a/1.0.0/lib-a-1.0.0.jar"
	src.files[path] = []byte("content")
	item := mkItem(relGAV, path, "content", "rel")
	dst.upErrs[path] = 1
	dst.upStatus[path] = 503
	stats := newEngine(src, dst, newFakeProgress(), temp).Run(context.Background(), planOf(item))

	if stats.Copied != 1 || stats.Failed != 0 {
		t.Fatalf("stats = %+v, want retry success", stats)
	}
	if n := dst.uploadCount(path); n != 2 {
		t.Fatalf("upload attempts = %d, want 2 (503 then success)", n)
	}
	if !dst.uploadStored(path) {
		t.Fatal("file must be stored after retry")
	}
}
