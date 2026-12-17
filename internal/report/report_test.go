package report

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/nexus"
	"nexus-copy-cli/internal/transfer"
)

func mkItem(path string) *transfer.PlanItem {
	return &transfer.PlanItem{
		GAV:      gav.GAV{GroupID: "com.example", ArtifactID: "lib-a", Version: "1.0.0"},
		File:     nexus.File{Path: path, Size: 1536},
		DestRepo: "rel",
	}
}

func TestReporterProgressAndSummary(t *testing.T) {
	var buf bytes.Buffer
	r := New(&buf, false)
	r.Copied(mkItem("com/example/lib-a/1.0.0/lib-a-1.0.0.jar"), 1536, 800*time.Millisecond)
	r.Skipped(mkItem("com/example/lib-a/1.0.0/lib-a-1.0.0.pom"))
	r.Failed(mkItem("com/example/lib-a/1.0.0/bad.jar"), errors.New("sha1 mismatch"))
	r.Dropped(mkItem("com/example/lib-a/1.0.0/bad.jar.sha1"))
	r.Summary()

	out := buf.String()
	for _, want := range []string{
		"COPIED  com/example/lib-a/1.0.0/lib-a-1.0.0.jar (1.5 KiB",
		"SKIPPED com/example/lib-a/1.0.0/lib-a-1.0.0.pom",
		"FAILED  com/example/lib-a/1.0.0/bad.jar: sha1 mismatch",
		"copied: 1 (1.5 KiB), skipped: 1, failed: 1",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("output %q does not contain %q", out, want)
		}
	}
	if strings.Contains(out, "bad.jar.sha1") {
		t.Fatal("dropped items must not be reported")
	}
}

func TestReporterQuiet(t *testing.T) {
	var buf bytes.Buffer
	r := New(&buf, true)
	r.Copied(mkItem("com/example/lib-a/1.0.0/lib-a-1.0.0.jar"), 1536, time.Second)
	r.Skipped(mkItem("com/example/lib-a/1.0.0/lib-a-1.0.0.pom"))
	r.Failed(mkItem("com/example/lib-a/1.0.0/bad.jar"), errors.New("boom"))
	r.Summary()

	out := buf.String()
	if strings.Contains(out, "COPIED") || strings.Contains(out, "SKIPPED") {
		t.Fatalf("quiet mode must hide COPIED/SKIPPED lines, got: %q", out)
	}
	if !strings.Contains(out, "FAILED") || !strings.Contains(out, "copied: 1") {
		t.Fatalf("quiet mode must keep errors and summary, got: %q", out)
	}
}

func TestReporterGAVFailed(t *testing.T) {
	var buf bytes.Buffer
	r := New(&buf, false)
	r.GAVFailed("com.example:lib-a:1.0.0", errors.New("not found in repository"))
	r.Summary()
	out := buf.String()
	if !strings.Contains(out, "FAILED  com.example:lib-a:1.0.0: not found in repository") {
		t.Fatalf("GAV failure must be reported, got: %q", out)
	}
	if !strings.Contains(out, "failed: 1") {
		t.Fatalf("GAV failure must be counted, got: %q", out)
	}
}

func TestReporterMessage(t *testing.T) {
	var buf bytes.Buffer
	r := New(&buf, true)
	r.Message("would copy: %d", 3)
	if got := buf.String(); got != "would copy: 3\n" {
		t.Fatalf("Message output = %q", got)
	}
}

func TestHumanBytes(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{512, "512 B"},
		{1024, "1.0 KiB"},
		{1536, "1.5 KiB"},
		{1024 * 1024, "1.0 MiB"},
	}
	for _, c := range cases {
		if got := HumanBytes(c.in); got != c.want {
			t.Fatalf("humanBytes(%d) = %q, want %q", c.in, got, c.want)
		}
	}
}
