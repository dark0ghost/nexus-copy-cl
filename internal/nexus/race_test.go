package nexus

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"nexus-copy-cli/internal/gav"
)

// The tests in this file share one client between many goroutines, as the
// engine does. Run with -race.

// listable answers every components request with the same fixture: one GAV,
// wherever it is asked for.
func listable(t *testing.T) func(*http.Request) (int, string, bool) {
	body := fixture(t, "nexus3_components.json")
	return func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/rest/v1/components" {
			return 200, body, true
		}
		return 0, "", false
	}
}

// One client detects the Nexus version on its first call. Here the first
// calls happen in 64 goroutines at once.
func TestConcurrentFirstUseDetectsOnce(t *testing.T) {
	f, srv := newFake(t, 200, 404)
	f.onGet = listable(t)
	cl := New(srv.URL, "repo", KindAuto, "u", "p", srv.Client(), nil)

	const workers = 64
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := cl.ListVersion(context.Background(), gav1); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if n := f.hitCount("GET", "/service/rest/v1/status"); n != 1 {
		t.Fatalf("status probed %d times, want once", n)
	}
	if cl.Kind() != KindNexus3 {
		t.Fatalf("Kind = %q", cl.Kind())
	}
}

func TestConcurrentReadAndUpload(t *testing.T) {
	f, srv := newFake(t, 200, 404)
	f.onGet = listable(t)
	cl := New(srv.URL, "repo", KindAuto, "u", "p", srv.Client(), nil)
	ctx := context.Background()

	const workers, perWorker = 16, 10
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker*3)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				path := fmt.Sprintf("com/example/lib-%d/1.0/lib-%d-1.0.jar", w, i)
				body := fmt.Sprintf("content-%d-%d", w, i)
				if err := cl.Upload(ctx, path, strings.NewReader(body), int64(len(body))); err != nil {
					errs <- fmt.Errorf("Upload: %w", err)
				}
				if exists, _, err := cl.Stat(ctx, path); err != nil || !exists {
					errs <- fmt.Errorf("Stat(%s) = %v, %v", path, exists, err)
				}
				rc, _, err := cl.Download(ctx, path)
				if err != nil {
					errs <- fmt.Errorf("Download: %w", err)
					continue
				}
				got, err := io.ReadAll(rc)
				rc.Close()
				if err != nil || string(got) != body {
					errs <- fmt.Errorf("Download(%s) = %q, %v", path, got, err)
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestErrorBody(t *testing.T) {
	cases := map[string]string{
		"<project/>":              "<project/>",
		"  line one\n line two  ": "line one line two",
		"<!DOCTYPE html>\n<html><head><title>429 - Nexus</title></head><body>Too many</body></html>": "429 - Nexus",
		"<HTML><BODY>no title</BODY></HTML>": "",
		"{\"a\":1}":                          `{"a":1}`,
	}
	for in, want := range cases {
		if got := errorBody([]byte(in)); got != want {
			t.Errorf("errorBody(%q) = %q, want %q", in, got, want)
		}
	}
	if got := errorBody([]byte(strings.Repeat("x", 300))); got != strings.Repeat("x", 200)+"..." {
		t.Errorf("a long body must be cut to 200 characters, got %d", len(got))
	}
}

func TestDetectFailureNamesTheAnswers(t *testing.T) {
	// A proxy that answers 503 on every path: the message must say so.
	_, srv := newFake(t, 503, 503)
	cl := New(srv.URL, "repo", KindAuto, "", "", srv.Client(), nil)
	_, err := cl.ListVersion(context.Background(), gav1)
	if err == nil {
		t.Fatal("want an error")
	}
	msg := err.Error()
	for _, want := range []string{"cannot detect Nexus version", "/service/rest/v1/status answered HTTP 503", "/service/local/status answered HTTP 503", "set api explicitly"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error %q does not contain %q", msg, want)
		}
	}
}

