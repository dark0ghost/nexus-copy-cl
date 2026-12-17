package config

import (
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	APIAuto   = "auto"
	APINexus2 = "nexus2"
	APINexus3 = "nexus3"
)

type Server struct {
	URL                string `yaml:"url"`
	Repository         string `yaml:"repository"`
	SnapshotRepository string `yaml:"snapshot_repository"`
	API                string `yaml:"api"`
	Username           string `yaml:"username"`
	Password           string `yaml:"password"`
}

type Config struct {
	Servers     map[string]Server `yaml:"servers"`
	Concurrency int               `yaml:"concurrency"`
}

func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("failed to determine config directory: %w", err)
	}
	return filepath.Join(dir, "nexus-copy-cli", "config.yaml"), nil
}

func Load(path string) (*Config, error) {
	explicit := path != ""
	if !explicit {
		path = os.Getenv("NEXUS_COPY_CONFIG")
		explicit = path != ""
	}
	if !explicit {
		var err error
		path, err = DefaultPath()
		if err != nil {
			return &Config{}, nil
		}
		if _, err := os.Stat(path); err != nil {
			return &Config{}, nil
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("config file %s not found", path)
		}
		return nil, fmt.Errorf("failed to read config file %s: %w", path, err)
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("failed to parse YAML %s: %w", path, err)
	}
	return &cfg, nil
}

func (c *Config) Server(name string) (Server, error) {
	if c == nil || c.Servers == nil {
		return Server{}, fmt.Errorf("server %q not found: config has no servers", name)
	}
	s, ok := c.Servers[name]
	if !ok {
		names := make([]string, 0, len(c.Servers))
		for n := range c.Servers {
			names = append(names, n)
		}
		sort.Strings(names)
		return Server{}, fmt.Errorf("server %q not found in config, available servers: %s", name, strings.Join(names, ", "))
	}
	return s, nil
}

type Overrides struct {
	Source         Server
	Dest           Server
	Concurrency    int
	ConcurrencySet bool
}

func envOr(getenv func(string) string, keys ...string) string {
	for _, k := range keys {
		if v := getenv(k); v != "" {
			return v
		}
	}
	return ""
}

func pick(flag, env, cfg string) string {
	switch {
	case flag != "":
		return flag
	case env != "":
		return env
	default:
		return cfg
	}
}

func resolveServer(name string, ov Server, prefix string, getenv func(string) string, cfg *Config) (Server, error) {
	base := Server{}
	if name != "" {
		var err error
		base, err = cfg.Server(name)
		if err != nil {
			return Server{}, err
		}
	}
	resolved := Server{
		URL:                pick(ov.URL, envOr(getenv, "NEXUS_COPY_"+prefix+"_URL"), base.URL),
		Repository:         pick(ov.Repository, envOr(getenv, "NEXUS_COPY_"+prefix+"_REPOSITORY"), base.Repository),
		SnapshotRepository: pick(ov.SnapshotRepository, envOr(getenv, "NEXUS_COPY_"+prefix+"_SNAPSHOT_REPOSITORY"), base.SnapshotRepository),
		API:                pick(ov.API, envOr(getenv, "NEXUS_COPY_"+prefix+"_API"), base.API),
		Username:           pick(ov.Username, envOr(getenv, "NEXUS_COPY_"+prefix+"_USERNAME"), base.Username),
		Password:           pick(ov.Password, envOr(getenv, "NEXUS_COPY_"+prefix+"_PASSWORD"), base.Password),
	}
	resolved.URL = ExpandFileURL(resolved.URL)
	return resolved, nil
}

// IsLocal reports whether the server is a local directory (file:// URL).
func IsLocal(s Server) bool {
	return hasFileScheme(s.URL)
}

func hasFileScheme(u string) bool {
	parsed, err := url.Parse(u)
	return err == nil && parsed.Scheme == "file"
}

// ExpandFileURL turns the "~" of a file:// URL into the home directory, so
// file://~/.m2/repository means the same in the shell and in the config.
// Other URLs are returned unchanged.
func ExpandFileURL(u string) string {
	parsed, err := url.Parse(u)
	if err != nil || parsed.Scheme != "file" {
		return u
	}
	if parsed.Host != "~" && !strings.HasPrefix(parsed.Path, "/~") {
		return u
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		return u
	}
	parsed.Host = ""
	switch {
	case strings.HasPrefix(parsed.Path, "/~"):
		parsed.Path = dir + strings.TrimPrefix(parsed.Path, "/~")
	default:
		parsed.Path = dir + parsed.Path
	}
	return parsed.String()
}

