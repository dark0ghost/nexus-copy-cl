package cli

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type nx3srv struct {
	mu          sync.Mutex
	repo        string
	comps       map[string]string
	files       map[string][]byte
	uploads     map[string][]byte
	uploadPaths map[string]bool
	repos       string
	settings    string
}

func newNX3(repo string) *nx3srv {
	return &nx3srv{
		repo:        repo,
		comps:       map[string]string{},
		files:       map[string][]byte{},
		uploads:     map[string][]byte{},
		uploadPaths: map[string]bool{},
		repos:       "[]",
	}
}

func (s *nx3srv) uploadedTo(repo, path string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uploadPaths[repo+"/"+path]
}

func sha1hex(b []byte) string {
	h := sha1.Sum(b)
	return hex.EncodeToString(h[:])
}

func md5hex(b []byte) string {
	h := md5.Sum(b)
	return hex.EncodeToString(h[:])
}

func (s *nx3srv) content(path string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if data, ok := s.files[path]; ok {
		return data
	}
	if data, ok := s.uploads[path]; ok {
		return data
	}
	return nil
}

func (s *nx3srv) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/service/rest/v1/status":
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"OK"}`))
		return
	case "/service/rest/v1/repositories":
		_, _ = w.Write([]byte(s.repos))
		return
	case "/service/rest/v1/repositorySettings":
		_, _ = w.Write([]byte(s.settings))
		return
	case "/service/rest/v1/search", "/service/rest/v1/components":
		// Like Nexus 3.99, the filters of the request are not applied by
		// the server: every registered component is answered, and it is up
		// to the client to keep the ones with the asked coordinates.
		w.Write(s.allComponents())
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/repository/") {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/repository/")
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	path := parts[1]
	switch r.Method {
	case http.MethodGet:
		switch {
		case strings.HasSuffix(path, ".sha1"):
			base := strings.TrimSuffix(path, ".sha1")
			if strings.HasSuffix(base, ".sha1") || strings.HasSuffix(base, ".md5") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			data := s.content(base)
			if data == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(sha1hex(data) + "  " + base))
			return
		case strings.HasSuffix(path, ".md5"):
			base := strings.TrimSuffix(path, ".md5")
			data := s.content(base)
			if data == nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(md5hex(data) + "  " + base))
			return
		}
		data := s.content(path)
		if data == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(data)
	case http.MethodHead:
		if s.content(path) == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	case http.MethodPut:
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.uploads[path] = body
		s.uploadPaths[parts[0]+"/"+path] = true
		s.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// allComponents answers one page with every registered component.
func (s *nx3srv) allComponents() []byte {
	type page struct {
		Items             []json.RawMessage `json:"items"`
		ContinuationToken string            `json:"continuationToken"`
	}
	out := page{}
	s.mu.Lock()
	keys := make([]string, 0, len(s.comps))
	for k := range s.comps {
		keys = append(keys, k)
	}
	pages := make([]string, len(keys))
	for i, k := range keys {
		pages[i] = s.comps[k]
	}
	s.mu.Unlock()
	for _, body := range pages {
		var p page
		if json.Unmarshal([]byte(body), &p) == nil {
			out.Items = append(out.Items, p.Items...)
		}
	}
	data, err := json.Marshal(out)
	if err != nil {
		return []byte(`{"items": []}`)
	}
	return data
}

func (s *nx3srv) setComponents(group, name, version string, paths []string) {
	type checksums struct {
		SHA1 string `json:"sha1"`
	}
	type asset struct {
		Path     string    `json:"path"`
		FileSize int64     `json:"fileSize"`
		Checksum checksums `json:"checksum"`
	}
	type item struct {
		Group   string  `json:"group"`
		Name    string  `json:"name"`
		Version string  `json:"version"`
		Assets  []asset `json:"assets"`
	}
	page := struct {
		Items []item `json:"items"`
	}{}
	for _, p := range paths {
		data := s.content(p)
		page.Items = append(page.Items, item{Group: group, Name: name, Version: version, Assets: []asset{{
			Path:     p,
			FileSize: int64(len(data)),
			Checksum: checksums{SHA1: sha1hex(data)},
		}}})
	}
	out, err := json.Marshal(page)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.comps[group+"|"+name+"|"+version] = string(out)
	s.mu.Unlock()
}

const snapshotMetaXML = `<?xml version="1.0"?>
<metadata>
  <groupId>com.example</groupId>
  <artifactId>lib-a</artifactId>
  <version>1.0-SNAPSHOT</version>
  <versioning>
    <snapshot>
      <timestamp>20261215.101500</timestamp>
      <buildNumber>7</buildNumber>
    </snapshot>
    <snapshotVersions>
      <snapshotVersion><extension>pom</extension><value>1.0-20261215.101500-7</value></snapshotVersion>
      <snapshotVersion><extension>jar</extension><value>1.0-20261215.101500-7</value></snapshotVersion>
    </snapshotVersions>
  </versioning>
