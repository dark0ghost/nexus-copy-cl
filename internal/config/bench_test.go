package config

import (
	"os"
	"path/filepath"
	"testing"
)

const benchConfigYAML = `servers:
  src:
    url: https://nexus-src.example.com
    repository: maven-public
    api: nexus3
    username: ci
    password: secret
  dst:
    url: https://nexus-dst.example.com/
    repository: maven-releases
    snapshot_repository: maven-snapshots
    api: nexus3
    username: deploy
    password: secret
concurrency: 8
`

var (
	benchSrc, benchDst Server
	benchConc          int
	benchCfg           *Config
	benchErr           error
)

func benchNoEnv(string) string { return "" }

func BenchmarkResolveValidate(b *testing.B) {
	path := filepath.Join(b.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(benchConfigYAML), 0o600); err != nil {
		b.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		ov   Overrides
	}{
		{"fromConfig", Overrides{}},
		{"withOverrides", Overrides{
			Source:      Server{URL: "https://override.example.com", Repository: "public"},
			Dest:        Server{Repository: "releases"},
			Concurrency: 4, ConcurrencySet: true,
		}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				src, dst, conc, err := Resolve("src", "dst", tc.ov, benchNoEnv, cfg)
				if err != nil {
					b.Fatal(err)
				}
				benchSrc, benchDst, benchConc = src, dst, conc
				benchErr = Validate(src, dst, conc)
			}
			if benchErr != nil {
				b.Fatalf("Validate: %v", benchErr)
			}
		})
	}
}

func BenchmarkLoad(b *testing.B) {
	path := filepath.Join(b.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(benchConfigYAML), 0o600); err != nil {
		b.Fatalf("write config: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchCfg, benchErr = Load(path)
	}
	if benchErr != nil || benchCfg == nil {
		b.Fatalf("Load: cfg=%v err=%v", benchCfg, benchErr)
	}
}

func BenchmarkServerLookup(b *testing.B) {
	path := filepath.Join(b.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(benchConfigYAML), 0o600); err != nil {
		b.Fatalf("write config: %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchSrc, benchErr = cfg.Server("dst")
	}
	if benchErr != nil {
		b.Fatal(benchErr)
	}
}
