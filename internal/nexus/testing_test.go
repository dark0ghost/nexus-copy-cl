package nexus

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

type fakeNexus struct {
	mu       sync.Mutex
	hits     map[string]int
	files    map[string]string
	v1Status int
	v2Status int
	onGet    func(r *http.Request) (int, string, bool)
	onPut    func(r *http.Request) (int, bool)
}

func (f *fakeNexus) hit(method, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits[method+" "+path]++
}

func (f *fakeNexus) hitCount(method, path string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[method+" "+path]
}

func (f *fakeNexus) setFile(path, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.files[path] = body
}

func (f *fakeNexus) getFile(path string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.files[path]
}

func (f *fakeNexus) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.hit(r.Method, r.URL.Path)
	switch r.URL.Path {
	case "/service/rest/v1/status":
		w.WriteHeader(f.v1Status)
		_, _ = w.Write([]byte(`{"status":"OK"}`))
		return
	case "/service/local/status":
		w.WriteHeader(f.v2Status)
		return
	}
	switch r.Method {
	case http.MethodGet:
		if f.onGet != nil {
			code, body, handled := f.onGet(r)
			if handled {
				w.WriteHeader(code)
				if code == 200 && body != "" {
					_, _ = w.Write([]byte(body))
				}
				return
			}
		}
		if body := f.getFile(r.URL.Path); body != "" {
			_, _ = w.Write([]byte(body))
			return
		}
		http.Error(w, "not found", http.StatusNotFound)
	case http.MethodHead:
		if f.getFile(r.URL.Path) != "" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	case http.MethodPut:
		if f.onPut != nil {
			if code, handled := f.onPut(r); handled {
				w.WriteHeader(code)
				return
			}
		}
		b, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.setFile(r.URL.Path, string(b))
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func newFake(t *testing.T, v1Status, v2Status int) (*fakeNexus, *httptest.Server) {
	t.Helper()
	f := &fakeNexus{
		hits:     map[string]int{},
		files:    map[string]string{},
		v1Status: v1Status,
		v2Status: v2Status,
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	return string(data)
}
