package transfer

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/nexus"
)

var (
	benchItems  []*PlanItem
	benchPlan   *Plan
	benchErr    error
	benchStats  Stats
	benchString string
)

// benchPopulatedRepo returns an in-memory source holding n release GAVs and
// n/2 snapshot GAVs (with maven-metadata.xml), as a real Nexus 3 would.
func benchPopulatedRepo(n int) *fakeRepo {
	src := newFakeRepo()
	for i := 0; i < n; i++ {
		g := gav.GAV{GroupID: "com.example.group", ArtifactID: fmt.Sprintf("lib-%d", i), Version: "1.0.0"}
		dir := g.DirPath()
		base := fmt.Sprintf("%s/lib-%d-1.0.0", dir, i)
		var listing []nexus.File
		for _, ext := range []string{"pom", "jar", "sources.jar", "javadoc.jar", "tests.jar"} {
			path := base + "." + ext
			data := []byte("content of " + path)
			src.files[path] = data
			listing = append(listing, nexus.File{Path: path, Size: int64(len(data))})
			src.files[path+".sha1"] = []byte(hex.EncodeToString(sha1Sum(data)) + "  " + path)
			listing = append(listing, nexus.File{Path: path + ".sha1", Size: 51})
		}
		src.listing[dir] = listing
	}
	for i := 0; i < n/2; i++ {
		g := gav.GAV{GroupID: "com.example.group", ArtifactID: fmt.Sprintf("lib-%d", i), Version: "1.1.0-SNAPSHOT"}
		dir := g.DirPath()
		var listing []nexus.File
		var sb strings.Builder
		fmt.Fprintf(&sb, `<?xml version="1.0"?><metadata><versioning><snapshot><timestamp>20261215.101500</timestamp><buildNumber>7</buildNumber></snapshot><snapshotVersions>`)
		for _, ext := range []string{"pom", "jar", "sources.jar"} {
			tsPath := fmt.Sprintf("%s/lib-%d-1.1.0-20261215.101500-7.%s", dir, i, ext)
			data := []byte("snapshot content of " + tsPath)
			src.files[tsPath] = data
			listing = append(listing, nexus.File{Path: tsPath, Size: int64(len(data))})
			base := fmt.Sprintf("%s/lib-%d-1.1.0-SNAPSHOT.%s", dir, i, ext)
			src.files[base] = []byte("base " + ext)
			listing = append(listing, nexus.File{Path: base, Size: 1024})
			fmt.Fprintf(&sb, `<snapshotVersion><extension>%s</extension><value>1.1.0-20261215.101500-7</value></snapshotVersion>`, ext)
		}
		sb.WriteString(`</snapshotVersions></versioning></metadata>`)
		src.meta[dir+"/"+metadataName] = sb.String()
		stale := fmt.Sprintf("%s/lib-%d-1.1.0-20261214.090000-6.jar", dir, i)
		src.files[stale] = []byte("stale")
		listing = append(listing, nexus.File{Path: stale, Size: 5}, nexus.File{Path: dir + "/" + metadataName, Size: 400})
		src.listing[dir] = listing
	}
	return src
}

func benchDest() Dest {
	return Dest{Client: newFakeRepo(), Repo: "releases", SnapshotRepo: "snapshots"}
}

func BenchmarkResolve(b *testing.B) {
	src := benchPopulatedRepo(2)
	dest := benchDest()
	ctx := context.Background()
	rel := gav.GAV{GroupID: "com.example.group", ArtifactID: "lib-0", Version: "1.0.0"}
	snap := gav.GAV{GroupID: "com.example.group", ArtifactID: "lib-0", Version: "1.1.0-SNAPSHOT"}
	b.Run("release", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchItems, benchErr = Resolve(ctx, src, rel, dest)
		}
		if benchErr != nil {
			b.Fatal(benchErr)
		}
	})
	b.Run("snapshot", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchItems, benchErr = Resolve(ctx, src, snap, dest)
		}
		if benchErr != nil {
			b.Fatal(benchErr)
		}
	})
}

func BenchmarkResolveAll(b *testing.B) {
	for _, n := range []int{100, 1000} {
		for _, conc := range []int{1, 8} {
			b.Run(fmt.Sprintf("n=%d/conc=%d", n, conc), func(b *testing.B) {
				src := benchPopulatedRepo(n)
				dest := benchDest()
				gs := make([]gav.GAV, 0, n+n/2)
				for i := 0; i < n; i++ {
					gs = append(gs, gav.GAV{GroupID: "com.example.group", ArtifactID: fmt.Sprintf("lib-%d", i), Version: "1.0.0"})
				}
				for i := 0; i < n/2; i++ {
					gs = append(gs, gav.GAV{GroupID: "com.example.group", ArtifactID: fmt.Sprintf("lib-%d", i), Version: "1.1.0-SNAPSHOT"})
				}
				ctx := context.Background()
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					benchPlan, benchErr = ResolveAll(ctx, src, gs, dest, conc)
				}
				if benchErr != nil || len(benchPlan.GAVErrors) > 0 {
					b.Fatalf("err=%v gavErrors=%d", benchErr, len(benchPlan.GAVErrors))
				}
			})
		}
	}
}

