// Package localrepo exposes a Maven repository laid out in a local directory
// (for example ~/.m2/repository) as a nexus.Client, so the same copy engine
// can read from and write to the file system.
package localrepo

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/nexus"
)

// Repo is a Maven repository stored under Root.
type Repo struct {
	Root string
}

var _ nexus.Client = (*Repo)(nil)

// New returns a repository rooted at dir.
func New(dir string) (*Repo, error) {
	if dir == "" {
		return nil, errors.New("local repository: directory is required")
	}
	return &Repo{Root: filepath.Clean(dir)}, nil
}

func (r *Repo) Kind() nexus.Kind { return nexus.KindLocal }

// permanent marks an error of the file system: permissions, a disk that is
// full or missing, a file where a directory was expected. Trying again a
// second later does not help, so the engine reports it at once.
func permanent(err error) error { return fsError{err} }

type fsError struct{ error }

func (e fsError) Unwrap() error { return e.error }

func (e fsError) Is(target error) bool { return target == nexus.ErrPermanent }

// resolve maps a repository path to a file system path. A repository path
// never escapes Root.
func (r *Repo) resolve(p string) (string, error) {
	clean := path.Clean("/" + p)
	if clean == "/" {
		return "", fmt.Errorf("local repository: empty path")
	}
	return filepath.Join(r.Root, filepath.FromSlash(clean)), nil
}

func (r *Repo) notFound(what string) error {
	return fmt.Errorf("%s not found in local repository %s: %w", what, r.Root, nexus.ErrNotFound)
}

func (r *Repo) RepoInfo(context.Context, string) (nexus.RepoInfo, error) {
	return nexus.RepoInfo{Name: filepath.Base(r.Root), Format: "maven2", Type: "hosted"}, nil
}

// tempPrefix marks the files of uploads in progress.
const tempPrefix = ".nxcopy-"

// listable reports whether a file of a version directory is an artifact.
// Maven leaves markers of failed or remote downloads next to the artifacts,
// per-repository metadata is meaningless outside the directory it was
// downloaded to, and a temp file is not an artifact yet.
func listable(name string) bool {
	if strings.HasPrefix(name, tempPrefix) || strings.HasPrefix(name, "maven-metadata") || name == "resolver-status.properties" {
		return false
	}
	for _, skip := range []string{".lastUpdated", ".part", ".part.lock"} {
		if strings.HasSuffix(name, skip) {
			return false
		}
	}
	return true
}

func (r *Repo) ListVersion(ctx context.Context, g gav.GAV) ([]nexus.File, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir := g.DirPath()
	full, err := r.resolve(dir)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, r.notFound("version directory of " + g.String())
		}
		return nil, permanent(fmt.Errorf("local repository: %w", err))
	}
	var files []nexus.File
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !e.Type().IsRegular() || !listable(name) {
			continue
		}
		info, err := e.Info()
		if errors.Is(err, os.ErrNotExist) {
			// An upload of another worker finished and renamed its temp
			// file between ReadDir and Info.
			continue
		}
		if err != nil {
			return nil, permanent(fmt.Errorf("local repository: %w", err))
		}
		files = append(files, nexus.File{Path: dir + "/" + name, Size: info.Size()})
	}
	if len(files) == 0 {
		return nil, r.notFound("version directory of " + g.String())
	}
	return files, nil
}

func (r *Repo) ReadSmall(ctx context.Context, p string, max int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	full, err := r.resolve(p)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, r.notFound("file " + p)
		}
		return nil, permanent(fmt.Errorf("local repository: %w", err))
	}
	defer f.Close()
	if max <= 0 {
		max = 1024 * 1024
	}
	data, err := io.ReadAll(io.LimitReader(f, max))
	if err != nil {
		return nil, permanent(fmt.Errorf("local repository: read %s: %w", p, err))
	}
	return data, nil
}

// Stat reports whether the file exists and its SHA-1. The checksum is always
// computed from the file itself: the .sha1 sidecar is often missing or stale.
func (r *Repo) Stat(ctx context.Context, p string) (bool, string, error) {
	if err := ctx.Err(); err != nil {
		return false, "", err
	}
	full, err := r.resolve(p)
	if err != nil {
		return false, "", err
	}
	f, err := os.Open(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, "", nil
		}
		return false, "", permanent(fmt.Errorf("local repository: %w", err))
	}
	defer f.Close()
	h := sha1.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, "", permanent(fmt.Errorf("local repository: read %s: %w", p, err))
	}
	return true, hex.EncodeToString(h.Sum(nil)), nil
}

func (r *Repo) Download(ctx context.Context, p string) (io.ReadCloser, int64, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	full, err := r.resolve(p)
	if err != nil {
		return nil, 0, err
	}
	f, err := os.Open(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, r.notFound("file " + p)
		}
		return nil, 0, permanent(fmt.Errorf("local repository: %w", err))
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, 0, permanent(fmt.Errorf("local repository: %w", err))
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, 0, r.notFound("file " + p)
	}
	return f, info.Size(), nil
}

// Upload writes the file next to its final place and renames it, so an
// interrupted upload never leaves a half-written artifact behind.
func (r *Repo) Upload(ctx context.Context, p string, src io.Reader, size int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	full, err := r.resolve(p)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return permanent(fmt.Errorf("local repository: create directory: %w", err))
	}
	tmp, err := os.CreateTemp(filepath.Dir(full), tempPrefix+"*")
	if err != nil {
		return permanent(fmt.Errorf("local repository: create temp file: %w", err))
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := io.Copy(tmp, src); err != nil {
		tmp.Close()
		return permanent(fmt.Errorf("local repository: write %s: %w", p, err))
	}
	if err := tmp.Close(); err != nil {
		return permanent(fmt.Errorf("local repository: write %s: %w", p, err))
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		return permanent(fmt.Errorf("local repository: chmod %s: %w", p, err))
	}
	if err := os.Rename(tmpName, full); err != nil {
		return permanent(fmt.Errorf("local repository: write %s: %w", p, err))
	}
	return nil
}
