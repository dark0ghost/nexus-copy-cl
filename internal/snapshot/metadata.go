package snapshot

import (
	"encoding/xml"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"nexus-copy-cli/internal/gav"
	"nexus-copy-cli/internal/nexus"
)

type SnapshotVersion struct {
	Extension  string `xml:"extension"`
	Classifier string `xml:"classifier"`
	Value      string `xml:"value"`
}

type Metadata struct {
	Timestamp   string            `xml:"versioning>snapshot>timestamp"`
	BuildNumber string            `xml:"versioning>snapshot>buildNumber"`
	Versions    []SnapshotVersion `xml:"versioning>snapshotVersions>snapshotVersion"`
}

const metadataName = "maven-metadata.xml"

func Parse(data []byte) (*Metadata, error) {
	var m Metadata
	if err := xml.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("cannot parse maven-metadata.xml: %w", err)
	}
	if m.Timestamp == "" && m.BuildNumber == "" && len(m.Versions) == 0 {
		return nil, fmt.Errorf("maven-metadata.xml has no snapshot info")
	}
	return &m, nil
}

func versionBase(version string) string {
	return strings.TrimSuffix(version, "-SNAPSHOT")
}

func timestampedPrefix(a, version string) string {
	return a + "-" + versionBase(version) + "-"
}

// tsReCache is read from the goroutines of ResolveAll: it must be concurrent-safe.
var tsReCache sync.Map

func tsRe(a, version string) *regexp.Regexp {
	key := a + ":" + version
	if re, ok := tsReCache.Load(key); ok {
		return re.(*regexp.Regexp)
	}
	prefix := a + "-" + versionBase(version)
	re := regexp.MustCompile("^" + regexp.QuoteMeta(prefix) + `-(\d{8}\.\d{6})-(\d+)(?:-([^.]+))?\.([^.]+)$`)
	tsReCache.Store(key, re)
	return re
}

type tsKey struct {
	ts string
	bn int
}

func latestFromNames(g gav.GAV, files []nexus.File) (tsKey, bool) {
	var best tsKey
	found := false
	for _, f := range files {
		name := f.Name()
		if name == metadataName {
			continue
		}
		m := tsRe(g.ArtifactID, g.Version).FindStringSubmatch(name)
		if m == nil {
			continue
		}
		bn, err := strconv.Atoi(m[2])
		if err != nil {
			continue
		}
		k := tsKey{ts: m[1], bn: bn}
		if !found || k.ts > best.ts || (k.ts == best.ts && k.bn > best.bn) {
			best, found = k, true
		}
	}
	return best, found
}

func Select(g gav.GAV, listing []nexus.File, meta *Metadata, metaOnSource bool) []nexus.File {
	var out []nexus.File
	seen := make(map[string]bool)
	add := func(f nexus.File) {
		if seen[f.Path] {
			return
		}
		seen[f.Path] = true
		out = append(out, f)
	}
	addMeta := func() {
		for _, f := range listing {
			if f.Name() == metadataName {
				add(f)
				return
			}
		}
		if metaOnSource {
			add(nexus.File{Path: g.DirPath() + "/" + metadataName})
		}
	}

	if meta != nil {
		if len(meta.Versions) > 0 {
			for _, sv := range meta.Versions {
				if sv.Value == "" || sv.Extension == "" {
					continue
				}
				tsName := g.ArtifactID + "-" + sv.Value
				baseName := g.ArtifactID + "-" + g.Version
				if sv.Classifier != "" {
					tsName += "-" + sv.Classifier
					baseName += "-" + sv.Classifier
				}
				tsName += "." + sv.Extension
				baseName += "." + sv.Extension
				addByName(add, listing, tsName)
				addByName(add, listing, baseName)
			}
			addMeta()
			return out
		}
		prefix := timestampedPrefix(g.ArtifactID, g.Version) + meta.Timestamp + "-" + meta.BuildNumber
		var exts []nexus.File
		for _, f := range listing {
			if strings.HasPrefix(f.Name(), prefix) {
				add(f)
				exts = append(exts, f)
			}
		}
		for _, f := range exts {
			name := f.Name()
			rest := strings.TrimPrefix(name, prefix)
			extIdx := strings.LastIndex(rest, ".")
			if extIdx < 0 {
				continue
			}
			cls := rest[:extIdx]
			ext := rest[extIdx+1:]
			base := g.ArtifactID + "-" + g.Version
			if cls != "" {
				cls = strings.TrimPrefix(cls, "-")
				if cls != "" {
					base += "-" + cls
				}
			}
			base += "." + ext
			addByName(add, listing, base)
		}
		addMeta()
		return out
	}

	key, hasTS := latestFromNames(g, listing)
	for _, f := range listing {
		name := f.Name()
		if hasTS {
			if m := tsRe(g.ArtifactID, g.Version).FindStringSubmatch(name); m != nil {
				k := tsKey{ts: m[1]}
				k.bn, _ = strconv.Atoi(m[2])
				if k.ts != key.ts || k.bn != key.bn {
					continue
				}
				add(f)
				continue
			}
		}
		add(f)
	}
	addMeta()
	return out
}

func addByName(add func(nexus.File), listing []nexus.File, name string) {
	for _, f := range listing {
		if f.Name() == name {
			add(f)
			return
		}
	}
}

func SortFiles(files []nexus.File) {
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
}
