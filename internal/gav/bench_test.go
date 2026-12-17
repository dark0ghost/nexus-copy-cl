package gav

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

var (
	benchGAV  GAV
	benchGAVs []GAV
	benchErr  error
)

func BenchmarkParse(b *testing.B) {
	for _, tc := range []struct {
		name string
		in   string
	}{
		{"release", "com.example.commons:commons-lang3:3.14.0"},
		{"snapshot", "com.example.commons:commons-lang3:3.15.0-SNAPSHOT"},
		{"whitespace", "  com.example.commons : commons-lang3 : 3.14.0  "},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				benchGAV, benchErr = Parse(tc.in)
			}
		})
	}
}

// BenchmarkGAVMethods covers the small helpers that run once per file in the
// plan/engine hot loops.
func BenchmarkGAVMethods(b *testing.B) {
	g := GAV{GroupID: "com.example.commons", ArtifactID: "commons-lang3", Version: "3.15.0-SNAPSHOT"}
	var s string
	var snap bool
	b.Run("String", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			s = g.String()
		}
		_ = s
	})
	b.Run("DirPath", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			s = g.DirPath()
		}
		_ = s
	})
	b.Run("IsSnapshot", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			snap = g.IsSnapshot()
		}
		_ = snap
	})
}

func writeBenchGAVFile(b *testing.B, n int) string {
	b.Helper()
	var sb []byte
	for i := 0; i < n; i++ {
		kind := "release"
		if i%5 == 0 {
			kind = "SNAPSHOT"
		}
		sb = append(sb, fmt.Sprintf("com.example.group%d:artifact-%d:1.%d.%s\n", i%50, i, i%7, kind)...)
		if i%100 == 0 {
			sb = append(sb, "# comment line\n\n"...)
		}
	}
	path := filepath.Join(b.TempDir(), "gavs.txt")
	if err := os.WriteFile(path, sb, 0o600); err != nil {
		b.Fatalf("write GAV file: %v", err)
	}
	return path
}

func BenchmarkParseFile(b *testing.B) {
	for _, n := range []int{100, 10000} {
		b.Run(fmt.Sprintf("n=%d", n), func(b *testing.B) {
			path := writeBenchGAVFile(b, n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchGAVs, benchErr = ParseFile(path)
			}
		})
	}
}

func BenchmarkMerge(b *testing.B) {
	mk := func(offset, n int) []GAV {
		out := make([]GAV, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, GAV{
				GroupID:    fmt.Sprintf("com.example.group%d", (offset+i)%50),
				ArtifactID: fmt.Sprintf("artifact-%d", offset+i),
				Version:    fmt.Sprintf("1.%d.0", (offset+i)%7),
			})
		}
		return out
	}
	for _, tc := range []struct {
		name          string
		n             int
		overlapOffset int
	}{
		{"n=1000/disjoint", 1000, 1000},
		{"n=1000/overlap", 1000, 500},
		{"n=10000/overlap", 10000, 5000},
	} {
		b.Run(tc.name, func(b *testing.B) {
			a, c := mk(0, tc.n), mk(tc.overlapOffset, tc.n)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchGAVs = Merge(a, c)
			}
		})
	}
}