// Nexus 3.99 answers the listing with every component of the repository,
// whatever was asked for. The client must keep the asked GAV only.
func TestNexus3ListingIsFilteredByExactGAV(t *testing.T) {
	const everything = `{"items": [
  {"group":"com.example","name":"lib-a","version":"1.0.0","assets":[
    {"path":"/com/example/lib-a/1.0.0/lib-a-1.0.0.jar","fileSize":10,"checksum":{"sha1":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}},
    {"path":"/com/example/lib-a/1.0.0/lib-a-1.0.0.pom","fileSize":5,"checksum":{"sha1":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}}]},
  {"group":"com.example","name":"lib-a","version":"2.0.0","assets":[
    {"path":"/com/example/lib-a/2.0.0/lib-a-2.0.0.jar","fileSize":10}]},
  {"group":"com.example","name":"lib-b","version":"1.0.0","assets":[
    {"path":"/com/example/lib-b/1.0.0/lib-b-1.0.0.jar","fileSize":10}]},
  {"group":"org.other","name":"lib-a","version":"1.0.0","assets":[
    {"path":"/org/other/lib-a/1.0.0/lib-a-1.0.0.jar","fileSize":10}]}
], "continuationToken": null}`

	for name, endpoints := range map[string][]string{
		// search answers like components do, or is missing altogether.
		"search ignores filters": {"/service/rest/v1/search", "/service/rest/v1/components"},
		"no search endpoint":     {"/service/rest/v1/components"},
	} {
		t.Run(name, func(t *testing.T) {
			f, srv := newFake(t, 200, 404)
			served := map[string]bool{}
			for _, e := range endpoints {
				served[e] = true
			}
			f.onGet = func(r *http.Request) (int, string, bool) {
				if served[r.URL.Path] {
					return 200, everything, true
				}
				return 0, "", false
			}
			cl := New(srv.URL, "repo", KindNexus3, "u", "p", srv.Client(), nil)

			files, err := cl.ListVersion(context.Background(), gav1)
			if err != nil {
				t.Fatalf("ListVersion: %v", err)
			}
			var paths []string
			for _, fl := range files {
				paths = append(paths, strings.TrimPrefix(fl.Path, "com/example/lib-a/1.0.0/"))
			}
			if want := "lib-a-1.0.0.jar,lib-a-1.0.0.pom"; strings.Join(paths, ",") != want {
				t.Fatalf("listing = %v, want %s (and without a leading slash)", paths, want)
			}
			if files[0].SHA1 != "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
				t.Fatalf("SHA-1 = %q", files[0].SHA1)
			}
		})
	}

	// A component that is not there is not found, even when the repository
	// is not empty.
	f, srv := newFake(t, 200, 404)
	f.onGet = func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/rest/v1/search" || r.URL.Path == "/service/rest/v1/components" {
			return 200, everything, true
		}
		return 0, "", false
	}
	cl := New(srv.URL, "repo", KindNexus3, "u", "p", srv.Client(), nil)
	for _, missing := range []gav.GAV{
		{GroupID: "com.example", ArtifactID: "lib-a", Version: "3.0.0"},
		{GroupID: "com.example", ArtifactID: "lib-a", Version: "1"},
		{GroupID: "com.example", ArtifactID: "nope", Version: "1.0.0"},
		{GroupID: "com.exampl", ArtifactID: "lib-a", Version: "1.0.0"},
	} {
		if _, err := cl.ListVersion(context.Background(), missing); !errors.Is(err, ErrNotFound) {
			t.Fatalf("ListVersion(%s): error = %v, want ErrNotFound", missing, err)
		}
	}
}

func TestFileExtension(t *testing.T) {
	for pom, want := range map[string]string{
		"<project><artifactId>a</artifactId></project>":               "jar",
		"<project><packaging>  aar </packaging></project>":            "aar",
		"<project><packaging>bundle</packaging></project>":            "jar",
		"<project><packaging>maven-plugin</packaging></project>":      "jar",
		"<project><packaging>POM</packaging></project>":               "pom",
		"<project>\n  <packaging>war</packaging>\n  <x/>\n</project>": "war",
	} {
		if got := fileExtension([]byte(pom)); got != want {
			t.Errorf("fileExtension(%q) = %q, want %q", pom, got, want)
		}
	}
}

// A proxy repository lists nothing until the files were requested once.
func TestNexus3ProxyIsWarmedUp(t *testing.T) {
	const dir = "com/example/lib-a/1.0.0"
	const pomURL = "/repository/repo/" + dir + "/lib-a-1.0.0.pom"
	const jarURL = "/repository/repo/" + dir + "/lib-a-1.0.0.jar"
	f, srv := newFake(t, 200, 404)
	var mu sync.Mutex
	fetched := map[string]bool{}
	polls := 0
	f.onGet = func(r *http.Request) (int, string, bool) {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/service/rest/v1/search":
			// Like Nexus, the listing shows the component only some
			// polls after the files arrived.
			if fetched[pomURL] && fetched[jarURL] {
				polls++
				if polls < 3 {
					return 200, `{"items":[]}`, true
				}
			}
			if fetched[pomURL] && fetched[jarURL] {
				return 200, `{"items":[{"group":"com.example","name":"lib-a","version":"1.0.0","assets":[{"path":"/` + dir + `/lib-a-1.0.0.jar","fileSize":3},{"path":"/` + dir + `/lib-a-1.0.0.pom","fileSize":5}]}]}`, true
			}
			return 200, `{"items":[]}`, true
		case pomURL:
			fetched[r.URL.Path] = true
			return 200, "<project><packaging>jar</packaging></project>", true
		case jarURL:
			fetched[r.URL.Path] = true
			return 200, "jar", true
		}
		return 0, "", false
	}
	cl := New(srv.URL, "repo", KindNexus3, "u", "p", srv.Client(), nil)
	files, err := cl.ListVersion(context.Background(), gav1)
	if err != nil {
		t.Fatalf("ListVersion: %v", err)
	}
	if len(files) != 2 || files[0].Path != dir+"/lib-a-1.0.0.jar" {
		t.Fatalf("listing after the warm-up = %+v", files)
	}
	if polls != 3 {
		t.Fatalf("the listing was polled %d times after the warm-up, want 3", polls)
	}

	// Without a POM on the proxy the component is not found, and the
	// artifact is not requested.
	f2, srv2 := newFake(t, 200, 404)
	var jarAsked bool
	searches := 0
	f2.onGet = func(r *http.Request) (int, string, bool) {
		if r.URL.Path == "/service/rest/v1/search" {
			searches++
			return 200, `{"items":[]}`, true
		}
		if strings.HasSuffix(r.URL.Path, ".jar") {
			jarAsked = true
		}
		return 0, "", false
	}
	cl2 := New(srv2.URL, "repo", KindNexus3, "u", "p", srv2.Client(), nil)
	started := time.Now()
	if _, err := cl2.ListVersion(context.Background(), gav1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ListVersion: error = %v, want ErrNotFound", err)
	}
	if jarAsked {
		t.Fatal("the artifact must not be requested when the POM is missing")
	}
	// Without a POM there is nothing to wait for: the GAV is missing now.
	if searches != 1 || time.Since(started) > listingWait {
		t.Fatalf("a missing GAV must cost one listing and no wait, got %d listings in %s", searches, time.Since(started))
	}
}

