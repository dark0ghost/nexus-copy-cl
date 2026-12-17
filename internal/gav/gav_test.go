package gav

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseValid(t *testing.T) {
	cases := []struct {
		in   string
		want GAV
	}{
		{"com.example:lib-a:1.0.0", GAV{"com.example", "lib-a", "1.0.0"}},
		{"org.foo:lib-b:2.3-SNAPSHOT", GAV{"org.foo", "lib-b", "2.3-SNAPSHOT"}},
		{" my.group:art:1.0 ", GAV{"my.group", "art", "1.0"}},
		{"a_b.c-d:e_f:1.0-rc1", GAV{"a_b.c-d", "e_f", "1.0-rc1"}},
	}
	for _, c := range cases {
		got, err := Parse(c.in)
		if err != nil {
			t.Fatalf("Parse(%q): unexpected error: %v", c.in, err)
		}
		if got != c.want {
			t.Fatalf("Parse(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
}

func TestParseInvalid(t *testing.T) {
	cases := []string{
		"com.example:lib-a",
		"com.example:lib-a:1.0.0:jar",
		"com.example::1.0.0",
		":lib-a:1.0.0",
		"com.example:lib-a:",
		"com example:lib-a:1.0",
		"com.example:lib a:1.0",
		"com.example:lib-a:1.0:x",
		"",
	}
	for _, in := range cases {
		if _, err := Parse(in); err == nil {
			t.Fatalf("Parse(%q): want error, got nil", in)
		}
	}
}

func TestIsSnapshot(t *testing.T) {
	snapshot := GAV{Version: "1.0-SNAPSHOT"}
	if !snapshot.IsSnapshot() {
		t.Fatal("1.0-SNAPSHOT must be a snapshot")
	}
	release := GAV{Version: "1.0-snapshot"}
	if release.IsSnapshot() {
		t.Fatal("1.0-snapshot (lowercase) must not be a snapshot")
	}
	plain := GAV{Version: "1.0.0"}
	if plain.IsSnapshot() {
		t.Fatal("1.0.0 must not be a snapshot")
	}
}

func TestDirPath(t *testing.T) {
	g := GAV{"com.example.sub", "lib-a", "1.0.0"}
	if got, want := g.DirPath(), "com/example/sub/lib-a/1.0.0"; got != want {
		t.Fatalf("DirPath() = %q, want %q", got, want)
	}
}

func TestParseFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "list.txt")
	content := "# deps\n\n  com.example:lib-a:1.0.0  \n\tcom.example:lib-b:2.0\n\n# end\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ParseFile(path)
	if err != nil {
		t.Fatalf("ParseFile: unexpected error: %v", err)
	}
	want := []GAV{{"com.example", "lib-a", "1.0.0"}, {"com.example", "lib-b", "2.0"}}
	if len(got) != len(want) {
		t.Fatalf("ParseFile returned %d GAVs, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ParseFile[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestParseFileInvalidLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "list.txt")
	content := "com.example:lib-a:1.0.0\n\n\ncom.example:lib-a\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := ParseFile(path)
	if err == nil {
		t.Fatal("want error for invalid line")
	}
	if !strings.Contains(err.Error(), "line 4") {
		t.Fatalf("error must mention line 4, got: %v", err)
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("error must contain the file path, got: %v", err)
	}
}

func TestParseFileErrors(t *testing.T) {
	if _, err := ParseFile(filepath.Join(t.TempDir(), "missing.txt")); err == nil {
		t.Fatal("want error for missing file")
	}
	path := filepath.Join(t.TempDir(), "empty.txt")
	if err := os.WriteFile(path, []byte("# comment only\n\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := ParseFile(path)
	if err == nil || !strings.Contains(err.Error(), "contains no GAVs") {
		t.Fatalf("want empty-list error, got: %v", err)
	}
}

func TestMerge(t *testing.T) {
	args := []GAV{{"b", "x", "1"}, {"a", "y", "2"}}
	file := []GAV{{"c", "z", "3"}, {"b", "x", "1"}}
	got := Merge(args, file)
	want := []GAV{{"b", "x", "1"}, {"a", "y", "2"}, {"c", "z", "3"}}
	if len(got) != len(want) {
		t.Fatalf("Merge returned %d, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Merge[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if got := Merge(nil, nil); len(got) != 0 {
		t.Fatalf("Merge of empty lists must return empty, got %+v", got)
	}
}
