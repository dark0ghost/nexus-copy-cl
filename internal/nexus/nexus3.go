package nexus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"nexus-copy-cli/internal/gav"
	"regexp"
	"sort"
	"strings"
	"time"
)

const smallReadLimit = 1024 * 1024

type nexus3 struct {
	c *conn
}

func (n *nexus3) Kind() Kind { return KindNexus3 }

type n3Repository struct {
	Name   string `json:"name"`
	Format string `json:"format"`
	Type   string `json:"type"`
}

type n3Settings struct {
	Name  string `json:"name"`
	Maven struct {
		VersionPolicy string `json:"versionPolicy"`
	} `json:"maven"`
}

func (n *nexus3) RepoInfo(ctx context.Context, repo string) (RepoInfo, error) {
	var repos []n3Repository
	if err := n.c.getJSON(ctx, n.c.baseURL+"/service/rest/v1/repositories", &repos, nil); err != nil {
		return RepoInfo{}, fmt.Errorf("repository %q: %w", repo, err)
	}
	info := RepoInfo{Name: repo}
	found := false
	for _, r := range repos {
		if r.Name == repo {
			info.Format, info.Type, found = r.Format, r.Type, true
			break
		}
	}
	if !found {
		return RepoInfo{}, fmt.Errorf("repository %q: %w", repo, ErrNotFound)
	}
	var settings []n3Settings
	if err := n.c.getJSON(ctx, n.c.baseURL+"/service/rest/v1/repositorySettings", &settings, nil); err == nil {
		for _, s := range settings {
			if s.Name == repo {
				info.VersionPolicy = s.Maven.VersionPolicy
				break
			}
		}
	}
	return info, nil
}

// n3Component is an item of the Components and the Search APIs. Both give
// the same shape; only their filtering differs.
type n3Component struct {
	Group   string `json:"group"`
	Name    string `json:"name"`
	Version string `json:"version"`
	Assets  []struct {
		Path     string `json:"path"`
		FileSize int64  `json:"fileSize"`
		Checksum struct {
			SHA1 string `json:"sha1"`
		} `json:"checksum"`
	} `json:"assets"`
}

type n3ComponentPage struct {
	Items             []n3Component `json:"items"`
	ContinuationToken string        `json:"continuationToken"`
}

