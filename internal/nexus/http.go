package nexus

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"nexus-copy-cli/internal/gav"
)

type conn struct {
	baseURL string
	repo    string
	forced  Kind
	user    string
	pass    string
	hc      *http.Client
	log     *slog.Logger

	mu      sync.Mutex
	kind    Kind
	kindErr error
}

func newConn(baseURL, repo string, kind Kind, username, password string, hc *http.Client, log *slog.Logger) *conn {
	return &conn{
		baseURL: NormalizeBaseURL(baseURL),
		repo:    repo,
		forced:  kind,
		user:    username,
		pass:    password,
		hc:      hc,
		log:     log,
	}
}

func NormalizeBaseURL(u string) string {
	return strings.TrimRight(u, "/")
}

func escapeSegments(path string) string {
	parts := strings.Split(path, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

func (c *conn) contentURL3(path string) string {
	return c.baseURL + "/repository/" + url.PathEscape(c.repo) + "/" + escapeSegments(path)
}

func (c *conn) contentURL2(path string) string {
	return c.baseURL + "/service/local/repositories/" + url.PathEscape(c.repo) + "/content/" + escapeSegments(path)
}

func (c *conn) do(ctx context.Context, method, rawURL string, body io.Reader, size int64, hdr map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, err
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if c.user != "" {
		req.SetBasicAuth(c.user, c.pass)
	}
	if size >= 0 && body != nil {
		req.ContentLength = size
	}
	if c.log != nil {
		c.log.Debug("nexus request", "method", method, "url", rawURL)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	if c.log != nil {
		c.log.Debug("nexus response", "method", method, "url", rawURL, "status", resp.StatusCode)
	}
	return resp, nil
}

func statusErrFrom(resp *http.Response, rawURL string) *statusError {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return &statusError{
		Code:       resp.StatusCode,
		Status:     resp.Status,
		URL:        rawURL,
		Body:       errorBody(body),
		RetryAfter: retryAfterSeconds(resp.Header.Get("Retry-After")),
	}
}

// htmlTitleRe picks the <title> of an HTML error page.
var htmlTitleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// errorBody shortens the body of an error response for the error message.
// Nexus answers with a whole HTML page for some errors (for example a
// throttled account); only its title is worth printing.
func errorBody(body []byte) string {
	text := strings.TrimSpace(string(body))
	if strings.HasPrefix(strings.ToLower(text), "<!doctype") || strings.HasPrefix(strings.ToLower(text), "<html") {
		if m := htmlTitleRe.FindStringSubmatch(text); m != nil {
			text = m[1]
		} else {
			text = ""
		}
	}
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > 200 {
		return string(r[:200]) + "..."
	}
	return text
}

func retryAfterSeconds(v string) int {
	if v == "" {
		return -1
	}
	n := 0
	for _, r := range v {
		if r < '0' || r > '9' {
			return -1
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func (c *conn) getJSON(ctx context.Context, rawURL string, out any, hdr map[string]string) error {
	if hdr == nil {
		hdr = map[string]string{"Accept": "application/json"}
	}
	resp, err := c.do(ctx, "GET", rawURL, nil, -1, hdr)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return statusErrFrom(resp, rawURL)
	}
	if err := decodeJSON(resp.Body, out); err != nil {
		return fmt.Errorf("unexpected response from %s: %w", rawURL, err)
	}
	return nil
}

func (c *conn) readSmall(ctx context.Context, rawURL string, max int64) ([]byte, error) {
	resp, err := c.do(ctx, "GET", rawURL, nil, -1, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, statusErrFrom(resp, rawURL)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("response from %s exceeds %d bytes", rawURL, max)
	}
	return data, nil
}

func (c *conn) stat(ctx context.Context, contentURL string) (bool, string, error) {
	data, err := c.readSmall(ctx, contentURL+".sha1", 4096)
	if err == nil {
		if sha := sha1Token(data); sha != "" {
			return true, sha, nil
		}
	} else if !errors.Is(err, ErrNotFound) {
		return false, "", err
	}
	resp, err := c.do(ctx, "HEAD", contentURL, nil, -1, nil)
	if err != nil {
		return false, "", err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == 200:
		return true, "", nil
	case resp.StatusCode == 404:
		return false, "", nil
	default:
		return false, "", statusErrFrom(resp, contentURL)
	}
}

func sha1Token(data []byte) string {
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return ""
	}
	t := fields[0]
	if len(t) != 40 {
		return ""
	}
	if _, err := hex.DecodeString(t); err != nil {
		return ""
	}
	return t
}

func (c *conn) put(ctx context.Context, rawURL string, r io.Reader, size int64) error {
	resp, err := c.do(ctx, "PUT", rawURL, r, size, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return statusErrFrom(resp, rawURL)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func (c *conn) apiKind(ctx context.Context) (Kind, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.kind == KindNexus2 || c.kind == KindNexus3 {
		return c.kind, c.kindErr
	}
	if c.forced == KindNexus2 || c.forced == KindNexus3 {
		c.kind, c.kindErr = c.forced, nil
		return c.kind, nil
	}
	k, err := detect(ctx, c)
	c.kind, c.kindErr = k, err
	return k, err
}

func (c *conn) detectedKind() Kind {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.kind == KindNexus2 || c.kind == KindNexus3 {
		return c.kind
	}
	return KindAuto
}

func detect(ctx context.Context, c *conn) (Kind, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	rest, restErr := probe(ctx, c, c.baseURL+"/service/rest/v1/status")
	if restErr == nil && (rest == 200 || rest == 401) {
		return KindNexus3, nil
	}
	local, localErr := probe(ctx, c, c.baseURL+"/service/local/status")
	if localErr == nil && (local == 200 || local == 401) {
		return KindNexus2, nil
	}
	// Say what the server answered: a login page, a throttled account or a
	// wrong URL all land here, and "cannot detect" alone does not tell them
	// apart.
	return "", fmt.Errorf("cannot detect Nexus version at %s: /service/rest/v1/status %s, /service/local/status %s; check the URL or set api explicitly (nexus2/nexus3)",
		c.baseURL, describeProbe(rest, restErr), describeProbe(local, localErr))
}

func describeProbe(code int, err error) string {
	if err != nil {
		return "failed: " + err.Error()
	}
	return fmt.Sprintf("answered HTTP %d", code)
}

func probe(ctx context.Context, c *conn, rawURL string) (int, error) {
	resp, err := c.do(ctx, "GET", rawURL, nil, -1, nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 512))
	return resp.StatusCode, nil
}

type client struct {
	c *conn
}

func New(baseURL, repo string, kind Kind, username, password string, hc *http.Client, log *slog.Logger) Client {
	if hc == nil {
		hc = http.DefaultClient
	}
	return &client{c: newConn(baseURL, repo, kind, username, password, hc, log)}
}

func (cl *client) Kind() Kind {
	return cl.c.detectedKind()
}

func (cl *client) impl(ctx context.Context) (Client, error) {
	k, err := cl.c.apiKind(ctx)
	if err != nil {
		return nil, err
	}
	if k == KindNexus3 {
		return &nexus3{cl.c}, nil
	}
	return &nexus2{cl.c}, nil
}

func (cl *client) RepoInfo(ctx context.Context, repo string) (RepoInfo, error) {
	impl, err := cl.impl(ctx)
	if err != nil {
		return RepoInfo{}, err
	}
	return impl.RepoInfo(ctx, repo)
}

func (cl *client) ListVersion(ctx context.Context, g gav.GAV) ([]File, error) {
	impl, err := cl.impl(ctx)
	if err != nil {
		return nil, err
	}
	return impl.ListVersion(ctx, g)
}

func (cl *client) ReadSmall(ctx context.Context, path string, max int64) ([]byte, error) {
	impl, err := cl.impl(ctx)
	if err != nil {
		return nil, err
	}
	return impl.ReadSmall(ctx, path, max)
}

func (cl *client) Stat(ctx context.Context, path string) (bool, string, error) {
	impl, err := cl.impl(ctx)
	if err != nil {
		return false, "", err
	}
	return impl.Stat(ctx, path)
}

func (cl *client) Download(ctx context.Context, path string) (io.ReadCloser, int64, error) {
	impl, err := cl.impl(ctx)
	if err != nil {
		return nil, 0, err
	}
	return impl.Download(ctx, path)
}

func (cl *client) Upload(ctx context.Context, path string, r io.Reader, size int64) error {
	impl, err := cl.impl(ctx)
	if err != nil {
		return err
	}
	return impl.Upload(ctx, path, r, size)
}
