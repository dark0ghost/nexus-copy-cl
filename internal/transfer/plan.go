package transfer

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"

	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/nexus"
	"nexus-copy-cli/internal/snapshot"
)

const metadataName = "maven-metadata.xml"

const (
	DecisionCopy = "copy"
	DecisionSkip = "skip"
)

type PlanItem struct {
	GAV      gav.GAV
	File     nexus.File
	DestRepo string
	Optional bool
	Decision string
	Err      error
}

type GAVError struct {
	GAV gav.GAV
	Err error
}

func (e GAVError) Error() string {
	return e.GAV.String() + ": " + e.Err.Error()
}

type Plan struct {
	Items     []*PlanItem
	GAVErrors []GAVError
}

type Dest struct {
	Client         nexus.Client
	SnapshotClient nexus.Client
	Repo           string
	SnapshotRepo   string
}

func (d Dest) repoFor(g gav.GAV) string {
	if g.IsSnapshot() && d.SnapshotRepo != "" {
		return d.SnapshotRepo
	}
	return d.Repo
}

func (d Dest) clientFor(g gav.GAV) nexus.Client {
	if g.IsSnapshot() && d.SnapshotRepo != "" && d.SnapshotClient != nil {
		return d.SnapshotClient
	}
	return d.Client
}

func isChecksumName(name string) bool {
	return strings.HasSuffix(name, ".sha1") || strings.HasSuffix(name, ".md5")
}

func Resolve(ctx context.Context, src nexus.Client, g gav.GAV, dest Dest) ([]*PlanItem, error) {
	listing, err := src.ListVersion(ctx, g)
	if err != nil {
		return nil, err
	}
	var files []nexus.File
	if g.IsSnapshot() {
		var meta *snapshot.Metadata
		metaOnSource := false
		data, err := src.ReadSmall(ctx, path.Join(g.DirPath(), metadataName), 1024*1024)
		switch {
		case err == nil:
			meta, err = snapshot.Parse(data)
			if err != nil {
				return nil, err
			}
			metaOnSource = true
		case errors.Is(err, nexus.ErrNotFound):
		default:
			return nil, err
		}
		files = snapshot.Select(g, listing, meta, metaOnSource)
	} else {
		for _, f := range listing {
			if f.Name() != metadataName {
				files = append(files, f)
			}
		}
	}
	byName := make(map[string]nexus.File, len(files))
	var mains []nexus.File
	for _, f := range files {
		byName[f.Name()] = f
		if !isChecksumName(f.Name()) {
			mains = append(mains, f)
		}
	}
	dir := g.DirPath()
	repo := dest.repoFor(g)
	var items []*PlanItem
	for _, f := range mains {
		item := &PlanItem{GAV: g, File: f, DestRepo: repo}
		if f.SHA1 == "" {
			data, err := src.ReadSmall(ctx, f.Path+".sha1", 4096)
			switch {
			case err == nil:
				item.File.SHA1 = nexus.FirstSHA1Token(data)
			case errors.Is(err, nexus.ErrNotFound):
			default:
				return nil, err
			}
		}
		items = append(items, item)
	}
	for _, m := range mains {
		for _, suffix := range []string{".sha1", ".md5"} {
			cname := m.Name() + suffix
			if cf, ok := byName[cname]; ok {
				items = append(items, &PlanItem{GAV: g, File: cf, DestRepo: repo})
				continue
			}
			items = append(items, &PlanItem{
				GAV:      g,
				File:     nexus.File{Path: dir + "/" + cname},
				DestRepo: repo,
				Optional: true,
			})
		}
	}
	return items, nil
}

func ResolveAll(ctx context.Context, src nexus.Client, gs []gav.GAV, dest Dest, concurrency int) (*Plan, error) {
	type result struct {
		items []*PlanItem
		err   error
	}
	results := make([]result, len(gs))
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i, g := range gs {
		wg.Add(1)
		go func(i int, g gav.GAV) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				results[i] = result{err: ctx.Err()}
				return
			}
			defer func() { <-sem }()
			items, err := Resolve(ctx, src, g, dest)
			results[i] = result{items: items, err: err}
		}(i, g)
	}
	wg.Wait()
	plan := &Plan{}
	for i, r := range results {
		if r.err != nil {
			if errors.Is(r.err, context.Canceled) {
				return nil, r.err
			}
			plan.GAVErrors = append(plan.GAVErrors, GAVError{GAV: gs[i], Err: r.err})
			continue
		}
		plan.Items = append(plan.Items, r.items...)
	}
	return plan, nil
}

type RepoTarget struct {
	Name     string
	Snapshot bool
}

func Preflight(ctx context.Context, dest nexus.Client, targets []RepoTarget) error {
	// The same repository can be the target of releases and of snapshots.
	seen := make(map[RepoTarget]bool)
	for _, target := range targets {
		repo := target.Name
		if repo == "" || seen[target] {
			continue
		}
		seen[target] = true
		info, err := dest.RepoInfo(ctx, repo)
		if errors.Is(err, nexus.ErrNotFound) {
			return fmt.Errorf("repository %q not found on destination", repo)
		}
		if errors.Is(err, nexus.ErrUnauthorized) {
			return fmt.Errorf("no access to repository %q on destination (check credentials)", repo)
		}
		if err != nil {
			return fmt.Errorf("repository %q: %w", repo, err)
		}
		if !strings.HasPrefix(info.Format, "maven") {
			return fmt.Errorf("repository %q on destination is not a maven repository (format %q)", repo, info.Format)
		}
		if info.Type != "hosted" {
			return fmt.Errorf("repository %q on destination is %q, only hosted repositories accept uploads", repo, info.Type)
		}
		if dest.Kind() == nexus.KindNexus3 && info.VersionPolicy != "" {
			if target.Snapshot && info.VersionPolicy == "RELEASE" {
				return fmt.Errorf("repository %q does not accept SNAPSHOT versions (version policy RELEASE)", repo)
			}
			if !target.Snapshot && info.VersionPolicy == "SNAPSHOT" {
				return fmt.Errorf("repository %q does not accept release versions (version policy SNAPSHOT)", repo)
			}
		}
	}
	return nil
}

func Decide(ctx context.Context, dest Dest, items []*PlanItem, overwrite bool) error {
	for _, item := range items {
		if overwrite {
			item.Decision = DecisionCopy
			continue
		}
		client := dest.clientFor(item.GAV)
		exists, sha, err := client.Stat(ctx, item.File.Path)
		if err != nil {
			item.Err = err
			continue
		}
		switch {
		case !exists:
			item.Decision = DecisionCopy
		case sha == "" || item.File.SHA1 == "" || sha == item.File.SHA1:
			item.Decision = DecisionSkip
		default:
			item.Decision = DecisionCopy
		}
	}
	return ctx.Err()
}
