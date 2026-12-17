package main

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var (
	count  atomic.Int64
	target *httputil.ReverseProxy
	mode   string
	n      int
	d      time.Duration
	scheme string
	host   string
)

func main() {
	if len(os.Args) != 4 {
		log.Fatal("usage: faultproxy LISTEN TARGET MODE")
	}
	u, err := url.Parse(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	mode = os.Args[3]
	if i := strings.IndexByte(mode, ':'); i >= 0 {
		if mode[:i] == "slowupload" {
			d, _ = time.ParseDuration(mode[i+1:])
		} else {
			n, _ = strconv.Atoi(mode[i+1:])
		}
		mode = mode[:i]
	}
	scheme, host = u.Scheme, u.Host
	target = httputil.NewSingleHostReverseProxy(u)
	target.FlushInterval = -1
	http.HandleFunc("/", handle)
	log.Printf("faultproxy %s -> %s, mode %s (n=%d, d=%s)", os.Args[1], os.Args[2], mode, n, d)
	log.Fatal(http.ListenAndServe(os.Args[1], nil))
}

// isContent reports whether the request touches a file of a repository.
func isContent(r *http.Request) bool {
	return strings.Contains(r.URL.Path, "/repository/")
}

func remaining() bool {
	return count.Add(1) <= int64(n)
}

func handle(w http.ResponseWriter, r *http.Request) {
	if !isContent(r) {
		target.ServeHTTP(w, r)
		return
	}
	switch mode {
	case "hang":
		<-r.Context().Done()
		return
	case "slowupload":
		if r.Method == http.MethodPut {
			time.Sleep(d)
		}
	case "unauth":
		if r.Method == http.MethodPut {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
	case "503":
		if remaining() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	case "retryafter":
		if remaining() {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
	case "drop":
		if r.Method == http.MethodGet && remaining() {
			drop(w, r, 1024)
			return
		}
	case "corrupt":
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, ".jar") && remaining() {
			corrupt(w, r)
			return
		}
	}
	target.ServeHTTP(w, r)
}

// drop streams the first n bytes of the response and closes the connection.
func drop(w http.ResponseWriter, r *http.Request, n int) {
	resp, err := forward(r)
	if err != nil {
		log.Printf("drop: forward: %v", err)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, v := range resp.Header {
		w.Header()[k] = v
	}
	w.WriteHeader(resp.StatusCode)
	hj, ok := w.(http.Hijacker)
	if !ok {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	conn, _, _ := hj.Hijack()
	defer conn.Close()
	fmt.Fprintf(conn, "HTTP/1.1 %d %s\r\nContent-Length: %d\r\nContent-Type: %s\r\n\r\n",
		resp.StatusCode, http.StatusText(resp.StatusCode), resp.ContentLength, resp.Header.Get("Content-Type"))
	written, _ := io.CopyN(conn, resp.Body, int64(n))
	log.Printf("drop: %s: sent %d of %d bytes, closing", r.URL.Path, written, resp.ContentLength)
}

// corrupt passes the body with one byte changed.
func corrupt(w http.ResponseWriter, r *http.Request) {
	resp, err := forward(r)
	if err != nil {
		log.Printf("corrupt: forward: %v", err)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if len(body) > 100 {
		body[len(body)/2] ^= 0xff
	}
	for k, v := range resp.Header {
		w.Header()[k] = v
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(resp.StatusCode)
	w.Write(body)
	log.Printf("corrupt: %s", r.URL.Path)
}

func forward(r *http.Request) (*http.Response, error) {
	req := r.Clone(r.Context())
	req.RequestURI = ""
	req.URL.Scheme = scheme
	req.URL.Host = host
	if r.Body != nil {
		data, _ := io.ReadAll(r.Body)
		req.Body = io.NopCloser(bytes.NewReader(data))
		req.ContentLength = int64(len(data))
	}
	return http.DefaultTransport.RoundTrip(req)
}
