package snapshot

import (
	"strings"
	"testing"

	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/nexus"
)

var g1 = gav.GAV{GroupID: "com.example", ArtifactID: "lib-a", Version: "1.0-SNAPSHOT"}

func dir() string { return "com/example/lib-a/1.0-SNAPSHOT" }

func file(name string, size int64) nexus.File {
	return nexus.File{Path: dir() + "/" + name, Size: size}
}

func fullListing() []nexus.File {
	return []nexus.File{
		file("lib-a-1.0-SNAPSHOT.pom", 500),
		file("lib-a-1.0-SNAPSHOT.jar", 1000),
		file("lib-a-1.0-SNAPSHOT-sources.jar", 200),
		file("lib-a-1.0-20261214.090000-6.jar", 900),
		file("lib-a-1.0-20261214.090000-6.pom", 490),
		file("lib-a-1.0-20261215.101500-7.pom", 500),
		file("lib-a-1.0-20261215.101500-7.jar", 1000),
		file("lib-a-1.0-20261215.101500-7-sources.jar", 200),
		file("maven-metadata.xml", 300),
	}
}

func fullMeta() *Metadata {
	return &Metadata{
		Timestamp:   "20261215.101500",
		BuildNumber: "7",
		Versions: []SnapshotVersion{
			{Extension: "pom", Value: "1.0-20261215.101500-7"},
			{Extension: "jar", Value: "1.0-20261215.101500-7"},
			{Extension: "jar", Classifier: "sources", Value: "1.0-20261215.101500-7"},
		},
	}
}

func names(files []nexus.File) map[string]bool {
	m := make(map[string]bool, len(files))
	for _, f := range files {
		m[f.Name()] = true
	}
	return m
}

func TestSelectFullSet(t *testing.T) {
	got := Select(g1, fullListing(), fullMeta(), true)
	n := names(got)
	want := []string{
		"lib-a-1.0-20261215.101500-7.pom",
		"lib-a-1.0-20261215.101500-7.jar",
		"lib-a-1.0-20261215.101500-7-sources.jar",
		"lib-a-1.0-SNAPSHOT.pom",
		"lib-a-1.0-SNAPSHOT.jar",
		"lib-a-1.0-SNAPSHOT-sources.jar",
		"maven-metadata.xml",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d files, want %d: %v", len(got), len(want), n)
	}
	for _, w := range want {
		if !n[w] {
			t.Fatalf("missing %q in %v", w, n)
		}
	}
	if n["lib-a-1.0-20261214.090000-6.jar"] {
		t.Fatal("older build must be excluded")
	}
}

func TestSelectMissingBaseCopy(t *testing.T) {
	listing := []nexus.File{
		file("lib-a-1.0-SNAPSHOT.pom", 500),
		file("lib-a-1.0-SNAPSHOT.jar", 1000),
		file("lib-a-1.0-20261215.101500-7.pom", 500),
		file("lib-a-1.0-20261215.101500-7.jar", 1000),
		file("lib-a-1.0-20261215.101500-7-sources.jar", 200),
		file("maven-metadata.xml", 300),
	}
	got := Select(g1, listing, fullMeta(), true)
	n := names(got)
	if n["lib-a-1.0-SNAPSHOT-sources.jar"] {
		t.Fatal("missing base copy must not appear in the plan")
	}
	if !n["lib-a-1.0-20261215.101500-7-sources.jar"] {
		t.Fatal("timestamped sources jar must be in the plan")
	}
	if len(got) != 6 {
		t.Fatalf("got %d files, want 6: %v", len(got), n)
	}
}

func TestSelectNoSnapshotVersions(t *testing.T) {
	meta := &Metadata{Timestamp: "20261215.101500", BuildNumber: "7"}
	got := Select(g1, fullListing(), meta, true)
	n := names(got)
	want := []string{
		"lib-a-1.0-20261215.101500-7.jar",
		"lib-a-1.0-SNAPSHOT.jar",
		"lib-a-1.0-20261215.101500-7.pom",
		"lib-a-1.0-SNAPSHOT.pom",
		"lib-a-1.0-20261215.101500-7-sources.jar",
		"lib-a-1.0-SNAPSHOT-sources.jar",
		"maven-metadata.xml",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d files, want %d: %v", len(got), len(want), n)
	}
	for _, w := range want {
		if !n[w] {
			t.Fatalf("missing %q in %v", w, n)
		}
	}
	if n["lib-a-1.0-20261214.090000-6.jar"] {
		t.Fatal("older build must be excluded")
	}
}

func TestSelectMetadataUnavailable(t *testing.T) {
	got := Select(g1, fullListing(), nil, false)
	n := names(got)
	if len(got) != 7 {
		t.Fatalf("got %d files, want 7 (latest build, its base copies, non-timestamped): %v", len(got), n)
	}
	if n["lib-a-1.0-20261214.090000-6.jar"] || n["lib-a-1.0-20261214.090000-6.pom"] {
		t.Fatal("older builds must be excluded by fallback")
	}
	if !n["lib-a-1.0-20261215.101500-7.jar"] || !n["lib-a-1.0-SNAPSHOT.jar"] || !n["maven-metadata.xml"] {
		t.Fatalf("fallback must keep latest build, base copies and non-timestamped: %v", n)
	}
}

func TestSelectMetadataUnavailableNoTimestamped(t *testing.T) {
	listing := []nexus.File{
		file("lib-a-1.0-SNAPSHOT.pom", 500),
		file("lib-a-1.0-SNAPSHOT.jar", 1000),
		file("maven-metadata.xml", 300),
	}
	got := Select(g1, listing, nil, false)
	if len(got) != len(listing) {
		t.Fatalf("without timestamped files all files must be kept, got %d", len(got))
	}
}

func TestParseMetadata(t *testing.T) {
	data := `<?xml version="1.0"?>
<metadata>
  <groupId>com.example</groupId>
  <artifactId>lib-a</artifactId>
  <version>1.0-SNAPSHOT</version>
  <versioning>
    <snapshot>
      <timestamp>20261215.101500</timestamp>
      <buildNumber>7</buildNumber>
    </snapshot>
    <lastUpdated>20261215.101621</lastUpdated>
    <snapshotVersions>
      <snapshotVersion>
        <extension>pom</extension>
        <value>1.0-20261215.101500-7</value>
        <updated>20261215101500</updated>
      </snapshotVersion>
      <snapshotVersion>
        <extension>jar</extension>
        <classifier>sources</classifier>
        <value>1.0-20261215.101500-7</value>
        <updated>20261215101500</updated>
      </snapshotVersion>
    </snapshotVersions>
  </versioning>
</metadata>`
	m, err := Parse([]byte(data))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if m.Timestamp != "20261215.101500" || m.BuildNumber != "7" {
		t.Fatalf("meta = %+v", m)
	}
	if len(m.Versions) != 2 {
		t.Fatalf("versions = %+v", m.Versions)
	}
	if m.Versions[1].Classifier != "sources" || m.Versions[1].Extension != "jar" {
		t.Fatalf("versions[1] = %+v", m.Versions[1])
	}
}

func TestParseBrokenMetadata(t *testing.T) {
	for _, data := range []string{"<metadata><unclosed>", "plain text", "<metadata></metadata>"} {
		if _, err := Parse([]byte(data)); err == nil {
			t.Fatalf("Parse(%q): want error", data)
		}
	}
	_, err := Parse([]byte("<metadata><unclosed>"))
	if err == nil || !strings.Contains(err.Error(), "cannot parse maven-metadata.xml") {
		t.Fatalf("want parse error, got: %v", err)
	}
}
