package localrepo

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/nexus"
	"nexus-copy-cli/internal/snapshot"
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
