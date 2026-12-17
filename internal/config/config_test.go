package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestLoadDefaultOptional(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf(`Load(""): unexpected error: %v`, err)
	}
	if cfg == nil {
		t.Fatal(`Load("") returned nil`)
	}
}

func TestLoadExplicitMissing(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("want missing-file error, got: %v", err)
	}
}

func TestLoadEnvMissing(t *testing.T) {
	t.Setenv("NEXUS_COPY_CONFIG", filepath.Join(t.TempDir(), "missing.yaml"))
	_, err := Load("")
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("want missing-file error from env path, got: %v", err)
	}
}

func TestLoadDefaultExists(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	sub := filepath.Join(dir, "nexus-copy-cli")
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(sub, "config.yaml")
	content := "servers:\n  src:\n    url: https://a.example.com\n    repository: maven-public\n  dst:\n    url: https://b.example.com\n    repository: maven-releases\n    snapshot_repository: maven-snapshots\nconcurrency: 4\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load: unexpected error: %v", err)
	}
	if cfg.Concurrency != 4 {
		t.Fatalf("Concurrency = %d, want 4", cfg.Concurrency)
	}
	src, err := cfg.Server("src")
	if err != nil {
		t.Fatalf("Server(src): %v", err)
	}
	if src.URL != "https://a.example.com" || src.Repository != "maven-public" {
		t.Fatalf("src = %+v", src)
	}
	dst, _ := cfg.Server("dst")
	if dst.SnapshotRepository != "maven-snapshots" {
		t.Fatalf("dst = %+v", dst)
	}
}

