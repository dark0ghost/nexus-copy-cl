package transfer

import (
	"context"
	"strings"
	"testing"

	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/nexus"
)

var relGAV = gav.GAV{GroupID: "com.example", ArtifactID: "lib-a", Version: "1.0.0"}
var snapGAV = gav.GAV{GroupID: "com.example", ArtifactID: "lib-a", Version: "1.0-SNAPSHOT"}

func releaseListing() []nexus.File {
	dir := relGAV.DirPath()
	return []nexus.File{
		{Path: dir + "/lib-a-1.0.0.pom", Size: 500},
		{Path: dir + "/lib-a-1.0.0.jar", Size: 1234},
		{Path: dir + "/lib-a-1.0.0-sources.jar", Size: 567},
		{Path: dir + "/maven-metadata.xml", Size: 300},
	}
}

const snapshotMeta = `<?xml version="1.0"?>
<metadata>
  <groupId>com.example</groupId>
  <artifactId>lib-a</artifactId>
  <version>1.0-SNAPSHOT</version>
  <versioning>
    <snapshot>
      <timestamp>20261215.101500</timestamp>
      <buildNumber>7</buildNumber>
    </snapshot>
    <snapshotVersions>
      <snapshotVersion><extension>pom</extension><value>1.0-20261215.101500-7</value></snapshotVersion>
      <snapshotVersion><extension>jar</extension><value>1.0-20261215.101500-7</value></snapshotVersion>
    </snapshotVersions>
  </versioning>
</metadata>`

func snapshotListing() []nexus.File {
	dir := snapGAV.DirPath()
	return []nexus.File{
		{Path: dir + "/lib-a-1.0-SNAPSHOT.pom", Size: 500},
		{Path: dir + "/lib-a-1.0-SNAPSHOT.jar", Size: 1000},
		{Path: dir + "/lib-a-1.0-20261214.090000-6.jar", Size: 900},
		{Path: dir + "/lib-a-1.0-20261215.101500-7.pom", Size: 500},
		{Path: dir + "/lib-a-1.0-20261215.101500-7.jar", Size: 1000},
		{Path: dir + "/maven-metadata.xml", Size: 300},
	}
}

func namesOf(items []*PlanItem) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, it := range items {
		m[it.File.Name()] = true
	}
	return m
}

func TestResolveRelease(t *testing.T) {
	src := newFakeRepo()
	src.listing[relGAV.DirPath()] = releaseListing()
	src.files[relGAV.DirPath()+"/lib-a-1.0.0.jar"] = []byte("jar-content")
	dest := Dest{Client: newFakeRepo(), Repo: "rel"}

	items, err := Resolve(context.Background(), src, relGAV, dest)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	n := namesOf(items)
	for _, want := range []string{"lib-a-1.0.0.pom", "lib-a-1.0.0.jar", "lib-a-1.0.0-sources.jar"} {
		if !n[want] {
			t.Fatalf("missing main %q in %v", want, n)
		}
	}
	if n["maven-metadata.xml"] {
		t.Fatal("maven-metadata.xml must be excluded from a release plan")
	}
	mains := 0
	for _, it := range items {
		if it.DestRepo != "rel" {
			t.Fatalf("DestRepo = %q, want rel", it.DestRepo)
		}
		if !it.Optional {
			mains++
		}
	}
	if mains != 3 {
		t.Fatalf("mains = %d, want 3", mains)
	}
	if len(items) != 9 {
		t.Fatalf("items = %d, want 9 (3 mains + 6 checksum companions)", len(items))
	}
}

func TestResolveReleaseSHAFromSibling(t *testing.T) {
	src := newFakeRepo()
	src.listing[relGAV.DirPath()] = releaseListing()
	src.files[relGAV.DirPath()+"/lib-a-1.0.0.jar"] = []byte("jar-content")
	dest := Dest{Client: newFakeRepo(), Repo: "rel"}

	items, err := Resolve(context.Background(), src, relGAV, dest)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	for _, it := range items {
		if it.File.Name() == "lib-a-1.0.0.jar" && it.File.SHA1 == "" {
			t.Fatal("expected sha1 read from sibling .sha1 on source")
		}
	}
}

func TestResolveChecksumFromListing(t *testing.T) {
	src := newFakeRepo()
	listing := releaseListing()
	listing = append(listing, nexus.File{Path: relGAV.DirPath() + "/lib-a-1.0.0.jar.sha1", Size: 41})
	src.listing[relGAV.DirPath()] = listing
	dest := Dest{Client: newFakeRepo(), Repo: "rel"}

	items, err := Resolve(context.Background(), src, relGAV, dest)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	count := 0
	for _, it := range items {
		if it.File.Name() == "lib-a-1.0.0.jar.sha1" {
			count++
			if it.Optional {
				t.Fatal("checksum present in listing must not be optional")
			}
		}
	}
	if count != 1 {
		t.Fatalf("jar.sha1 items = %d, want 1", count)
	}
}

