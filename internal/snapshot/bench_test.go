package snapshot

import (
	"fmt"
	"testing"

	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/nexus"
)

const benchMetaXML = `<?xml version="1.0" encoding="UTF-8"?>
<metadata modelVersion="1.1.0">
  <groupId>com.example.commons</groupId>
  <artifactId>commons-lib</artifactId>
  <version>2.3.0-SNAPSHOT</version>
  <versioning>
    <snapshot>
      <timestamp>20261215.101500</timestamp>
      <buildNumber>7</buildNumber>
    </snapshot>
    <lastUpdated>20261215101621</lastUpdated>
    <snapshotVersions>
      <snapshotVersion>
        <extension>pom</extension>
        <value>2.3.0-20261215.101500-7</value>
        <updated>20261215101500</updated>
      </snapshotVersion>
      <snapshotVersion>
        <extension>jar</extension>
        <value>2.3.0-20261215.101500-7</value>
        <updated>20261215101500</updated>
      </snapshotVersion>
      <snapshotVersion>
        <extension>jar</extension>
        <classifier>sources</classifier>
        <value>2.3.0-20261215.101500-7</value>
        <updated>20261215101500</updated>
      </snapshotVersion>
      <snapshotVersion>
        <extension>jar</extension>
        <classifier>javadoc</classifier>
        <value>2.3.0-20261215.101500-7</value>
        <updated>20261215101500</updated>
      </snapshotVersion>
      <snapshotVersion>
        <extension>module</extension>
        <value>2.3.0-20261215.101500-7</value>
        <updated>20261215101500</updated>
      </snapshotVersion>
    </snapshotVersions>
  </versioning>
</metadata>`

var (
	benchMeta   *Metadata
	benchErr    error
	benchFiles  []nexus.File
	benchParsed *Metadata
)

func BenchmarkParse(b *testing.B) {
	data := []byte(benchMetaXML)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		benchParsed, benchErr = Parse(data)
	}
	if benchErr != nil {
		b.Fatalf("Parse: %v", benchErr)
	}
}

// benchListing builds a version directory with several timestamped builds
// (6 files each) plus base copies and checksums, ~50 files in total.
func benchListing(g gav.GAV, builds int) []nexus.File {
	dir := g.DirPath()
	base := g.ArtifactID + "-" + g.Version
	suffixes := []string{".pom", ".jar", "-sources.jar", "-javadoc.jar", ".jar.sha1", ".pom.sha1"}
	var out []nexus.File
	for bIdx := 0; bIdx < builds; bIdx++ {
		ts := fmt.Sprintf("202612%02d.10%04d", 1+bIdx, bIdx)
		for _, sfx := range suffixes {
			name := fmt.Sprintf("%s-%s-%s-%d%s", g.ArtifactID, "2.3.0", ts, bIdx+1, sfx)
			out = append(out, nexus.File{Path: dir + "/" + name, Size: 4096})
		}
	}
	for _, sfx := range []string{".pom", ".jar", "-sources.jar", ".jar.asc", ".pom.md5", ".jar.md5"} {
		out = append(out, nexus.File{Path: dir + "/" + base + sfx, Size: 4096})
	}
	out = append(out, nexus.File{Path: dir + "/" + metadataName, Size: 1024})
	return out
}

func BenchmarkSelect(b *testing.B) {
	g := gav.GAV{GroupID: "com.example.commons", ArtifactID: "commons-lib", Version: "2.3.0-SNAPSHOT"}
	meta, err := Parse([]byte(benchMetaXML))
	if err != nil {
		b.Fatalf("Parse: %v", err)
	}
	listing := benchListing(g, 7)
	noVers := *meta
	noVers.Versions = nil

	b.Run("withSnapshotVersions", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchFiles = Select(g, listing, meta, true)
		}
	})
	b.Run("timestampOnly", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchFiles = Select(g, listing, &noVers, true)
		}
	})
	b.Run("noMetadata", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchFiles = Select(g, listing, nil, false)
		}
	})
}

func BenchmarkSortFiles(b *testing.B) {
	g := gav.GAV{GroupID: "com.example.commons", ArtifactID: "commons-lib", Version: "2.3.0-SNAPSHOT"}
	listing := benchListing(g, 8)
	sel := Select(g, listing, nil, false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		SortFiles(sel)
	}
}
