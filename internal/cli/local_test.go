package cli

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeLocalRepo fills a local Maven repository and returns its file:// URL.
func writeLocalRepo(t *testing.T, files map[string]string) string {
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
	return "file://" + root
}

func readLocal(t *testing.T, fileURL, p string) ([]byte, error) {
	t.Helper()
	return os.ReadFile(filepath.Join(strings.TrimPrefix(fileURL, "file://"), filepath.FromSlash(p)))
}

// newLocalDest returns a hosted Nexus 3 that accepts the copy.
func newDestNexus(t *testing.T) (*nx3srv, string) {
	t.Helper()
	dst := newNX3("rel")
	dst.repos = `[
		{"name": "rel", "format": "maven2", "type": "hosted"},
		{"name": "snap", "format": "maven2", "type": "hosted"}
	]`
	srv := httptest.NewServer(dst)
	t.Cleanup(srv.Close)
	return dst, srv.URL
}

const localMetaXML = `<?xml version="1.0"?>
<metadata><versioning><snapshot><timestamp>20261215.101500</timestamp><buildNumber>7</buildNumber></snapshot>
<snapshotVersions><snapshotVersion><extension>jar</extension><value>1.0-20261215.101500-7</value></snapshotVersion></snapshotVersions></versioning></metadata>`

func TestLocalToNexus(t *testing.T) {
	const rel = "com/example/lib-a/1.0.0"
	const snap = "com/example/lib-a/1.0-SNAPSHOT"
	src := writeLocalRepo(t, map[string]string{
		rel + "/lib-a-1.0.0.jar":                  "jar",
		rel + "/lib-a-1.0.0.pom":                  "pom",
		rel + "/lib-a-1.0.0.jar.lastUpdated":      "marker of a failed download",
		rel + "/maven-metadata-central.xml":       "per-repository metadata",
		snap + "/maven-metadata.xml":              localMetaXML,
		snap + "/lib-a-1.0-SNAPSHOT.jar":          "snap-jar",
		snap + "/lib-a-1.0-20261215.101500-7.jar": "ts7-jar",
		snap + "/lib-a-1.0-20261214.090000-6.jar": "stale-jar",
	})
	dst, dstURL := newDestNexus(t)

	var out, errBuf bytes.Buffer
	args := []string{
		"--source-url", src,
		"--dest-url", dstURL, "--dest-repository", "rel", "--dest-snapshot-repository", "snap", "--dest-api", "nexus3",
		"--retries", "1", "--concurrency", "2", "--quiet",
		"com.example:lib-a:1.0.0", "com.example:lib-a:1.0-SNAPSHOT",
	}
	if code := ExecuteIO(&out, &errBuf, args...); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "copied: 5") {
		t.Fatalf("stderr must show 5 copied files (2 release + 3 snapshot), got: %s", errBuf.String())
	}
	for _, p := range []string{
		"rel/" + rel + "/lib-a-1.0.0.jar",
		"rel/" + rel + "/lib-a-1.0.0.pom",
		"snap/" + snap + "/lib-a-1.0-SNAPSHOT.jar",
		"snap/" + snap + "/lib-a-1.0-20261215.101500-7.jar",
		"snap/" + snap + "/maven-metadata.xml",
	} {
		if !dst.uploadedTo(strings.SplitN(p, "/", 2)[0], strings.SplitN(p, "/", 2)[1]) {
			t.Fatalf("%s was not uploaded", p)
		}
	}
	for _, p := range []string{rel + "/lib-a-1.0.0.jar.lastUpdated", snap + "/lib-a-1.0-20261214.090000-6.jar", rel + "/maven-metadata-central.xml"} {
		if dst.uploadedTo("rel", p) || dst.uploadedTo("snap", p) {
			t.Fatalf("%s must not be uploaded", p)
		}
	}
}

