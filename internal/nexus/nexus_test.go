package nexus

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"nexus-copy-cli/internal/gav"
)

var gav1 = gav.GAV{GroupID: "com.example", ArtifactID: "lib-a", Version: "1.0.0"}

func TestDetectNexus3(t *testing.T) {
	f, srv := newFake(t, 200, 404)
	f.onGet = func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/rest/v1/components" {
			return 200, fixture(t, "nexus3_components.json"), true
		}
		return 0, "", false
	}
	cl := New(srv.URL, "repo", KindAuto, "u", "p", srv.Client(), nil)
	files, err := cl.ListVersion(context.Background(), gav1)
	if err != nil {
		t.Fatalf("ListVersion: %v", err)
	}
	if cl.Kind() != KindNexus3 {
		t.Fatalf("Kind = %q, want nexus3", cl.Kind())
	}
	if f.hitCount("GET", "/service/local/status") != 0 {
		t.Fatal("nexus2 status endpoint must not be probed when nexus3 answers first")
	}
	if len(files) != 3 {
		t.Fatalf("got %d files, want 3: %+v", len(files), files)
	}
	if files[0].Path != "com/example/lib-a/1.0.0/lib-a-1.0.0-sources.jar" {
		t.Fatalf("files[0].Path = %q, want sorted first sources jar", files[0].Path)
	}
	if files[1].Path != "com/example/lib-a/1.0.0/lib-a-1.0.0.jar" || files[1].SHA1 != "2222222222222222222222222222222222222222" || files[1].Size != 1234 {
		t.Fatalf("files[1] = %+v", files[1])
	}
}

func TestDetect401MeansNexus3(t *testing.T) {
	f, srv := newFake(t, 401, 404)
	f.onGet = func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/rest/v1/components" {
			return 200, fixture(t, "nexus3_components.json"), true
		}
		return 0, "", false
	}
	cl := New(srv.URL, "repo", KindAuto, "u", "p", srv.Client(), nil)
	if _, err := cl.ListVersion(context.Background(), gav1); err != nil {
		t.Fatalf("ListVersion: %v", err)
	}
	if cl.Kind() != KindNexus3 {
		t.Fatalf("401 on v1/status must select nexus3, got %q", cl.Kind())
	}
}

func TestDetectNexus2(t *testing.T) {
	f, srv := newFake(t, 404, 200)
	f.onGet = func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/local/repositories/repo/content/com/example/lib-a/1.0.0/" {
			return 200, fixture(t, "nexus2_listing.json"), true
		}
		return 0, "", false
	}
	cl := New(srv.URL, "repo", KindAuto, "u", "p", srv.Client(), nil)
	files, err := cl.ListVersion(context.Background(), gav1)
	if err != nil {
		t.Fatalf("ListVersion: %v", err)
	}
	if cl.Kind() != KindNexus2 {
		t.Fatalf("Kind = %q, want nexus2", cl.Kind())
	}
	if f.hitCount("GET", "/service/rest/v1/components") != 0 {
		t.Fatal("nexus3 components endpoint must not be called on a nexus2 server")
	}
	var paths []string
	for _, fl := range files {
		paths = append(paths, fl.Path)
	}
	want := []string{
		"com/example/lib-a/1.0.0/lib-a-1.0.0-sources.jar",
		"com/example/lib-a/1.0.0/lib-a-1.0.0.jar",
		"com/example/lib-a/1.0.0/lib-a-1.0.0.pom",
		"com/example/lib-a/1.0.0/maven-metadata.xml",
	}
	if len(paths) != len(want) {
		t.Fatalf("got %d files, want %d: %v", len(paths), len(want), paths)
	}
	for i, p := range want {
		if paths[i] != p {
			t.Fatalf("files[%d].Path = %q, want %q", i, paths[i], p)
		}
	}
	if files[1].Size != 1234 {
		t.Fatalf("jar size = %d, want 1234", files[1].Size)
	}
}