// Nexus 3.99 lists the builds of a snapshot as components of their own; the
// base version alone has only the base-named files.
func TestNexus3SnapshotBuildsAreListed(t *testing.T) {
	const dir = "/com/example/lib-a/1.0-SNAPSHOT"
	pages := map[string]string{
		"1.0-SNAPSHOT":          `{"items":[{"group":"com.example","name":"lib-a","version":"1.0-SNAPSHOT","assets":[{"path":"` + dir + `/lib-a-1.0-SNAPSHOT.jar","fileSize":3},{"path":"` + dir + `/lib-a-1.0-SNAPSHOT.pom","fileSize":5}]}]}`,
		"1.0-20261217.101500-7": `{"items":[{"group":"com.example","name":"lib-a","version":"1.0-20261217.101500-7","assets":[{"path":"` + dir + `/lib-a-1.0-20261217.101500-7.jar","fileSize":3}]}]}`,
		"1.0-20261217.090000-6": `{"items":[{"group":"com.example","name":"lib-a","version":"1.0-20261217.090000-6","assets":[{"path":"` + dir + `/lib-a-1.0-20261217.090000-6.jar","fileSize":3}]}]}`,
		"":                      `{"items":[{"group":"com.example","name":"lib-a","version":"1.0-SNAPSHOT","assets":[{"path":"` + dir + `/lib-a-1.0-SNAPSHOT.jar","fileSize":3}]},{"group":"com.example","name":"lib-a","version":"1.0-20261217.101500-7","assets":[{"path":"` + dir + `/lib-a-1.0-20261217.101500-7.jar","fileSize":3}]},{"group":"com.example","name":"lib-a","version":"1.0-20261217.090000-6","assets":[{"path":"` + dir + `/lib-a-1.0-20261217.090000-6.jar","fileSize":3}]},{"group":"com.example","name":"lib-a","version":"2.0-SNAPSHOT","assets":[{"path":"/com/example/lib-a/2.0-SNAPSHOT/lib-a-2.0-SNAPSHOT.jar","fileSize":3}]}]}`,
	}
	for name, meta := range map[string]string{
		// With the metadata only the current build is asked for.
		"with metadata": `<?xml version="1.0"?><metadata><versioning><snapshot><timestamp>20261217.101500</timestamp><buildNumber>7</buildNumber></snapshot></versioning></metadata>`,
		// Without it every build is listed and the plan picks by file names.
		"without metadata": "",
	} {
		t.Run(name, func(t *testing.T) {
			f, srv := newFake(t, 200, 404)
			f.onGet = func(r *http.Request) (int, string, bool) {
				if r.URL.Path == "/service/rest/v1/search" {
					return 200, pages[r.URL.Query().Get("version")], true
				}
				if strings.HasSuffix(r.URL.Path, "/maven-metadata.xml") {
					if meta == "" {
						return 404, "", true
					}
					return 200, meta, true
				}
				return 0, "", false
			}
			cl := New(srv.URL, "repo", KindNexus3, "u", "p", srv.Client(), nil)
			g := gav.GAV{GroupID: "com.example", ArtifactID: "lib-a", Version: "1.0-SNAPSHOT"}
			files, err := cl.ListVersion(context.Background(), g)
			if err != nil {
				t.Fatalf("ListVersion: %v", err)
			}
			var names []string
			for _, fl := range files {
				names = append(names, fl.Name())
			}
			sort.Strings(names)
			want := "lib-a-1.0-20261217.101500-7.jar,lib-a-1.0-SNAPSHOT.jar,lib-a-1.0-SNAPSHOT.pom"
			if meta == "" {
				want = "lib-a-1.0-20261217.090000-6.jar," + want
			}
			if got := strings.Join(names, ","); got != want {
				t.Fatalf("listing = %s, want %s", got, want)
			}
		})
	}
}