func TestNexusToLocal(t *testing.T) {
	const rel = "com/example/lib-a/1.0.0"
	src := newNX3("repo")
	src.files[rel+"/lib-a-1.0.0.pom"] = []byte("<project/>")
	src.files[rel+"/lib-a-1.0.0.jar"] = []byte("jar-bytes")
	src.setComponents("com.example", "lib-a", "1.0.0", []string{rel + "/lib-a-1.0.0.pom", rel + "/lib-a-1.0.0.jar"})
	srcSrv := httptest.NewServer(src)
	defer srcSrv.Close()

	dstURL := writeLocalRepo(t, nil)
	args := []string{
		"--source-url", srcSrv.URL, "--source-repository", "repo", "--source-api", "nexus3",
		"--dest-url", dstURL,
		"--retries", "1", "--concurrency", "2", "--quiet",
		"com.example:lib-a:1.0.0",
	}
	var out, errBuf bytes.Buffer
	if code := ExecuteIO(&out, &errBuf, args...); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, errBuf.String())
	}
	// 2 files and their 4 checksums.
	if !strings.Contains(errBuf.String(), "copied: 6") {
		t.Fatalf("stderr must show 6 copied files, got: %s", errBuf.String())
	}
	for p, want := range map[string]string{rel + "/lib-a-1.0.0.jar": "jar-bytes", rel + "/lib-a-1.0.0.pom": "<project/>"} {
		got, err := readLocal(t, dstURL, p)
		if err != nil || string(got) != want {
			t.Fatalf("%s in the local repository = %q, %v", p, got, err)
		}
	}

	// A second run skips files that are already in place.
	errBuf.Reset()
	if code := ExecuteIO(&out, &errBuf, args...); code != 0 {
		t.Fatalf("second run exit code = %d; stderr: %s", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "skipped: 6") || !strings.Contains(errBuf.String(), "copied: 0") {
		t.Fatalf("second run must skip all files, got: %s", errBuf.String())
	}
}

func TestLocalErrors(t *testing.T) {
	src := writeLocalRepo(t, nil)
	dst, dstURL := newDestNexus(t)
	cases := []struct {
		name string
		args []string
		want string
	}{
		{
			"repository on a directory",
			[]string{"--source-url", src, "--source-repository", "r", "--dest-url", dstURL, "--dest-repository", "rel", "g.a:a:1"},
			"source.repository: must not be set for a local directory",
		},
		{
			"same directory",
			[]string{"--source-url", src, "--dest-url", src + "/", "g.a:a:1"},
			"same directory",
		},
		{
			"missing version",
			[]string{"--source-url", src, "--dest-url", dstURL, "--dest-repository", "rel", "--quiet", "com.example:missing:1.0"},
			"version directory of com.example:missing:1.0 not found in local repository",
		},
	}
	for _, c := range cases {
		var out, errBuf bytes.Buffer
		code := ExecuteIO(&out, &errBuf, c.args...)
		if code == 0 {
			t.Fatalf("%s: exit code = 0, stderr: %s", c.name, errBuf.String())
		}
		if !strings.Contains(errBuf.String(), c.want) {
			t.Fatalf("%s: stderr %q does not contain %q", c.name, errBuf.String(), c.want)
		}
	}
	if len(dst.uploads) != 0 {
		t.Fatalf("nothing must be uploaded, got %d uploads", len(dst.uploads))
	}
}

func TestLocalDryRun(t *testing.T) {
	const rel = "com/example/lib-b/1.0.0"
	src := writeLocalRepo(t, map[string]string{rel + "/lib-b-1.0.0.jar": "jar"})
	dst := writeLocalRepo(t, nil)

	var out, errBuf bytes.Buffer
	args := []string{"--source-url", src, "--dest-url", dst, "--dry-run", "com.example:lib-b:1.0.0"}
	if code := ExecuteIO(&out, &errBuf, args...); code != 0 {
		t.Fatalf("dry-run exit code = %d, stderr: %s", code, errBuf.String())
	}
	want := "WOULD COPY " + rel + "/lib-b-1.0.0.jar (3 B)\n" +
		"WOULD SKIP " + rel + "/lib-b-1.0.0.jar.sha1 (not on source)\n" +
		"WOULD SKIP " + rel + "/lib-b-1.0.0.jar.md5 (not on source)\n" +
		"would copy: 1\nwould skip: 2\n"
	if out.String() != want {
		t.Fatalf("dry-run output =\n%s\nwant\n%s", out.String(), want)
	}
	if _, err := readLocal(t, dst, rel+"/lib-b-1.0.0.jar"); !os.IsNotExist(err) {
		t.Fatalf("dry-run must not write to the destination, stat error = %v", err)
	}
}