func TestDetectFailure(t *testing.T) {
	_, srv := newFake(t, 404, 404)
	cl := New(srv.URL, "repo", KindAuto, "", "", srv.Client(), nil)
	_, err := cl.ListVersion(context.Background(), gav1)
	if err == nil || !strings.Contains(err.Error(), "cannot detect Nexus version") {
		t.Fatalf("want detection failure error, got: %v", err)
	}
}

func TestForcedKindSkipsDetection(t *testing.T) {
	f, srv := newFake(t, 404, 404)
	f.onGet = func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/local/repositories/repo/content/com/example/lib-a/1.0.0/" {
			return 200, fixture(t, "nexus2_listing.json"), true
		}
		return 0, "", false
	}
	cl := New(srv.URL, "repo", KindNexus2, "", "", srv.Client(), nil)
	if _, err := cl.ListVersion(context.Background(), gav1); err != nil {
		t.Fatalf("ListVersion with forced nexus2: %v", err)
	}
	if f.hitCount("GET", "/service/rest/v1/status") != 0 || f.hitCount("GET", "/service/local/status") != 0 {
		t.Fatal("forced kind must skip detection probes")
	}
}

func TestNexus3Pagination(t *testing.T) {
	f, srv := newFake(t, 200, 404)
	g := gav.GAV{GroupID: "org.foo", ArtifactID: "big-lib", Version: "2.0.0"}
	f.onGet = func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/rest/v1/components" {
			if r.URL.Query().Get("continuationToken") == "" {
				return 200, fixture(t, "nexus3_components_page1.json"), true
			}
			return 200, fixture(t, "nexus3_components_page2.json"), true
		}
		return 0, "", false
	}
	cl := New(srv.URL, "repo", KindAuto, "", "", srv.Client(), nil)
	files, err := cl.ListVersion(context.Background(), g)
	if err != nil {
		t.Fatalf("ListVersion: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("got %d files across pages, want 3: %+v", len(files), files)
	}
	if n := f.hitCount("GET", "/service/rest/v1/components"); n != 2 {
		t.Fatalf("components requests = %d, want 2", n)
	}
}

func TestNexus3ListVersionNotFound(t *testing.T) {
	f, srv := newFake(t, 200, 404)
	f.onGet = func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/rest/v1/components" {
			return 200, `{"items": [], "continuationToken": null}`, true
		}
		return 0, "", false
	}
	cl := New(srv.URL, "repo", KindAuto, "", "", srv.Client(), nil)
	_, err := cl.ListVersion(context.Background(), gav1)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got: %v", err)
	}
	if !strings.Contains(err.Error(), gav1.String()) {
		t.Fatalf("error must mention the GAV, got: %v", err)
	}
}

func TestNexus3Unauthorized(t *testing.T) {
	f, srv := newFake(t, 200, 404)
	f.onGet = func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/rest/v1/components" {
			return 401, "", true
		}
		return 0, "", false
	}
	cl := New(srv.URL, "repo", KindAuto, "u", "p", srv.Client(), nil)
	_, err := cl.ListVersion(context.Background(), gav1)
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("want ErrUnauthorized, got: %v", err)
	}
}

func TestNexus3RepoInfo(t *testing.T) {
	f, srv := newFake(t, 200, 404)
	f.onGet = func(r *http.Request) (int, string, bool) {
		switch r.URL.Path {
		case "/service/rest/v1/repositories":
			return 200, fixture(t, "nexus3_repositories.json"), true
		case "/service/rest/v1/repositorySettings":
			return 200, fixture(t, "nexus3_settings.json"), true
		}
		return 0, "", false
	}
	cl := New(srv.URL, "repo", KindAuto, "", "", srv.Client(), nil)
	info, err := cl.RepoInfo(context.Background(), "repo")
	if err != nil {
		t.Fatalf("RepoInfo: %v", err)
	}
	if info.Format != "maven2" || info.Type != "hosted" || info.VersionPolicy != "RELEASE" {
		t.Fatalf("info = %+v", info)
	}
	if _, err := cl.RepoInfo(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound for missing repo, got: %v", err)
	}
}