func BenchmarkPreflight(b *testing.B) {
	dest := newFakeRepo()
	dest.repos["releases"] = nexus.RepoInfo{Name: "releases", Format: "maven2", Type: "hosted"}
	dest.repos["snapshots"] = nexus.RepoInfo{Name: "snapshots", Format: "maven2", Type: "hosted"}
	targets := []RepoTarget{{Name: "releases"}, {Name: "snapshots", Snapshot: true}}
	ctx := context.Background()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		benchErr = Preflight(ctx, dest, targets)
	}
	if benchErr != nil {
		b.Fatal(benchErr)
	}
}

func BenchmarkDecide(b *testing.B) {
	src := benchPopulatedRepo(40)
	dest := benchDest()
	ctx := context.Background()
	plan, err := ResolveAll(ctx, src, benchGAVList(40), dest, 8)
	if err != nil {
		b.Fatal(err)
	}
	half := plan.Items[:len(plan.Items)/2]
	for _, it := range half {
		dest.Client.(*fakeRepo).files[it.File.Path] = []byte("existing")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchErr = Decide(ctx, dest, plan.Items, false)
	}
	if benchErr != nil {
		b.Fatal(benchErr)
	}
}

func benchGAVList(n int) []gav.GAV {
	gs := make([]gav.GAV, 0, n+n/2)
	for i := 0; i < n; i++ {
		gs = append(gs, gav.GAV{GroupID: "com.example.group", ArtifactID: fmt.Sprintf("lib-%d", i), Version: "1.0.0"})
	}
	for i := 0; i < n/2; i++ {
		gs = append(gs, gav.GAV{GroupID: "com.example.group", ArtifactID: fmt.Sprintf("lib-%d", i), Version: "1.1.0-SNAPSHOT"})
	}
	return gs
}

// benchNexus3 is a minimal Nexus 3 fake served by httptest for the engine
// benchmark (content store + components listing).
type benchNexus3 struct {
	mu    sync.Mutex
	repo  string
	files map[string][]byte
	comps map[string]string
}

func newBenchNexus3(repo string) *benchNexus3 {
	return &benchNexus3{repo: repo, files: map[string][]byte{}, comps: map[string]string{}}
}

func (s *benchNexus3) sha1(path string) string {
	h := sha1.Sum(s.files[path])
	return hex.EncodeToString(h[:])
}

func (s *benchNexus3) addComponent(g gav.GAV, size int) []string {
	var paths []string
	for i := 0; i < size; i++ {
		path := fmt.Sprintf("%s/%s-%s-%02d.jar", g.DirPath(), g.ArtifactID, g.Version, i)
		s.files[path] = []byte(strings.Repeat("x", 1024) + " " + path)
		s.files[path+".sha1"] = []byte(s.sha1(path) + "  " + path)
		s.files[path+".md5"] = []byte("d41d8cd98f00b204e9800998ecf8427e  " + path)
		paths = append(paths, path)
	}
	type asset struct {
		Path     string `json:"path"`
		FileSize int64  `json:"fileSize"`
		Checksum struct {
			SHA1 string `json:"sha1"`
		} `json:"checksum"`
	}
	page := struct {
		Items []struct {
			Assets []asset `json:"assets"`
		} `json:"items"`
	}{}
	for _, p := range paths {
		a := asset{Path: p, FileSize: int64(len(s.files[p]))}
		a.Checksum.SHA1 = s.sha1(p)
		page.Items = append(page.Items, struct {
			Assets []asset `json:"assets"`
		}{Assets: []asset{a}})
	}
	out, _ := json.Marshal(page)
	s.comps[g.GroupID+"|"+g.ArtifactID+"|"+g.Version] = string(out)
	return paths
}

