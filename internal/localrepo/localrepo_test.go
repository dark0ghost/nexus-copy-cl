package localrepo

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/nexus"
	"nexus-copy-cli/internal/snapshot"
	"nexus-copy-cli/internal/transfer"
)

// newRepo creates a repository with the given files.
func newRepo(t *testing.T, files map[string]string) *Repo {
	t.Helper()
	root := t.TempDir()
	for p, body := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func mustGAV(t *testing.T, s string) gav.GAV {
	t.Helper()
	g, err := gav.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func readFile(t *testing.T, root, p string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return string(data)
}

const metaXML = `<?xml version="1.0"?>
<metadata><versioning><snapshot><timestamp>20261215.101500</timestamp><buildNumber>7</buildNumber></snapshot>
<snapshotVersions><snapshotVersion><extension>jar</extension><value>1.0-20261215.101500-7</value></snapshotVersion></snapshotVersions></versioning></metadata>`

const releaseDir = "com/example/lib-a/1.0.0"
const snapshotDir = "com/example/lib-a/1.0-SNAPSHOT"

func releaseFiles() map[string]string {
	return map[string]string{
		releaseDir + "/lib-a-1.0.0.jar":                        "jar",
		releaseDir + "/lib-a-1.0.0.pom":                        "pom",
		releaseDir + "/lib-a-1.0.0.jar.sha1":                   "sha",
		releaseDir + "/lib-a-1.0.0.jar.lastUpdated":            "marker of a failed download",
		releaseDir + "/maven-metadata-central.xml":             "per-repository metadata",
		releaseDir + "/resolver-status.properties":             "maven bookkeeping",
		releaseDir + "/lib-a-1.0.0.jar.part.lock":              "partial download",
		releaseDir + "/lib-a-1.0.0-sources.jar":                "sources",
		releaseDir + "/lib-a-1.0.0-sources.jar.lastUpdated":    "",
		releaseDir + "/lib-a-1.0.0-javadoc.jar.notlisted.skip": "",
	}
}

func TestListVersion(t *testing.T) {
	r := newRepo(t, releaseFiles())
	files, err := r.ListVersion(context.Background(), mustGAV(t, "com.example:lib-a:1.0.0"))
	if err != nil {
		t.Fatalf("ListVersion: %v", err)
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, strings.TrimPrefix(f.Path, releaseDir+"/"))
		if f.Name() == "lib-a-1.0.0.jar" && f.Size != 3 {
			t.Fatalf("size of lib-a-1.0.0.jar = %d, want 3", f.Size)
		}
	}
	want := "lib-a-1.0.0-javadoc.jar.notlisted.skip,lib-a-1.0.0-sources.jar,lib-a-1.0.0.jar,lib-a-1.0.0.jar.sha1,lib-a-1.0.0.pom"
	if got := strings.Join(paths, ","); got != want {
		t.Fatalf("listing = %s, want %s", got, want)
	}
}

func TestListVersionNotFound(t *testing.T) {
	r := newRepo(t, releaseFiles())
	_, err := r.ListVersion(context.Background(), mustGAV(t, "com.example:lib-a:2.0.0"))
	if !errors.Is(err, nexus.ErrNotFound) {
		t.Fatalf("ListVersion of a missing version: error = %v, want ErrNotFound", err)
	}
	empty := newRepo(t, nil)
	if err := os.MkdirAll(filepath.Join(empty.Root, "com/example/empty/1.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = empty.ListVersion(context.Background(), mustGAV(t, "com.example:empty:1.0"))
	if !errors.Is(err, nexus.ErrNotFound) {
		t.Fatalf("ListVersion of an empty version directory: error = %v, want ErrNotFound", err)
	}
}

func TestSnapshotPlan(t *testing.T) {
	r := newRepo(t, map[string]string{
		snapshotDir + "/maven-metadata.xml":              metaXML,
		snapshotDir + "/lib-a-1.0-SNAPSHOT.jar":          "snap",
		snapshotDir + "/lib-a-1.0-20261215.101500-7.jar": "current",
		snapshotDir + "/lib-a-1.0-20261214.090000-6.jar": "stale",
	})
	g := mustGAV(t, "com.example:lib-a:1.0-SNAPSHOT")
	listing, err := r.ListVersion(context.Background(), g)
	if err != nil {
		t.Fatalf("ListVersion: %v", err)
	}
	data, err := r.ReadSmall(context.Background(), snapshotDir+"/maven-metadata.xml", 0)
	if err != nil {
		t.Fatalf("ReadSmall: %v", err)
	}
	meta, err := snapshot.Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var names []string
	for _, f := range snapshot.Select(g, listing, meta, true) {
		names = append(names, f.Name())
	}
	// The stale timestamped build is left out.
	slices.Sort(names)
	want := "lib-a-1.0-20261215.101500-7.jar,lib-a-1.0-SNAPSHOT.jar,maven-metadata.xml"
	if got := strings.Join(names, ","); got != want {
		t.Fatalf("selected = %s, want %s", got, want)
	}
}

func TestReadSmallAndStat(t *testing.T) {
	r := newRepo(t, map[string]string{releaseDir + "/lib-a-1.0.0.jar": "jar"})
	ctx := context.Background()

	data, err := r.ReadSmall(ctx, releaseDir+"/lib-a-1.0.0.jar", 0)
	if err != nil || string(data) != "jar" {
		t.Fatalf("ReadSmall = %q, %v", data, err)
	}
	if _, err := r.ReadSmall(ctx, releaseDir+"/missing", 0); !errors.Is(err, nexus.ErrNotFound) {
		t.Fatalf("ReadSmall of a missing file: error = %v, want ErrNotFound", err)
	}

	exists, sha, err := r.Stat(ctx, releaseDir+"/lib-a-1.0.0.jar")
	if err != nil || !exists || sha != sha1Of("jar") {
		t.Fatalf("Stat = %v, %q, %v", exists, sha, err)
	}
	exists, sha, err = r.Stat(ctx, releaseDir+"/missing")
	if err != nil || exists || sha != "" {
		t.Fatalf("Stat of a missing file = %v, %q, %v", exists, sha, err)
	}
}

func TestDownload(t *testing.T) {
	r := newRepo(t, map[string]string{releaseDir + "/lib-a-1.0.0.jar": "jar"})
	rc, size, err := r.Download(context.Background(), releaseDir+"/lib-a-1.0.0.jar")
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	defer rc.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(rc); err != nil {
		t.Fatalf("read: %v", err)
	}
	if buf.String() != "jar" || size != 3 {
		t.Fatalf("Download = %q, %d", buf.String(), size)
	}
	if _, _, err := r.Download(context.Background(), releaseDir+"/missing"); !errors.Is(err, nexus.ErrNotFound) {
		t.Fatalf("Download of a missing file: error = %v, want ErrNotFound", err)
	}
}

func TestUpload(t *testing.T) {
	r := newRepo(t, nil)
	p := "com/example/new/1.0/new-1.0.jar"
	if err := r.Upload(context.Background(), p, strings.NewReader("body"), 4); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if got := readFile(t, r.Root, p); got != "body" {
		t.Fatalf("uploaded content = %q", got)
	}
	info, err := os.Stat(filepath.Join(r.Root, filepath.FromSlash(p)))
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("uploaded file mode = %v, %v", info, err)
	}
	// No temp file is left behind.
	entries, err := os.ReadDir(filepath.Join(r.Root, "com/example/new/1.0"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("directory after upload = %v, %v", entries, err)
	}

	// Upload replaces an existing file.
	if err := r.Upload(context.Background(), p, strings.NewReader("replaced"), 8); err != nil {
		t.Fatalf("Upload over an existing file: %v", err)
	}
	if got := readFile(t, r.Root, p); got != "replaced" {
		t.Fatalf("replaced content = %q", got)
	}
}

func TestUploadDoesNotEscapeRoot(t *testing.T) {
	r := newRepo(t, nil)
	err := r.Upload(context.Background(), "../../escaped.jar", strings.NewReader("x"), 1)
	if err != nil {
		t.Fatalf("Upload of a cleaned path: %v", err)
	}
	if _, err := os.Stat(filepath.Join(r.Root, "escaped.jar")); err != nil {
		t.Fatalf("the path must be resolved inside the root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(r.Root), "escaped.jar")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a file was written outside the repository root")
	}
}

func TestKindAndRepoInfo(t *testing.T) {
	r := newRepo(t, nil)
	if r.Kind() != nexus.KindLocal {
		t.Fatalf("Kind = %q", r.Kind())
	}
	info, err := r.RepoInfo(context.Background(), "")
	if err != nil || info.Format != "maven2" || info.Type != "hosted" {
		t.Fatalf("RepoInfo = %+v, %v", info, err)
	}
	if _, err := New(""); err == nil {
		t.Fatal("New with an empty directory must fail")
	}
}

func sha1Of(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// TestConcurrentAccess puts many goroutines on one repository at once, as the
// engine does with a local side. Run with -race.
func TestConcurrentAccess(t *testing.T) {
	r := newRepo(t, nil)
	ctx := context.Background()
	const workers, perWorker = 24, 8

	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker*4)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				// Workers share artifact directories: w/4 land in the same one.
				g := gav.GAV{GroupID: "com.example", ArtifactID: fmt.Sprintf("lib-%d", w/4), Version: fmt.Sprintf("%d.0.0", i)}
				dir := g.DirPath()
				path := dir + "/" + g.ArtifactID + "-" + g.Version + ".jar"
				body := []byte(fmt.Sprintf("body-%d-%d", w, i))
				if err := r.Upload(ctx, path, bytes.NewReader(body), int64(len(body))); err != nil {
					errs <- fmt.Errorf("Upload: %w", err)
				}
				if _, err := r.ListVersion(ctx, g); err != nil && !errors.Is(err, nexus.ErrNotFound) {
					errs <- fmt.Errorf("ListVersion: %w", err)
				}
				if _, _, err := r.Stat(ctx, path); err != nil {
					errs <- fmt.Errorf("Stat: %w", err)
				}
				rc, _, err := r.Download(ctx, path)
				if err != nil {
					errs <- fmt.Errorf("Download: %w", err)
					continue
				}
				if _, err := io.Copy(io.Discard, rc); err != nil {
					errs <- fmt.Errorf("read: %w", err)
				}
				rc.Close()
				if _, err := r.ReadSmall(ctx, path+".sha1", 0); err != nil && !errors.Is(err, nexus.ErrNotFound) {
					errs <- fmt.Errorf("ReadSmall: %w", err)
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	// Every file made it and no temp file is left behind. The workers of a
	// group (w/4) wrote the same paths, so each group left perWorker files.
	if files, want := countFiles(t, r.Root), (workers/4)*perWorker; files != want {
		t.Fatalf("files after the run = %d, want %d", files, want)
	}
	if temps := countTempFiles(t, r.Root); temps != 0 {
		t.Fatalf("%d temp files are left behind", temps)
	}
	for i := 0; i < perWorker; i++ {
		g := gav.GAV{GroupID: "com.example", ArtifactID: "lib-0", Version: fmt.Sprintf("%d.0.0", i)}
		list, err := r.ListVersion(ctx, g)
		if err != nil || len(list) != 1 {
			t.Fatalf("ListVersion(%s) = %d files, %v; want 1", g, len(list), err)
		}
	}
}

// TestListVersionIgnoresUploadsInProgress: a temp file of an upload must
// neither show up as an artifact nor break the listing when it is renamed.
func TestListVersionIgnoresUploadsInProgress(t *testing.T) {
	r := newRepo(t, map[string]string{releaseDir + "/lib-a-1.0.0.jar": "jar"})
	tmp, err := os.CreateTemp(filepath.Join(r.Root, releaseDir), tempPrefix+"*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tmp.WriteString("half of a jar"); err != nil {
		t.Fatal(err)
	}
	tmp.Close()
	defer os.Remove(tmp.Name())

	// The upload finishes before the listing reads the entry: only the name
	// is left, and it must be skipped without an error.
	g := mustGAV(t, "com.example:lib-a:1.0.0")
	entries, err := os.ReadDir(filepath.Join(r.Root, releaseDir))
	if err != nil || len(entries) != 2 {
		t.Fatalf("setup: entries = %v, %v", entries, err)
	}
	if err := os.Remove(tmp.Name()); err != nil {
		t.Fatal(err)
	}
	// The stale entries report the removed temp file.
	gone := false
	for _, e := range entries {
		if _, err := e.Info(); errors.Is(err, os.ErrNotExist) {
			gone = true
		}
	}
	if !gone {
		t.Fatal("setup: the removed temp file is still reported by the stale entry")
	}
	list, err := r.ListVersion(context.Background(), g)
	if err != nil || len(list) != 1 || list[0].Name() != "lib-a-1.0.0.jar" {
		t.Fatalf("ListVersion = %v, %v; want the jar alone", list, err)
	}
}

func countFiles(t *testing.T, root string) int {
	t.Helper()
	n := 0
	walk(t, root, func(d os.DirEntry) {
		if !d.IsDir() && !strings.HasPrefix(d.Name(), tempPrefix) {
			n++
		}
	})
	return n
}

func countTempFiles(t *testing.T, root string) int {
	t.Helper()
	n := 0
	walk(t, root, func(d os.DirEntry) {
		if strings.HasPrefix(d.Name(), tempPrefix) {
			n++
		}
	})
	return n
}

func walk(t *testing.T, root string, fn func(os.DirEntry)) {
	t.Helper()
	err := filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			fn(d)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentUploadSameFile(t *testing.T) {
	r := newRepo(t, nil)
	p := releaseDir + "/lib-a-1.0.0.jar"
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body := []byte(fmt.Sprintf("writer-%02d", i))
			if err := r.Upload(context.Background(), p, bytes.NewReader(body), int64(len(body))); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	// The file is one complete write of one writer, never a mixture.
	got := readFile(t, r.Root, p)
	if len(got) != len("writer-00") {
		t.Fatalf("file content = %q", got)
	}
	entries, err := os.ReadDir(filepath.Join(r.Root, releaseDir))
	if err != nil || len(entries) != 1 {
		t.Fatalf("directory = %v, %v; want the single file", entries, err)
	}
}

// A file system error must not be retried by the engine: it does not fix
// itself in a second, and retries only delay the report.
func TestFileSystemErrorsAreNotRetried(t *testing.T) {
	r := newRepo(t, map[string]string{releaseDir + "/lib-a-1.0.0.jar": "jar"})
	// A file where the directory of another version should be.
	if err := os.WriteFile(filepath.Join(r.Root, "blocked"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := r.Upload(context.Background(), "blocked/1.0/a-1.0.jar", strings.NewReader("a"), 1)
	if err == nil {
		t.Fatal("want an error: a file is in the way of the directory")
	}
	if transfer.Retryable(err) {
		t.Fatalf("the error must not be retryable: %v", err)
	}
	_, _, err = r.Stat(context.Background(), "blocked/1.0/a-1.0.jar")
	if err == nil || transfer.Retryable(err) {
		t.Fatalf("Stat must fail with an error that is not retryable, got %v", err)
	}
	// "Not found" stays not found, whatever wraps it.
	_, _, err = r.Stat(context.Background(), "missing.jar")
	if err != nil {
		t.Fatalf("Stat of a missing file = %v", err)
	}
}