func TestNexus3StatDownloadUpload(t *testing.T) {
	f, srv := newFake(t, 200, 404)
	content := "jar-bytes"
	sum := sha1.Sum([]byte(content))
	hexSum := hex.EncodeToString(sum[:])
	path := "com/example/lib-a/1.0.0/lib-a-1.0.0.jar"
	f.setFile("/repository/repo/"+path, content)
	f.setFile("/repository/repo/"+path+".sha1", hexSum+"  lib-a-1.0.0.jar")

	cl := New(srv.URL, "repo", KindAuto, "u", "p", srv.Client(), nil)
	ctx := context.Background()

	exists, gotSHA, err := cl.Stat(ctx, path)
	if err != nil || !exists || gotSHA != hexSum {
		t.Fatalf("Stat = (%v, %q, %v), want (true, %q, nil)", exists, gotSHA, err, hexSum)
	}

	exists, gotSHA, err = cl.Stat(ctx, "com/example/lib-a/1.0.0/missing.jar")
	if err != nil || exists || gotSHA != "" {
		t.Fatalf("Stat(missing) = (%v, %q, %v), want (false, \"\", nil)", exists, gotSHA, err)
	}

	data, err := cl.ReadSmall(ctx, path+".sha1", 4096)
	if err != nil || !strings.HasPrefix(string(data), hexSum) {
		t.Fatalf("ReadSmall = (%q, %v), want prefix %q", data, err, hexSum)
	}

	rc, size, err := cl.Download(ctx, path)
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	body, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || string(body) != content {
		t.Fatalf("Download body = %q, err %v, want %q", body, err, content)
	}
	if size <= 0 || size != int64(len(content)) {
		t.Fatalf("Download size = %d, want %d", size, len(content))
	}

	if _, _, err := cl.Download(ctx, "com/example/lib-a/1.0.0/missing.jar"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Download(missing) want ErrNotFound, got: %v", err)
	}

	if err := cl.Upload(ctx, path+".md5", strings.NewReader("md5-body"), 8); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if got := f.getFile("/repository/repo/" + path + ".md5"); got != "md5-body" {
		t.Fatalf("uploaded body = %q, want %q", got, "md5-body")
	}
}

func TestNexus2RepoInfo(t *testing.T) {
	f, srv := newFake(t, 404, 200)
	f.onGet = func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/local/repositories" {
			return 200, fixture(t, "nexus2_repositories.json"), true
		}
		return 0, "", false
	}
	cl := New(srv.URL, "repo", KindAuto, "", "", srv.Client(), nil)
	info, err := cl.RepoInfo(context.Background(), "repo")
	if err != nil {
		t.Fatalf("RepoInfo: %v", err)
	}
	if info.Format != "maven2" || info.Type != "hosted" {
		t.Fatalf("info = %+v", info)
	}
	if _, err := cl.RepoInfo(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound for missing repo, got: %v", err)
	}
}

func TestNexus2Unauthorized(t *testing.T) {
	f, srv := newFake(t, 404, 200)
	f.onGet = func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/local/repositories/repo/content/com/example/lib-a/1.0.0/" {
			return 403, "denied", true
		}
		return 0, "", false
	}
	cl := New(srv.URL, "repo", KindAuto, "u", "p", srv.Client(), nil)
	_, err := cl.ListVersion(context.Background(), gav1)
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("want ErrUnauthorized, got: %v", err)
	}
}

func TestNexus2UnexpectedListing(t *testing.T) {
	f, srv := newFake(t, 404, 200)
	f.onGet = func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/local/repositories/repo/content/com/example/lib-a/1.0.0/" {
			return 200, "<html><body>not json</body></html>", true
		}
		return 0, "", false
	}
	cl := New(srv.URL, "repo", KindAuto, "", "", srv.Client(), nil)
	_, err := cl.ListVersion(context.Background(), gav1)
	if err == nil || !strings.Contains(err.Error(), "unexpected response") {
		t.Fatalf("want unexpected-response error for HTML listing, got: %v", err)
	}
}