func TestResolveSnapshot(t *testing.T) {
	src := newFakeRepo()
	src.listing[snapGAV.DirPath()] = snapshotListing()
	src.meta[snapGAV.DirPath()+"/maven-metadata.xml"] = snapshotMeta
	destClient := newFakeRepo()
	dest := Dest{Client: destClient, Repo: "rel", SnapshotRepo: "snap"}

	items, err := Resolve(context.Background(), src, snapGAV, dest)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	n := namesOf(items)
	for _, want := range []string{
		"lib-a-1.0-20261215.101500-7.pom", "lib-a-1.0-20261215.101500-7.jar",
		"lib-a-1.0-SNAPSHOT.pom", "lib-a-1.0-SNAPSHOT.jar", "maven-metadata.xml",
	} {
		if !n[want] {
			t.Fatalf("missing %q in %v", want, n)
		}
	}
	if n["lib-a-1.0-20261214.090000-6.jar"] {
		t.Fatal("stale snapshot build must be excluded")
	}
	for _, it := range items {
		if it.DestRepo != "snap" {
			t.Fatalf("snapshot items must target the snapshot repository, got %q", it.DestRepo)
		}
	}
}

func TestResolveSnapshotFallbackRepo(t *testing.T) {
	src := newFakeRepo()
	src.listing[snapGAV.DirPath()] = snapshotListing()
	src.meta[snapGAV.DirPath()+"/maven-metadata.xml"] = snapshotMeta
	dest := Dest{Client: newFakeRepo(), Repo: "rel"}

	items, err := Resolve(context.Background(), src, snapGAV, dest)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	for _, it := range items {
		if it.DestRepo != "rel" {
			t.Fatalf("without snapshot_repository items must target the main repository, got %q", it.DestRepo)
		}
	}
}

func TestResolveSnapshotMetadataMissing(t *testing.T) {
	src := newFakeRepo()
	src.listing[snapGAV.DirPath()] = snapshotListing()
	dest := Dest{Client: newFakeRepo(), Repo: "rel", SnapshotRepo: "snap"}

	items, err := Resolve(context.Background(), src, snapGAV, dest)
	if err != nil {
		t.Fatalf("Resolve with missing metadata must not fail: %v", err)
	}
	n := namesOf(items)
	if n["lib-a-1.0-20261214.090000-6.jar"] {
		t.Fatal("fallback must exclude stale builds")
	}
	if !n["lib-a-1.0-20261215.101500-7.jar"] {
		t.Fatal("fallback must keep the latest build")
	}
}

func TestResolveSnapshotBrokenMetadata(t *testing.T) {
	src := newFakeRepo()
	src.listing[snapGAV.DirPath()] = snapshotListing()
	src.meta[snapGAV.DirPath()+"/maven-metadata.xml"] = "<metadata><unclosed>"
	dest := Dest{Client: newFakeRepo(), Repo: "rel"}

	_, err := Resolve(context.Background(), src, snapGAV, dest)
	if err == nil || !strings.Contains(err.Error(), "cannot parse maven-metadata.xml") {
		t.Fatalf("want metadata parse error, got: %v", err)
	}
}

func TestResolveNotFound(t *testing.T) {
	src := newFakeRepo()
	dest := Dest{Client: newFakeRepo(), Repo: "rel"}
	_, err := Resolve(context.Background(), src, relGAV, dest)
	if err == nil {
		t.Fatal("want error for missing GAV")
	}
}

func TestResolveAllOrderAndErrors(t *testing.T) {
	src := newFakeRepo()
	other := gav.GAV{GroupID: "org.foo", ArtifactID: "lib-b", Version: "2.0"}
	src.listing[relGAV.DirPath()] = releaseListing()
	src.listing[other.DirPath()] = []nexus.File{{Path: other.DirPath() + "/lib-b-2.0.pom", Size: 100}}
	dest := Dest{Client: newFakeRepo(), Repo: "rel"}

	plan, err := ResolveAll(context.Background(), src, []gav.GAV{relGAV, gav.GAV{GroupID: "org.foo", ArtifactID: "missing", Version: "1.0"}, other}, dest, 2)
	if err != nil {
		t.Fatalf("ResolveAll: %v", err)
	}
	if len(plan.GAVErrors) != 1 || plan.GAVErrors[0].GAV.String() != "org.foo:missing:1.0" {
		t.Fatalf("GAVErrors = %+v", plan.GAVErrors)
	}
	var order []string
	for _, it := range plan.Items {
		if it.Optional {
			continue
		}
		order = append(order, it.GAV.String())
	}
	if len(order) != 4 || order[0] != "com.example:lib-a:1.0.0" || order[1] != "com.example:lib-a:1.0.0" || order[2] != "com.example:lib-a:1.0.0" || order[3] != "org.foo:lib-b:2.0" {
		t.Fatalf("plan order must preserve GAV order, got %v", order)
	}
}