func Resolve(srcName, dstName string, ov Overrides, getenv func(string) string, cfg *Config) (Server, Server, int, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	var cfgConcurrency int
	if cfg != nil {
		cfgConcurrency = cfg.Concurrency
	}
	concurrency := ov.Concurrency
	if ov.ConcurrencySet && concurrency < 1 {
		return Server{}, Server{}, 0, fmt.Errorf("concurrency: must be >= 1, got %d", concurrency)
	}
	if concurrency == 0 {
		if v := getenv("NEXUS_COPY_CONCURRENCY"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 1 {
				return Server{}, Server{}, 0, fmt.Errorf("NEXUS_COPY_CONCURRENCY: value %q must be an integer >= 1", v)
			}
			concurrency = n
		}
	}
	if concurrency == 0 && cfgConcurrency > 0 {
		concurrency = cfgConcurrency
	}
	if concurrency == 0 {
		concurrency = 8
	}
	src, err := resolveServer(srcName, ov.Source, "SOURCE", getenv, cfg)
	if err != nil {
		return Server{}, Server{}, 0, fmt.Errorf("source: %w", err)
	}
	dst, err := resolveServer(dstName, ov.Dest, "DEST", getenv, cfg)
	if err != nil {
		return Server{}, Server{}, 0, fmt.Errorf("dest: %w", err)
	}
	return src, dst, concurrency, nil
}

func Validate(src, dst Server, concurrency int) error {
	for _, pair := range []struct {
		role string
		s    Server
	}{{"source", src}, {"dest", dst}} {
		if err := validateServer(pair.role, pair.s); err != nil {
			return err
		}
	}
	if IsLocal(dst) && dst.SnapshotRepository != "" {
		return fmt.Errorf("dest.snapshot_repository: a local directory has a single root, snapshots are stored next to releases")
	}
	same := NormalizeURL(src.URL) == NormalizeURL(dst.URL) && src.Repository == dst.Repository
	if IsLocal(src) && IsLocal(dst) && localDir(src) == localDir(dst) {
		same = true
	}
	if same {
		if IsLocal(src) {
			return fmt.Errorf("source and dest are the same directory (%s): copying is a no-op", src.URL)
		}
		return fmt.Errorf("source and dest point to the same repository (%s at %s): copying is a no-op", src.Repository, src.URL)
	}
	if concurrency < 1 {
		return fmt.Errorf("concurrency: must be >= 1, got %d", concurrency)
	}
	return nil
}

func validateServer(role string, s Server) error {
	if s.URL == "" {
		return fmt.Errorf("%s.url: required parameter (set --%s-url, NEXUS_COPY_%s_URL, or a server in the config)", role, role, strings.ToUpper(role))
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		return fmt.Errorf("%s.url: invalid URL %q", role, s.URL)
	}
	if u.Scheme == "file" {
		return validateLocalServer(role, s, u)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%s.url: scheme must be http or https, got %q", role, s.URL)
	}
	if u.Host == "" {
		return fmt.Errorf("%s.url: URL has no host %q", role, s.URL)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%s.url: URL must not contain query or fragment %q", role, s.URL)
	}
	if s.Repository == "" {
		return fmt.Errorf("%s.repository: required parameter (set --%s-repository, NEXUS_COPY_%s_REPOSITORY, or a server in the config)", role, role, strings.ToUpper(role))
	}
	switch s.API {
	case "", APIAuto, APINexus2, APINexus3:
	default:
		return fmt.Errorf("%s.api: allowed values are auto, nexus2, nexus3, got %q", role, s.API)
	}
	if s.Password != "" && s.Username == "" {
		return fmt.Errorf("%s.password: set without %s.username", role, role)
	}
	return nil
}

// localDir returns the directory of a local server.
func localDir(s Server) string {
	u, err := url.Parse(s.URL)
	if err != nil {
		return s.URL
	}
	if u.Host == "localhost" {
		return path.Clean(u.Path)
	}
	return u.Host + path.Clean(u.Path)
}

// validateLocalServer checks a server that is a local directory. The
// directory is the repository root: no repository name, no credentials.
func validateLocalServer(role string, s Server, u *url.URL) error {
	if u.Host != "" && u.Host != "localhost" {
		return fmt.Errorf("%s.url: file URL must not have a host, got %q", role, s.URL)
	}
	if strings.Contains(u.Path, "~") {
		return fmt.Errorf("%s.url: cannot expand ~ in %q: is HOME set?", role, s.URL)
	}
	if u.Path == "" || u.Path == "/" {
		return fmt.Errorf("%s.url: file URL must point to a directory, got %q", role, s.URL)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%s.url: URL must not contain query or fragment %q", role, s.URL)
	}
	if s.Repository != "" {
		return fmt.Errorf("%s.repository: must not be set for a local directory, the URL is the repository root (got %q)", role, s.Repository)
	}
	switch s.API {
	case "", APIAuto:
	default:
		return fmt.Errorf("%s.api: a local directory has no Nexus API, got %q", role, s.API)
	}
	if s.Username != "" || s.Password != "" {
		return fmt.Errorf("%s.username: credentials are not used by a local directory", role)
	}
	return nil
}

func NormalizeURL(u string) string {
	return strings.TrimRight(u, "/")
}