func TestNexus2StatDownloadUpload(t *testing.T) {
	f, srv := newFake(t, 404, 200)
	content := "pom-xml"
	sum := sha1.Sum([]byte(content))
	hexSum := hex.EncodeToString(sum[:])
	prefix := "/service/local/repositories/repo/content/com/example/lib-a/1.0.0"
	f.setFile(prefix+"/lib-a-1.0.0.pom", content)
	f.setFile(prefix+"/lib-a-1.0.0.pom.sha1", hexSum)

	cl := New(srv.URL, "repo", KindNexus2, "", "", srv.Client(), nil)
	ctx := context.Background()
	exists, gotSHA, err := cl.Stat(ctx, "com/example/lib-a/1.0.0/lib-a-1.0.0.pom")
	if err != nil || !exists || gotSHA != hexSum {
		t.Fatalf("Stat = (%v, %q, %v), want (true, %q, nil)", exists, gotSHA, err, hexSum)
	}
	rc, _, err := cl.Download(ctx, "com/example/lib-a/1.0.0/lib-a-1.0.0.pom")
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	body, err := io.ReadAll(rc)
	rc.Close()
	if err != nil || string(body) != content {
		t.Fatalf("Download body = %q, err %v, want %q", body, err, content)
	}
	if err := cl.Upload(ctx, "com/example/lib-a/1.0.0/lib-a-1.0.0.pom", strings.NewReader("new-pom"), 7); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	if got := f.getFile(prefix + "/lib-a-1.0.0.pom"); got != "new-pom" {
		t.Fatalf("uploaded body = %q, want new-pom", got)
	}
}

func TestUploadRejected(t *testing.T) {
	f, srv := newFake(t, 200, 404)
	f.onPut = func(r *http.Request) (int, bool) {
		return http.StatusForbidden, true
	}
	cl := New(srv.URL, "repo", KindAuto, "u", "p", srv.Client(), nil)
	err := cl.Upload(context.Background(), "com/example/lib-a/1.0.0/lib-a-1.0.0.jar", strings.NewReader("x"), 1)
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("want ErrUnauthorized on 403 upload, got: %v", err)
	}
}

func TestRetryAfterParsing(t *testing.T) {
	if got := retryAfterSeconds("5"); got != 5 {
		t.Fatalf("retryAfterSeconds(5) = %d, want 5", got)
	}
	if got := retryAfterSeconds(""); got != -1 {
		t.Fatalf("retryAfterSeconds(empty) = %d, want -1", got)
	}
	if got := retryAfterSeconds("soon"); got != -1 {
		t.Fatalf("retryAfterSeconds(soon) = %d, want -1", got)
	}
}

func TestStatusErrorClassification(t *testing.T) {
	se := &statusError{Code: 503, Status: "503 Service Unavailable", URL: "http://x"}
	if !se.Retryable() {
		t.Fatal("503 must be retryable")
	}
	if !errors.Is(se, nil) && se.Unwrap() != nil {
		t.Fatal("503 must not unwrap to a sentinel")
	}
	for _, code := range []int{401, 403} {
		if !errors.Is(&statusError{Code: code}, ErrUnauthorized) {
			t.Fatalf("code %d must unwrap to ErrUnauthorized", code)
		}
		if (&statusError{Code: code}).Retryable() {
			t.Fatalf("code %d must not be retryable", code)
		}
	}
	if !errors.Is(&statusError{Code: 404}, ErrNotFound) {
		t.Fatal("404 must unwrap to ErrNotFound")
	}
	if !(&statusError{Code: 429}).Retryable() {
		t.Fatal("429 must be retryable")
	}
	if !(&statusError{Code: 408}).Retryable() {
		t.Fatal("408 must be retryable")
	}
	if (&statusError{Code: 400}).Retryable() {
		t.Fatal("400 must not be retryable")
	}
}