func TestPreflight(t *testing.T) {
	mkDest := func(kind nexus.Kind) *fakeRepo {
		d := newFakeRepo()
		d.kind = kind
		d.repos["rel"] = nexus.RepoInfo{Name: "rel", Format: "maven2", Type: "hosted"}
		d.repos["snap"] = nexus.RepoInfo{Name: "snap", Format: "maven2", Type: "hosted"}
		d.repos["grp"] = nexus.RepoInfo{Name: "grp", Format: "maven2", Type: "group"}
		d.repos["npm"] = nexus.RepoInfo{Name: "npm", Format: "npm", Type: "hosted"}
		return d
	}

	d := mkDest(nexus.KindNexus3)
	d.policy["rel"] = "RELEASE"
	if err := Preflight(context.Background(), d, []RepoTarget{{Name: "rel", Snapshot: true}}); err == nil || !strings.Contains(err.Error(), "does not accept SNAPSHOT") {
		t.Fatalf("want SNAPSHOT policy error, got: %v", err)
	}
	if err := Preflight(context.Background(), d, []RepoTarget{{Name: "rel", Snapshot: false}}); err != nil {
		t.Fatalf("release repo must accept releases, got: %v", err)
	}
	d2 := mkDest(nexus.KindNexus3)
	d2.policy["snap"] = "SNAPSHOT"
	if err := Preflight(context.Background(), d2, []RepoTarget{{Name: "snap", Snapshot: false}}); err == nil || !strings.Contains(err.Error(), "does not accept release") {
		t.Fatalf("want release policy error, got: %v", err)
	}
	if err := Preflight(context.Background(), d2, []RepoTarget{{Name: "snap", Snapshot: true}}); err != nil {
		t.Fatalf("snapshot repo must accept snapshots, got: %v", err)
	}
	d3 := mkDest(nexus.KindNexus2)
	d3.policy["rel"] = "RELEASE"
	if err := Preflight(context.Background(), d3, []RepoTarget{{Name: "rel", Snapshot: true}}); err != nil {
		t.Fatalf("version policy must not be checked on nexus2, got: %v", err)
	}
	d4 := mkDest(nexus.KindNexus3)
	if err := Preflight(context.Background(), d4, []RepoTarget{{Name: "grp", Snapshot: false}}); err == nil || !strings.Contains(err.Error(), "only hosted") {
		t.Fatalf("want hosted error, got: %v", err)
	}
	d5 := mkDest(nexus.KindNexus3)
	if err := Preflight(context.Background(), d5, []RepoTarget{{Name: "npm", Snapshot: false}}); err == nil || !strings.Contains(err.Error(), "not a maven repository") {
		t.Fatalf("want format error, got: %v", err)
	}
	d6 := mkDest(nexus.KindNexus3)
	if err := Preflight(context.Background(), d6, []RepoTarget{{Name: "missing", Snapshot: false}}); err == nil || !strings.Contains(err.Error(), "not found on destination") {
		t.Fatalf("want not-found error, got: %v", err)
	}
	d7 := mkDest(nexus.KindNexus3)
	if err := Preflight(context.Background(), d7, []RepoTarget{{Name: "rel", Snapshot: false}, {Name: "snap", Snapshot: true}}); err != nil {
		t.Fatalf("Preflight ok case: %v", err)
	}
	if err := Preflight(context.Background(), d7, []RepoTarget{{Name: "rel", Snapshot: false}, {Name: "rel", Snapshot: false}}); err != nil {
		t.Fatalf("Preflight duplicate repos: %v", err)
	}
}

func TestDecide(t *testing.T) {
	dest := newFakeRepo()
	path := "com/example/lib-a/1.0.0/lib-a-1.0.0.jar"
	dest.files[path] = []byte("jar-content")

	same := mkItem(relGAV, path, "jar-content", "rel")
	diff := mkItem(relGAV, path, "other-content", "rel")
	absent := mkItem(relGAV, "com/example/lib-a/1.0.0/new.jar", "x", "rel")

	if err := Decide(context.Background(), Dest{Client: dest, Repo: "rel"}, []*PlanItem{same, diff, absent}, false); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if same.Decision != DecisionSkip {
		t.Fatalf("same content must be skipped, got %q", same.Decision)
	}
	if diff.Decision != DecisionCopy {
		t.Fatalf("different content must be copied, got %q", diff.Decision)
	}
	if absent.Decision != DecisionCopy {
		t.Fatalf("absent must be copied, got %q", absent.Decision)
	}

	noSHA := mkItem(relGAV, path, "jar-content", "rel")
	dest.noSHA[path] = true
	if err := Decide(context.Background(), Dest{Client: dest, Repo: "rel"}, []*PlanItem{noSHA}, false); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if noSHA.Decision != DecisionSkip {
		t.Fatalf("existing file without dest sha1 must be skipped, got %q", noSHA.Decision)
	}

	ow := mkItem(relGAV, path, "jar-content", "rel")
	if err := Decide(context.Background(), Dest{Client: dest, Repo: "rel"}, []*PlanItem{ow}, true); err != nil {
		t.Fatalf("Decide overwrite: %v", err)
	}
	if ow.Decision != DecisionCopy {
		t.Fatalf("overwrite must always copy, got %q", ow.Decision)
	}
}