func (n *nexus3) ListVersion(ctx context.Context, g gav.GAV) ([]File, error) {
	components, err := n.componentsOf(ctx, g)
	if err != nil {
		if isNotFound(err) {
			return nil, fmt.Errorf("component %s in repository %q: %w", g.String(), n.c.repo, ErrNotFound)
		}
		return nil, err
	}
	if len(components) == 0 {
		present, err := n.warmProxy(ctx, g)
		if err != nil {
			return nil, err
		}
		// The POM is there but the listing does not know the component
		// yet: a proxy indexes what it just fetched, and Nexus shows a
		// component in its listings about two seconds after the upload.
		// Give it a few seconds before calling the GAV missing.
		for i := 0; present && i < listingWaitAttempts; i++ {
			if components, err = n.componentsOf(ctx, g); err != nil || len(components) > 0 {
				break
			}
			if err = pause(ctx, listingWait); err != nil {
				return nil, err
			}
		}
		if err != nil {
			return nil, err
		}
	}
	byPath := make(map[string]File)
	dir := g.DirPath()
	for _, c := range components {
		for _, a := range c.Assets {
			// Nexus reports asset paths with a leading slash
			// ("/com/example/..."); a File path is relative to the
			// repository root.
			p := strings.TrimPrefix(a.Path, "/")
			if p == "" || !strings.HasPrefix(p, dir+"/") {
				continue
			}
			if _, ok := byPath[p]; ok {
				continue
			}
			byPath[p] = File{Path: p, Size: a.FileSize, SHA1: a.Checksum.SHA1}
		}
	}
	if len(byPath) == 0 {
		return nil, fmt.Errorf("component %s in repository %q: %w", g.String(), n.c.repo, ErrNotFound)
	}
	files := make([]File, 0, len(byPath))
	for _, f := range byPath {
		files = append(files, f)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

// componentsOf returns the components of exactly one GAV: its base
// component and, for a snapshot, the components of its timestamped builds.
//
// The server-side filters are never trusted: Nexus 3.99 answers
// /components with every component of the repository whatever namespace,
// name and version are asked for, and copying "whatever came back" would
// copy other artifacts. Every page is filtered here by the exact
// coordinates. The Search API is used because it still filters on the
// server, which keeps a large repository from being paged through; if a
// server does not have it, /components is read instead.
func (n *nexus3) componentsOf(ctx context.Context, g gav.GAV) ([]n3Component, error) {
	base, err := n.search(ctx, g, g.Version)
	if err != nil {
		return nil, err
	}
	if !g.IsSnapshot() {
		return base, nil
	}
	// Nexus 3.99 lists every build of a snapshot as a component of its own.
	// The current build is named by maven-metadata.xml; without the file,
	// every version of the artifact is read and filtered.
	if build, ok := n.buildVersion(ctx, g); ok {
		builds, err := n.search(ctx, g, build)
		if err != nil {
			return nil, err
		}
		return append(base, builds...), nil
	}
	all, err := n.search(ctx, g, "")
	if err != nil {
		return nil, err
	}
	return append(base, matching(all, g)...), nil
}

// search lists the artifact in one version, or in every version when
// version is empty.
func (n *nexus3) search(ctx context.Context, g gav.GAV, version string) ([]n3Component, error) {
	q := url.Values{}
	q.Set("repository", n.c.repo)
	q.Set("group", g.GroupID)
	q.Set("name", g.ArtifactID)
	if version != "" {
		q.Set("version", version)
	}
	components, err := n.listPages(ctx, n.c.baseURL+"/service/rest/v1/search", q)
	if err == nil {
		return matching(components, g), nil
	}
	if !isEndpointMissing(err) {
		return nil, err
	}
	// No Search API: /components takes the same coordinates under other
	// names, and filters them or not.
	byNamespace := url.Values{}
	byNamespace.Set("repository", n.c.repo)
	byNamespace.Set("namespace", g.GroupID)
	byNamespace.Set("name", g.ArtifactID)
	if version != "" {
		byNamespace.Set("version", version)
	}
	components, err = n.listPages(ctx, n.c.baseURL+"/service/rest/v1/components", byNamespace)
	if err != nil {
		return nil, err
	}
	return matching(components, g), nil
}

var (
	timestampRe   = regexp.MustCompile(`<timestamp>([^<]+)</timestamp>`)
	buildNumberRe = regexp.MustCompile(`<buildNumber>(\d+)</buildNumber>`)
)

// buildVersion reads the version of the current build of a snapshot from
// maven-metadata.xml of the source: base-timestamp-buildNumber.
func (n *nexus3) buildVersion(ctx context.Context, g gav.GAV) (string, bool) {
	data, err := n.ReadSmall(ctx, g.DirPath()+"/maven-metadata.xml", 1024*1024)
	if err != nil {
		return "", false
	}
	ts := timestampRe.FindSubmatch(data)
	bn := buildNumberRe.FindSubmatch(data)
	if ts == nil || bn == nil {
		return "", false
	}
	v := strings.TrimSuffix(g.Version, "-SNAPSHOT") + "-" + string(ts[1]) + "-" + string(bn[1])
	return v, g.IsBuildVersion(v)
}

// matching keeps the components of one GAV. A SNAPSHOT version is answered
// as its base component and, by Nexus 3.99, as one component per
// timestamped build; the build files live in the version directory too.
func matching(components []n3Component, g gav.GAV) []n3Component {
	var out []n3Component
	for _, c := range components {
		if c.Group == g.GroupID && c.Name == g.ArtifactID && (c.Version == g.Version || g.IsBuildVersion(c.Version)) {
			out = append(out, c)
		}
	}
	return out
}

var packagingRe = regexp.MustCompile(`(?s)<packaging>\s*([^<\s]+)\s*</packaging>`)

// fileExtension returns the extension of the main artifact of a POM.
// Most Maven packagings name their file; some do not, and a POM without
// <packaging> is a jar.
func fileExtension(pom []byte) string {
	packaging := "jar"
	if m := packagingRe.FindSubmatch(pom); m != nil {
		packaging = strings.ToLower(string(m[1]))
	}
	switch packaging {
	case "bundle", "maven-plugin":
		return "jar"
	}
	return packaging
}

// warmProxy asks the repository for the POM and the main artifact of the
// GAV. A proxy repository lists nothing for an artifact nobody ever asked it
// for: the files have to be requested once before they show up in a listing.
// Only these two are requested; classifier variants stay unknown.
//
// present reports whether the POM exists: when it does, the component is on
// the server, listed or not.
func (n *nexus3) warmProxy(ctx context.Context, g gav.GAV) (present bool, err error) {
	dir := g.DirPath()
	base := dir + "/" + g.ArtifactID + "-" + g.Version
	data, err := n.ReadSmall(ctx, base+".pom", 1024*1024)
	if err != nil {
		// Without a POM the component is not there; the listing says so.
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	resp, err := n.c.do(ctx, "GET", n.c.contentURL3(base+"."+fileExtension(data)), nil, -1, nil)
	if err != nil {
		return true, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return true, ctx.Err()
}

// How long a listing that stays empty after the POM was found is given: a
// few seconds in all, interruptible.
const (
	listingWait         = time.Second
	listingWaitAttempts = 5
)

func pause(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// isEndpointMissing reports whether the server does not have the endpoint
// or the repository: an older Nexus, or a proxy that hides the path.
func isEndpointMissing(err error) bool {
	var se *statusError
	if errors.As(err, &se) {
		return se.Code == 400 || se.Code == 404 || se.Code == 405
	}
	return isNotFound(err)
}

func (n *nexus3) listPages(ctx context.Context, endpoint string, q url.Values) ([]n3Component, error) {
	var all []n3Component
	token := ""
	for {
		params := q
		if token != "" {
			params = url.Values{}
			for k, v := range q {
				params[k] = v
			}
			params.Set("continuationToken", token)
		}
		var page n3ComponentPage
		if err := n.c.getJSON(ctx, endpoint+"?"+params.Encode(), &page, nil); err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		token = page.ContinuationToken
		if token == "" {
			return all, nil
		}
	}
}

func isNotFound(err error) bool {
	return errors.Is(err, ErrNotFound)
}

func (n *nexus3) ReadSmall(ctx context.Context, path string, max int64) ([]byte, error) {
	if max <= 0 {
		max = smallReadLimit
	}
	return n.c.readSmall(ctx, n.c.contentURL3(path), max)
}

func (n *nexus3) Stat(ctx context.Context, path string) (bool, string, error) {
	return n.c.stat(ctx, n.c.contentURL3(path))
}

func (n *nexus3) Download(ctx context.Context, path string) (io.ReadCloser, int64, error) {
	rawURL := n.c.contentURL3(path)
	resp, err := n.c.do(ctx, "GET", rawURL, nil, -1, nil)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != 200 {
		defer resp.Body.Close()
		return nil, 0, statusErrFrom(resp, rawURL)
	}
	return resp.Body, resp.ContentLength, nil
}

func (n *nexus3) Upload(ctx context.Context, path string, r io.Reader, size int64) error {
	return n.c.put(ctx, n.c.contentURL3(path), r, size)
}

type nexus2 struct {
	c *conn
}

func (n *nexus2) Kind() Kind { return KindNexus2 }

type n2Repositories struct {
	Data []struct {
		ID         string `json:"id"`
		Format     string `json:"format"`
		RepoType   string `json:"repoType"`
		RepoPolicy string `json:"repoPolicy"`
	} `json:"data"`
}

func (n *nexus2) RepoInfo(ctx context.Context, repo string) (RepoInfo, error) {
	var list n2Repositories
	if err := n.c.getJSON(ctx, n.c.baseURL+"/service/local/repositories", &list, nil); err != nil {
		return RepoInfo{}, fmt.Errorf("repository %q: %w", repo, err)
	}
	info := RepoInfo{Name: repo}
	found := false
	for _, r := range list.Data {
		if r.ID == repo {
			info.Format, info.Type = r.Format, r.RepoType
			found = true
			break
		}
	}
	if !found {
		return RepoInfo{}, fmt.Errorf("repository %q: %w", repo, ErrNotFound)
	}
	return info, nil
}

type n2Listing struct {
	Data []struct {
		Text       string `json:"text"`
		Leaf       bool   `json:"leaf"`
		SizeOnDisk int64  `json:"sizeOnDisk"`
	} `json:"data"`
}

func (n *nexus2) ListVersion(ctx context.Context, g gav.GAV) ([]File, error) {
	dir := g.DirPath()
	rawURL := n.c.contentURL2(dir) + "/"
	var listing n2Listing
	if err := n.c.getJSON(ctx, rawURL, &listing, nil); err != nil {
		if isNotFound(err) {
			return nil, fmt.Errorf("version directory of %s in repository %q: %w", g.String(), n.c.repo, ErrNotFound)
		}
		return nil, err
	}
	var files []File
	for _, item := range listing.Data {
		if !item.Leaf || item.Text == "" {
			continue
		}
		files = append(files, File{Path: dir + "/" + item.Text, Size: item.SizeOnDisk})
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("version directory of %s in repository %q: %w", g.String(), n.c.repo, ErrNotFound)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

func (n *nexus2) ReadSmall(ctx context.Context, path string, max int64) ([]byte, error) {
	if max <= 0 {
		max = smallReadLimit
	}
	return n.c.readSmall(ctx, n.c.contentURL2(path), max)
}

func (n *nexus2) Stat(ctx context.Context, path string) (bool, string, error) {
	return n.c.stat(ctx, n.c.contentURL2(path))
}

func (n *nexus2) Download(ctx context.Context, path string) (io.ReadCloser, int64, error) {
	rawURL := n.c.contentURL2(path)
	resp, err := n.c.do(ctx, "GET", rawURL, nil, -1, nil)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != 200 {
		defer resp.Body.Close()
		return nil, 0, statusErrFrom(resp, rawURL)
	}
	return resp.Body, resp.ContentLength, nil
}

func (n *nexus2) Upload(ctx context.Context, path string, r io.Reader, size int64) error {
	return n.c.put(ctx, n.c.contentURL2(path), r, size)
}

func decodeJSON(r io.Reader, out any) error {
	dec := json.NewDecoder(r)
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("not valid JSON: %w", err)
	}
	return nil
}
