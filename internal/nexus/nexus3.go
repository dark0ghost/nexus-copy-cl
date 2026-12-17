package nexus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"nexus-copy-cli/internal/gav"
	"sort"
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

type n3ComponentPage struct {
	Items []struct {
		Assets []struct {
			Path     string `json:"path"`
			FileSize int64  `json:"fileSize"`
			Checksum struct {
				SHA1 string `json:"sha1"`
			} `json:"checksum"`
		} `json:"assets"`
	} `json:"items"`
	ContinuationToken string `json:"continuationToken"`
}

func (n *nexus3) ListVersion(ctx context.Context, g gav.GAV) ([]File, error) {
	q := url.Values{}
	q.Set("repository", n.c.repo)
	q.Set("namespace", g.GroupID)
	q.Set("name", g.ArtifactID)
	q.Set("version", g.Version)
	byPath := make(map[string]File)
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
		if err := n.c.getJSON(ctx, n.c.baseURL+"/service/rest/v1/components?"+params.Encode(), &page, nil); err != nil {
			if isNotFound(err) {
				return nil, fmt.Errorf("component %s in repository %q: %w", g.String(), n.c.repo, ErrNotFound)
			}
			return nil, err
		}
		for _, item := range page.Items {
			for _, a := range item.Assets {
				if a.Path == "" {
					continue
				}
				if _, ok := byPath[a.Path]; ok {
					continue
				}
				byPath[a.Path] = File{Path: a.Path, Size: a.FileSize, SHA1: a.Checksum.SHA1}
			}
		}
		token = page.ContinuationToken
		if token == "" {
			break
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