// TestConcurrentEndToEnd runs the whole tool with many workers, from a local
// repository to Nexus and back. Run with -race.
func TestConcurrentEndToEnd(t *testing.T) {
	const n = 80
	files := map[string]string{}
	var gavs []string
	for i := 0; i < n; i++ {
		rel := fmt.Sprintf("com/example/lib-%d/1.0.0", i%10)
		if i < 10 {
			for _, ext := range []string{"jar", "pom"} {
				files[rel+"/"+fmt.Sprintf("lib-%d-1.0.0.%s", i%10, ext)] = fmt.Sprintf("%s of lib-%d", ext, i%10)
			}
			gavs = append(gavs, fmt.Sprintf("com.example:lib-%d:1.0.0", i%10))
		}
	}
	srcURL := writeLocalRepo(t, files)
	roundtripURL := writeLocalRepo(t, nil)
	dst, dstURL := newDestNexus(t)

	var out, errBuf bytes.Buffer
	args := []string{
		"--source-url", srcURL,
		"--dest-url", dstURL, "--dest-repository", "rel", "--dest-api", "nexus3",
		"--retries", "1", "--concurrency", "16", "--quiet",
	}
	args = append(args, gavs...)
	if code := ExecuteIO(&out, &errBuf, args...); code != 0 {
		t.Fatalf("local to Nexus exit code = %d; stderr: %s", code, errBuf.String())
	}
	// 10 GAVs x 2 files; the local source has no checksum files to send.
	if want := "copied: 20 ("; !strings.Contains(errBuf.String(), want) {
		t.Fatalf("stderr must show %q..., got: %s", want, errBuf.String())
	}
	if len(dst.uploads) != 20 {
		t.Fatalf("uploads = %d, want 20", len(dst.uploads))
	}

	// The fake Nexus lists only what was registered as a component.
	var paths []string
	for p := range files {
		paths = append(paths, p)
	}
	for i := 0; i < 10; i++ {
		var own []string
		for _, p := range paths {
			if strings.Contains(p, fmt.Sprintf("/lib-%d/", i)) {
				own = append(own, p)
			}
		}
		dst.setComponents("com.example", fmt.Sprintf("lib-%d", i), "1.0.0", own)
	}

	out.Reset()
	errBuf.Reset()
	args = []string{
		"--source-url", dstURL, "--source-repository", "rel", "--source-api", "nexus3",
		"--dest-url", roundtripURL,
		"--retries", "1", "--concurrency", "16", "--quiet",
	}
	args = append(args, gavs...)
	if code := ExecuteIO(&out, &errBuf, args...); code != 0 {
		t.Fatalf("Nexus to local exit code = %d; stderr: %s", code, errBuf.String())
	}
	// 20 files and the checksum of each that Nexus serves: 60.
	if !strings.Contains(errBuf.String(), "copied: 60 (") {
		t.Fatalf("stderr must show 60 copied files, got: %s", errBuf.String())
	}
	for p, want := range files {
		got, err := readLocal(t, roundtripURL, p)
		if err != nil || string(got) != want {
			t.Fatalf("%s after the round trip = %q, %v", p, got, err)
		}
	}

	// A second run with the same high concurrency skips everything.
	errBuf.Reset()
	if code := ExecuteIO(&out, &errBuf, args...); code != 0 {
		t.Fatalf("second run exit code = %d; stderr: %s", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "skipped: 60") || !strings.Contains(errBuf.String(), "copied: 0") {
		t.Fatalf("second run must skip all files, got: %s", errBuf.String())
	}
}

// A snapshot copy must be refused before any upload when the destination
// repository does not accept snapshots, snapshot repository or not.
func TestSnapshotIntoReleaseRepoIsRefusedBeforeUpload(t *testing.T) {
	for name, extra := range map[string][]string{
		"without snapshot repository":    nil,
		"snapshot repository is RELEASE": {"--dest-snapshot-repository", "rel"},
	} {
		t.Run(name, func(t *testing.T) {
			const snap = "com/example/lib-a/1.0-SNAPSHOT"
			src := newNX3("repo")
			src.files[snap+"/maven-metadata.xml"] = []byte(snapshotMetaXML)
			src.files[snap+"/lib-a-1.0-SNAPSHOT.jar"] = []byte("snap-jar")
			src.setComponents("com.example", "lib-a", "1.0-SNAPSHOT", []string{snap + "/lib-a-1.0-SNAPSHOT.jar", snap + "/maven-metadata.xml"})
			srcSrv := httptest.NewServer(src)
			defer srcSrv.Close()

			dst := newNX3("rel")
			dst.repos = `[{"name": "rel", "format": "maven2", "type": "hosted"}]`
			dst.settings = `[{"name": "rel", "format": "maven2", "type": "hosted", "maven": {"versionPolicy": "RELEASE"}}]`
			dstSrv := httptest.NewServer(dst)
			defer dstSrv.Close()

			args := []string{"--source-url", srcSrv.URL, "--source-repository", "repo", "--source-api", "nexus3",
				"--dest-url", dstSrv.URL, "--dest-repository", "rel", "--dest-api", "nexus3", "--quiet"}
			args = append(args, extra...)
			var out, errBuf bytes.Buffer
			if code := ExecuteIO(&out, &errBuf, append(args, "com.example:lib-a:1.0-SNAPSHOT")...); code != 2 {
				t.Fatalf("exit code = %d, want 2; stderr: %s", code, errBuf.String())
			}
			if want := `repository "rel" does not accept SNAPSHOT versions`; !strings.Contains(errBuf.String(), want) {
				t.Fatalf("stderr %q does not contain %q", errBuf.String(), want)
			}
			if len(dst.uploads) != 0 {
				t.Fatalf("nothing must be uploaded, got %d uploads", len(dst.uploads))
			}
		})
	}
}