func (s *benchNexus3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/service/rest/v1/components":
		q := r.URL.Query()
		s.mu.Lock()
		body, ok := s.comps[q.Get("namespace")+"|"+q.Get("name")+"|"+q.Get("version")]
		s.mu.Unlock()
		if ok {
			_, _ = w.Write([]byte(body))
			return
		}
		_, _ = w.Write([]byte(`{"items": [], "continuationToken": null}`))
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/repository/")
	if rest == r.URL.Path {
		http.NotFound(w, r)
		return
	}
	path := rest[len(s.repo)+1:]
	switch r.Method {
	case http.MethodGet:
		if strings.HasSuffix(path, ".sha1") {
			base := strings.TrimSuffix(path, ".sha1")
			s.mu.Lock()
			data, ok := s.files[base]
			s.mu.Unlock()
			if !ok || strings.HasSuffix(base, ".sha1") || strings.HasSuffix(base, ".md5") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			h := sha1.Sum(data)
			_, _ = w.Write([]byte(hex.EncodeToString(h[:]) + "  " + base))
			return
		}
		s.mu.Lock()
		data, ok := s.files[path]
		s.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write(data)
	case http.MethodHead:
		s.mu.Lock()
		_, ok := s.files[path]
		s.mu.Unlock()
		if !ok {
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
		s.files[path] = body
		s.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func BenchmarkEngineRunHTTP(b *testing.B) {
	for _, tc := range []struct {
		gavs        int
		concurrency int
	}{
		{10, 4},
		{50, 4},
		{50, 16},
	} {
		b.Run(fmt.Sprintf("gavs=%d/conc=%d", tc.gavs, tc.concurrency), func(b *testing.B) {
			tempDir := b.TempDir()
			srcStore := newBenchNexus3("public")
			dstStore := newBenchNexus3("releases")
			var gavs []gav.GAV
			for i := 0; i < tc.gavs; i++ {
				g := gav.GAV{GroupID: "com.example.group", ArtifactID: fmt.Sprintf("lib-%d", i), Version: "1.0.0"}
				srcStore.addComponent(g, 1)
				gavs = append(gavs, g)
			}
			srcSrv := httptest.NewServer(srcStore)
			dstSrv := httptest.NewServer(dstStore)
			defer srcSrv.Close()
			defer dstSrv.Close()
			ctx := context.Background()
			dest := Dest{Client: nexus.New(dstSrv.URL, "releases", nexus.KindNexus3, "", "", dstSrv.Client(), nil), Repo: "releases"}
			srcClient := nexus.New(srcSrv.URL, "public", nexus.KindNexus3, "", "", srcSrv.Client(), nil)
			plan, err := ResolveAll(ctx, srcClient, gavs, dest, 8)
			if err != nil {
				b.Fatal(err)
			}
			if len(plan.Items) != tc.gavs*3 {
				b.Fatalf("plan has %d items, want %d", len(plan.Items), tc.gavs*3)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				dstStore.files = map[string][]byte{}
				engine := &Engine{
					Src:         srcClient,
					Dst:         dest.Client,
					Retrier:     &Retrier{Max: 1, Base: time.Millisecond, MaxDelay: 5 * time.Millisecond, Jitter: false},
					TempDir:     tempDir,
					Timeout:     30 * time.Second,
					Concurrency: tc.concurrency,
				}
				b.StartTimer()
				benchStats = engine.Run(ctx, plan)
			}
			if benchStats.Copied != len(plan.Items) || benchStats.Failed != 0 || benchStats.Dropped != 0 {
				b.Fatalf("stats = %+v, want %d copied", benchStats, len(plan.Items))
			}
		})
	}
}

func BenchmarkRetrierDo(b *testing.B) {
	ctx := context.Background()
	fast := &Retrier{Max: 3, Base: time.Microsecond, MaxDelay: 10 * time.Microsecond, Jitter: false}
	fastJitter := &Retrier{Max: 3, Base: time.Microsecond, MaxDelay: 10 * time.Microsecond, Jitter: true}
	ok := func(context.Context) error { return nil }
	srvErr := &nexus.StatusError{Code: 503, Status: "503 Service Unavailable", URL: "fake://x", RetryAfter: 0}
	always503 := func(context.Context) error { return srvErr }
	always404 := func(context.Context) error { return fmt.Errorf("x: %w", nexus.ErrNotFound) }
	attempts := 0
	failTwice := func(context.Context) error {
		attempts++
		if attempts%2 == 1 {
			return srvErr
		}
		return nil
	}
	b.Run("success", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchErr = fast.Do(ctx, ok)
		}
		if benchErr != nil {
			b.Fatal(benchErr)
		}
	})
	b.Run("successAfterRetry", func(b *testing.B) {
		attempts = 0
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchErr = fastJitter.Do(ctx, failTwice)
		}
		if benchErr != nil {
			b.Fatal(benchErr)
		}
	})
	b.Run("exhausted503", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchErr = fast.Do(ctx, always503)
		}
		if benchErr == nil {
			b.Fatal("want error")
		}
	})
	b.Run("nonRetryable404", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchErr = fast.Do(ctx, always404)
		}
		if benchErr == nil {
			b.Fatal("want error")
		}
	})
}

func BenchmarkRetryable(b *testing.B) {
	errs := []error{
		&nexus.StatusError{Code: 503, Status: "503", URL: "fake://x"},
		fmt.Errorf("x: %w", nexus.ErrNotFound),
		context.DeadlineExceeded,
		&shaMismatch{Got: "a", Want: "b"},
	}
	var ok bool
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ok = Retryable(errs[i%len(errs)])
	}
	_ = ok
}