</metadata>`

func copyArgs(srcURL, dstURL string) []string {
	return []string{
		"--source-url", srcURL, "--source-repository", "repo", "--source-api", "nexus3",
		"--dest-url", dstURL, "--dest-repository", "rel", "--dest-snapshot-repository", "snap", "--dest-api", "nexus3",
		"--retries", "1", "--concurrency", "2", "--quiet",
	}
}

func TestEndToEndCopy(t *testing.T) {
	src := newNX3("repo")
	rel := "com/example/lib-a/1.0.0"
	src.files[rel+"/lib-a-1.0.0.pom"] = []byte("<project/>")
	src.files[rel+"/lib-a-1.0.0.jar"] = []byte("jar-bytes")
	src.setComponents("com.example", "lib-a", "1.0.0", []string{rel + "/lib-a-1.0.0.pom", rel + "/lib-a-1.0.0.jar"})

	snap := "com/example/lib-a/1.0-SNAPSHOT"
	src.files[snap+"/maven-metadata.xml"] = []byte(snapshotMetaXML)
	src.files[snap+"/lib-a-1.0-SNAPSHOT.pom"] = []byte("<project-snap/>")
	src.files[snap+"/lib-a-1.0-SNAPSHOT.jar"] = []byte("snap-jar")
	src.files[snap+"/lib-a-1.0-20261215.101500-7.pom"] = []byte("<project-ts7/>")
	src.files[snap+"/lib-a-1.0-20261215.101500-7.jar"] = []byte("ts7-jar")
	src.files[snap+"/lib-a-1.0-20261214.090000-6.jar"] = []byte("stale-jar")
	src.setComponents("com.example", "lib-a", "1.0-SNAPSHOT", []string{
		snap + "/lib-a-1.0-SNAPSHOT.pom", snap + "/lib-a-1.0-SNAPSHOT.jar",
		snap + "/lib-a-1.0-20261215.101500-7.pom", snap + "/lib-a-1.0-20261215.101500-7.jar",
		snap + "/lib-a-1.0-20261214.090000-6.jar", snap + "/maven-metadata.xml",
	})

	dst := newNX3("rel")
	dst.repos = `[
		{"name": "rel", "format": "maven2", "type": "hosted", "url": "http://dst.example.com/repository/rel"},
		{"name": "snap", "format": "maven2", "type": "hosted", "url": "http://dst.example.com/repository/snap"}
	]`
	dst.settings = `[
		{"name": "rel", "format": "maven2", "type": "hosted", "maven": {"versionPolicy": "RELEASE"}},
		{"name": "snap", "format": "maven2", "type": "hosted", "maven": {"versionPolicy": "SNAPSHOT"}}
	]`

	srcSrv := httptest.NewServer(src)
	defer srcSrv.Close()
	dstSrv := httptest.NewServer(dst)
	defer dstSrv.Close()

	args := append(copyArgs(srcSrv.URL, dstSrv.URL),
		"com.example:lib-a:1.0.0", "com.example:lib-a:1.0-SNAPSHOT")

	var out, errBuf bytes.Buffer
	if code := ExecuteIO(&out, &errBuf, args...); code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "copied: 21") {
		t.Fatalf("stderr must show 21 copied files (6 release + 15 snapshot), got: %s", errBuf.String())
	}

	for _, p := range []string{
		"com/example/lib-a/1.0.0/lib-a-1.0.0.jar", "com/example/lib-a/1.0.0/lib-a-1.0.0.pom",
		"com/example/lib-a/1.0.0/lib-a-1.0.0.jar.sha1", "com/example/lib-a/1.0.0/lib-a-1.0.0.jar.md5",
		"com/example/lib-a/1.0.0/lib-a-1.0.0.pom.sha1", "com/example/lib-a/1.0.0/lib-a-1.0.0.pom.md5",
	} {
		if !dst.uploadedTo("rel", p) {
			t.Fatalf("release file %s must be uploaded to rel repository", p)
		}
	}
	for _, p := range []string{
		"com/example/lib-a/1.0-SNAPSHOT/lib-a-1.0-SNAPSHOT.jar", "com/example/lib-a/1.0-SNAPSHOT/lib-a-1.0-SNAPSHOT.pom",
		"com/example/lib-a/1.0-SNAPSHOT/lib-a-1.0-20261215.101500-7.jar", "com/example/lib-a/1.0-SNAPSHOT/lib-a-1.0-20261215.101500-7.pom",
		"com/example/lib-a/1.0-SNAPSHOT/maven-metadata.xml",
	} {
		if !dst.uploadedTo("snap", p) {
			t.Fatalf("snapshot file %s must be uploaded to snap repository", p)
		}
	}
	if dst.uploadedTo("snap", "com/example/lib-a/1.0-SNAPSHOT/lib-a-1.0-20261214.090000-6.jar") {
		t.Fatal("stale snapshot build must not be uploaded")
	}
	if dst.uploadedTo("rel", "com/example/lib-a/1.0-SNAPSHOT/lib-a-1.0-SNAPSHOT.jar") {
		t.Fatal("snapshot files must not go to the release repository")
	}
	if got := string(dst.uploads["com/example/lib-a/1.0.0/lib-a-1.0.0.jar"]); got != "jar-bytes" {
		t.Fatalf("uploaded jar content = %q, want jar-bytes", got)
	}

	var out2, errBuf2 bytes.Buffer
	if code := ExecuteIO(&out2, &errBuf2, args...); code != 0 {
		t.Fatalf("second run exit code = %d, want 0; stderr: %s", code, errBuf2.String())
	}
	if !strings.Contains(errBuf2.String(), "copied: 0") || !strings.Contains(errBuf2.String(), "skipped: 21") {
		t.Fatalf("second run must skip everything, got: %s", errBuf2.String())
	}
}

func TestHelpAndVersion(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := ExecuteIO(&out, &errBuf, "--help"); code != 0 {
		t.Fatalf("--help exit code = %d", code)
	}
	for _, want := range []string{"--dry-run", "--overwrite", "--dest-snapshot-repository", "--file", "--concurrency"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("--help output must mention %s, got: %s", want, out.String())
		}
	}
	if errBuf.Len() != 0 {
		t.Fatalf("--help must not write to stderr, got: %s", errBuf.String())
	}

	out.Reset()
	if code := ExecuteIO(&out, &errBuf, "--version"); code != 0 {
		t.Fatalf("--version exit code = %d", code)
	}
	if want := "nexus-copy-cli version " + Version + "\n"; out.String() != want {
		t.Fatalf("--version output = %q, want %q", out.String(), want)
	}
}

func TestShortHelpAndVersionFlags(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-h"}, "Copy maven artifacts by GAV"},
		{[]string{"-hv"}, "Copy maven artifacts by GAV"},
		{[]string{"--quiet", "--help"}, "Copy maven artifacts by GAV"},
		{[]string{"--help", "g:a:v"}, "Copy maven artifacts by GAV"},
		// --help wins over --version.
		{[]string{"--help", "--version"}, "Copy maven artifacts by GAV"},
		{[]string{"-vh"}, "Copy maven artifacts by GAV"},
		{[]string{"-v"}, "nexus-copy-cli version " + Version},
	} {
		var out, errBuf bytes.Buffer
		code := ExecuteIO(&out, &errBuf, tc.args...)
		if code != 0 || errBuf.Len() != 0 {
			t.Fatalf("%v: exit code = %d, stderr %q; want 0 and no stderr", tc.args, code, errBuf.String())
		}
		if !strings.HasPrefix(out.String(), tc.want) {
			t.Fatalf("%v: stdout = %q, want it to start with %q", tc.args, out.String(), tc.want)
		}
	}
}

func TestUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--bogus", "g:a:v"}, "error: unknown flag: --bogus\n"},
		{[]string{"-x", "g:a:v"}, "error: unknown shorthand flag: 'x' in -x\n"},
		{[]string{"-vx", "g:a:v"}, "error: unknown shorthand flag: 'x' in -x\n"},
		{[]string{"--timeout", "soon", "g:a:v"}, "error: invalid argument \"soon\" for \"--timeout\" flag: time: invalid duration \"soon\"\n"},
		{[]string{"--concurrency", "x", "g:a:v"}, "error: invalid argument \"x\" for \"--concurrency\" flag: strconv.ParseInt: parsing \"x\": invalid syntax\n"},
		{[]string{"--quiet=x", "g:a:v"}, "error: invalid argument \"x\" for \"--quiet\" flag: strconv.ParseBool: parsing \"x\": invalid syntax\n"},
		{[]string{"--config"}, "error: flag needs an argument: --config\n"},
		// A parse error wins over --help and --version, and no usage is printed.
		{[]string{"--help", "--bogus"}, "error: unknown flag: --bogus\n"},
		{[]string{"--version", "--bogus"}, "error: unknown flag: --bogus\n"},
		{[]string{"--help", "--timeout", "soon"}, "error: invalid argument \"soon\" for \"--timeout\" flag: time: invalid duration \"soon\"\n"},
		// "help" is not a subcommand: it is a GAV argument.
		{[]string{"help"}, "error: argument 1: invalid GAV format \"help\": expected groupId:artifactId:version\n"},
	} {
		var out, errBuf bytes.Buffer
		code := ExecuteIO(&out, &errBuf, tc.args...)
		if code != 2 {
			t.Errorf("%v: exit code = %d, want 2; stderr: %s", tc.args, code, errBuf.String())
		}
		if errBuf.String() != tc.want {
			t.Errorf("%v: stderr = %q, want %q", tc.args, errBuf.String(), tc.want)
		}
		if out.Len() != 0 {
			t.Errorf("%v: usage error must not print usage to stdout, got: %s", tc.args, out.String())
		}
	}
}

func TestNewRootUsesGivenWriters(t *testing.T) {
	var out, errBuf bytes.Buffer
	state := &runState{}
	cmd := NewRoot(&out, &errBuf, state)
	if err := cmd.Run(context.Background(), []string{"nexus-copy-cli", "--version"}); err != nil {
		t.Fatalf("--version error = %v", err)
	}
	if want := "nexus-copy-cli version " + Version + "\n"; out.String() != want {
		t.Fatalf("stdout = %q, want %q", out.String(), want)
	}
	if err := cmd.Run(context.Background(), []string{"nexus-copy-cli", "--bogus"}); err == nil {
		t.Fatal("--bogus must fail")
	}
	if state.runStarted {
		t.Fatal("run must not start on a usage error")
	}
}

func TestConcurrencyZeroExitCode(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := ExecuteIO(&out, &errBuf,
		"--concurrency", "0",
		"--source-url", "http://127.0.0.1:1", "--source-repository", "r",
		"--dest-url", "http://127.0.0.1:2", "--dest-repository", "r2",
		"g:a:v")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2 for --concurrency 0; stderr: %s", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "concurrency: must be >= 1") {
		t.Fatalf("stderr must explain the concurrency error, got: %s", errBuf.String())
	}
}

func TestNoGAVs(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := ExecuteIO(&out, &errBuf)
	if code != 2 {
		t.Fatalf("exit code = %d, want 2 for empty input", code)
	}
	if !strings.Contains(errBuf.String(), "no GAVs given") {
		t.Fatalf("stderr must explain empty input, got: %s", errBuf.String())
	}
}

func TestInvalidGAV(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := ExecuteIO(&out, &errBuf, "com.example:lib-a")
	if code != 2 {
		t.Fatalf("exit code = %d, want 2 for invalid GAV", code)
	}
	if !strings.Contains(errBuf.String(), "argument 1") {
		t.Fatalf("stderr must mention the argument position, got: %s", errBuf.String())
	}
}

func TestDryRun(t *testing.T) {
	src := newNX3("repo")
	rel := "com/example/lib-a/1.0.0"
	src.files[rel+"/lib-a-1.0.0.pom"] = []byte("<project/>")
	src.files[rel+"/lib-a-1.0.0.jar"] = []byte("jar-bytes")
	src.setComponents("com.example", "lib-a", "1.0.0", []string{rel + "/lib-a-1.0.0.pom", rel + "/lib-a-1.0.0.jar"})

	dst := newNX3("rel")
	dst.files["com/example/lib-a/1.0.0/lib-a-1.0.0.pom"] = []byte("<project/>")
	dst.repos = `[{"name": "rel", "format": "maven2", "type": "hosted", "url": "http://d/rel"}]`

	srcSrv := httptest.NewServer(src)
	defer srcSrv.Close()
	dstSrv := httptest.NewServer(dst)
	defer dstSrv.Close()

	args := append(copyArgs(srcSrv.URL, dstSrv.URL), "--dry-run", "com.example:lib-a:1.0.0")
	var out, errBuf bytes.Buffer
	if code := ExecuteIO(&out, &errBuf, args...); code != 0 {
		t.Fatalf("dry-run exit code = %d, stderr: %s", code, errBuf.String())
	}
	stdout := out.String()
	if !strings.Contains(stdout, "WOULD COPY rel/com/example/lib-a/1.0.0/lib-a-1.0.0.jar") {
		t.Fatalf("dry-run must list the jar to copy, got: %s", stdout)
	}
	if !strings.Contains(stdout, "WOULD SKIP rel/com/example/lib-a/1.0.0/lib-a-1.0.0.pom") {
		t.Fatalf("dry-run must list the existing pom as skipped, got: %s", stdout)
	}
	if !strings.Contains(stdout, "would copy: 5") || !strings.Contains(stdout, "would skip: 1") {
		t.Fatalf("dry-run must print counts (jar + its checksums to copy, pom skipped), got: %s", stdout)
	}
	if n := len(dst.uploads); n != 0 {
		t.Fatalf("dry-run must not upload anything, got %d uploads", n)
	}
}

func TestGAVNotFoundExitCode(t *testing.T) {
	src := newNX3("repo")
	dst := newNX3("rel")
	dst.repos = `[{"name": "rel", "format": "maven2", "type": "hosted", "url": "http://d/rel"}]`
	srcSrv := httptest.NewServer(src)
	defer srcSrv.Close()
	dstSrv := httptest.NewServer(dst)
	defer dstSrv.Close()

	args := append(copyArgs(srcSrv.URL, dstSrv.URL), "com.example:missing:1.0")
	var out, errBuf bytes.Buffer
	if code := ExecuteIO(&out, &errBuf, args...); code != 1 {
		t.Fatalf("exit code = %d, want 1 for unresolved GAV; stderr: %s", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "com.example:missing:1.0") {
		t.Fatalf("stderr must mention the failed GAV, got: %s", errBuf.String())
	}
}