func TestLoadInvalidYAML(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(path, []byte("servers:\n  - [unclosed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "YAML") {
		t.Fatalf("want YAML parse error, got: %v", err)
	}
}

func TestServerUnknownName(t *testing.T) {
	cfg := &Config{Servers: map[string]Server{"b": {URL: "https://b"}, "a": {URL: "https://a"}}}
	_, err := cfg.Server("prod")
	if err == nil {
		t.Fatal("want error for unknown server name")
	}
	if !strings.Contains(err.Error(), `"prod"`) || !strings.Contains(err.Error(), "a, b") {
		t.Fatalf("error must contain the name and the list of available servers, got: %v", err)
	}
}

func TestResolvePriority(t *testing.T) {
	cfg := &Config{Servers: map[string]Server{"src": {
		URL: "https://cfg.example.com", Repository: "cfg-repo", API: APINexus3,
		Username: "carol", Password: "cfgpass",
	}}}
	getenv := func(k string) string {
		switch k {
		case "NEXUS_COPY_SOURCE_USERNAME":
			return "bob"
		case "NEXUS_COPY_SOURCE_PASSWORD":
			return ""
		}
		return ""
	}
	ov := Overrides{Source: Server{Username: "alice"}}
	src, _, conc, err := Resolve("src", "", ov, getenv, cfg)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if src.Username != "alice" {
		t.Fatalf("Username = %q, want alice (flag wins over env and config)", src.Username)
	}
	if src.Password != "cfgpass" {
		t.Fatalf("Password = %q, want cfgpass (empty env is ignored)", src.Password)
	}
	if src.URL != "https://cfg.example.com" || src.Repository != "cfg-repo" || src.API != APINexus3 {
		t.Fatalf("remaining params must come from the named server: %+v", src)
	}
	if conc != 8 {
		t.Fatalf("Concurrency = %d, want default 8", conc)
	}
}

func TestResolveEnvOverConfig(t *testing.T) {
	cfg := &Config{Servers: map[string]Server{"src": {URL: "https://cfg", Repository: "r", Password: "cfgpass"}}}
	getenv := func(k string) string {
		if k == "NEXUS_COPY_DEST_PASSWORD" {
			return "envpass"
		}
		return ""
	}
	_, dst, _, err := Resolve("", "", Overrides{}, getenv, cfg)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if dst.Password != "envpass" {
		t.Fatalf("Password = %q, want envpass", dst.Password)
	}
}

func TestResolvePartialOverride(t *testing.T) {
	cfg := &Config{Servers: map[string]Server{"src": {URL: "https://cfg", Repository: "cfg-repo", Username: "u", Password: "p"}}}
	src, _, _, err := Resolve("src", "", Overrides{Source: Server{Repository: "other"}}, func(string) string { return "" }, cfg)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if src.Repository != "other" || src.URL != "https://cfg" || src.Username != "u" {
		t.Fatalf("src = %+v", src)
	}
}

func TestResolveUnknownServerName(t *testing.T) {
	_, _, _, err := Resolve("prod", "", Overrides{}, func(string) string { return "" }, &Config{Servers: map[string]Server{}})
	if err == nil || !strings.Contains(err.Error(), "source") {
		t.Fatalf("want source error mentioning the server name, got: %v", err)
	}
}

func TestResolveConcurrency(t *testing.T) {
	cases := []struct {
		flag, env, cfgV int
		want            int
	}{
		{flag: 3, want: 3},
		{env: 5, want: 5},
		{cfgV: 7, want: 7},
		{want: 8},
	}
	for i, c := range cases {
		cfg := &Config{}
		if c.cfgV > 0 {
			cfg.Concurrency = c.cfgV
		}
		getenv := func(k string) string {
			if k == "NEXUS_COPY_CONCURRENCY" && c.env > 0 {
				return strconv.Itoa(c.env)
			}
			return ""
		}
		ov := Overrides{}
		if c.flag > 0 {
			ov.Concurrency = c.flag
			ov.ConcurrencySet = true
		}
		_, _, got, err := Resolve("", "", ov, getenv, cfg)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if got != c.want {
			t.Fatalf("case %d: Concurrency = %d, want %d", i, got, c.want)
		}
	}
	_, _, _, err := Resolve("", "", Overrides{Concurrency: 0, ConcurrencySet: true}, func(string) string { return "" }, &Config{})
	if err == nil || !strings.Contains(err.Error(), "concurrency: must be >= 1") {
		t.Fatalf("want error for explicit --concurrency 0, got: %v", err)
	}
	_, _, _, err = Resolve("", "", Overrides{Concurrency: -3, ConcurrencySet: true}, func(string) string { return "" }, &Config{})
	if err == nil {
		t.Fatalf("want error for explicit --concurrency -3, got: %v", err)
	}
	getenv := func(k string) string {
		if k == "NEXUS_COPY_CONCURRENCY" {
			return "abc"
		}
		return ""
	}
	if _, _, _, err := Resolve("", "", Overrides{}, getenv, &Config{}); err == nil {
		t.Fatal("want error for NEXUS_COPY_CONCURRENCY=abc")
	}
	getenv = func(k string) string {
		if k == "NEXUS_COPY_CONCURRENCY" {
			return "0"
		}
		return ""
	}
	if _, _, _, err := Resolve("", "", Overrides{}, getenv, &Config{}); err == nil {
		t.Fatal("want error for NEXUS_COPY_CONCURRENCY=0")
	}
}

func TestValidateErrors(t *testing.T) {
	ok := Server{URL: "https://a", Repository: "r"}
	cases := []struct {
		name    string
		src     Server
		dst     Server
		conc    int
		wantSub string
	}{
		{"no source url", Server{Repository: "r"}, ok, 8, "source.url: required parameter"},
		{"no dest url", ok, Server{Repository: "r"}, 8, "dest.url: required parameter"},
		{"no scheme", Server{URL: "nexus.example.com", Repository: "r"}, ok, 8, "source.url: scheme must be http or https"},
		{"bad scheme", Server{URL: "ftp://x", Repository: "r"}, ok, 8, "source.url: scheme must be http or https"},
		{"no host", Server{URL: "http://", Repository: "r"}, ok, 8, "source.url: URL has no host"},
		{"query in url", Server{URL: "https://a?x=1", Repository: "r"}, ok, 8, "source.url: URL must not contain query"},
		{"no repository", Server{URL: "https://a"}, ok, 8, "source.repository: required parameter"},
		{"bad api", Server{URL: "https://a", Repository: "r", API: "nexus4"}, ok, 8, "source.api: allowed values are"},
		{"password without username", Server{URL: "https://a", Repository: "r", Password: "p"}, ok, 8, "source.password: set without source.username"},
		{"source equals dest", ok, Server{URL: "https://a/", Repository: "r"}, 8, "same repository"},
		{"concurrency 0", ok, Server{URL: "https://b", Repository: "r"}, 0, "concurrency: must be >= 1"},
	}
	for _, c := range cases {
		err := Validate(c.src, c.dst, c.conc)
		if err == nil {
			t.Fatalf("%s: want error", c.name)
		}
		if !strings.Contains(err.Error(), c.wantSub) {
			t.Fatalf("%s: error %q does not contain %q", c.name, err.Error(), c.wantSub)
		}
	}
}

func TestValidateLocalErrors(t *testing.T) {
	remote := Server{URL: "https://a", Repository: "r"}
	local := Server{URL: "file:///home/u/.m2/repository"}
	cases := []struct {
		name    string
		src     Server
		dst     Server
		wantSub string
	}{
		{"file url with a host", Server{URL: "file://elsewhere/repo"}, remote, "source.url: file URL must not have a host"},
		{"file url without a directory", Server{URL: "file://"}, remote, "source.url: file URL must point to a directory"},
		{"file url with a query", Server{URL: "file:///repo?x=1"}, remote, "source.url: URL must not contain query"},
		{"unexpanded home", Server{URL: "file:///~u/repo"}, remote, "cannot expand ~"},
		{"repository on a directory", Server{URL: "file:///repo", Repository: "r"}, remote, "source.repository: must not be set for a local directory"},
		{"snapshot repository on a directory", remote, Server{URL: "file:///repo", SnapshotRepository: "snap"}, "dest.snapshot_repository"},
		{"same directory", local, local, "same directory"},
		{"same directory by another spelling", local, Server{URL: "file://localhost/home/u/.m2/repository/"}, "same directory"},
	}
	for _, c := range cases {
		err := Validate(c.src, c.dst, 8)
		if err == nil {
			t.Fatalf("%s: want error", c.name)
		}
		if !strings.Contains(err.Error(), c.wantSub) {
			t.Fatalf("%s: error %q does not contain %q", c.name, err.Error(), c.wantSub)
		}
	}
}

func TestValidateLocalOK(t *testing.T) {
	remote := Server{URL: "https://a", Repository: "r"}
	for name, pair := range map[string][2]Server{
		"local source":   {Server{URL: "file:///repo"}, remote},
		"local dest":     {remote, Server{URL: "file:///repo"}},
		"local to local": {Server{URL: "file:///a"}, Server{URL: "file:///b"}},
		// Credentials and api reach a directory side through the environment
		// set up for the Nexus side: they are ignored.
		"credentials and api on a directory": {Server{URL: "file:///a", Username: "u", Password: "p", API: "nexus3"}, remote},
		"env credentials for both sides":     {Server{URL: "file:///a", Username: "u", Password: "p"}, Server{URL: "https://b", Repository: "r", Username: "u", Password: "p"}},
	} {
		if err := Validate(pair[0], pair[1], 8); err != nil {
			t.Fatalf("%s: Validate: unexpected error: %v", name, err)
		}
	}
	if !IsLocal(Server{URL: "file:///repo"}) || IsLocal(remote) {
		t.Fatal("IsLocal must be true only for file:// URLs")
	}
}

func TestExpandFileURL(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory: %v", err)
	}
	for in, want := range map[string]string{
		"file://~/.m2/repository":   "file://" + home + "/.m2/repository",
		"file:///~/repo":            "file://" + home + "/repo",
		"file:///opt/repo":          "file:///opt/repo",
		"file://localhost/opt/repo": "file://localhost/opt/repo",
		"https://nexus.example.com": "https://nexus.example.com",
		"":                          "",
	} {
		if got := ExpandFileURL(in); got != want {
			t.Errorf("ExpandFileURL(%q) = %q, want %q", in, got, want)
		}
	}
	resolved, _, _, err := Resolve("", "", Overrides{Source: Server{URL: "file://~/repo"}}, func(string) string { return "" }, &Config{})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if resolved.URL != "file://"+home+"/repo" {
		t.Fatalf("Resolve must expand ~: got %q", resolved.URL)
	}
}

func TestValidateOK(t *testing.T) {
	src := Server{URL: "https://a", Repository: "pub", API: APINexus2, Username: "u", Password: "p"}
	dst := Server{URL: "https://b", Repository: "rel", SnapshotRepository: "snap"}
	if err := Validate(src, dst, 8); err != nil {
		t.Fatalf("Validate: unexpected error: %v", err)
	}
	anonSrc := Server{URL: "https://a", Repository: "pub"}
	if err := Validate(anonSrc, dst, 1); err != nil {
		t.Fatalf("Validate without credentials: %v", err)
	}
}

func TestNormalizeURL(t *testing.T) {
	if got, want := NormalizeURL("https://a/"), "https://a"; got != want {
		t.Fatalf("NormalizeURL = %q, want %q", got, want)
	}
}
