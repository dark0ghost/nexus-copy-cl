package gav

import (
	"fmt"
	"os"
	"strings"
)

type GAV struct {
	GroupID    string
	ArtifactID string
	Version    string
}

func (g GAV) String() string {
	return g.GroupID + ":" + g.ArtifactID + ":" + g.Version
}

func (g GAV) IsSnapshot() bool {
	return strings.HasSuffix(g.Version, "-SNAPSHOT")
}

func (g GAV) DirPath() string {
	return strings.ReplaceAll(g.GroupID, ".", "/") + "/" + g.ArtifactID + "/" + g.Version
}

func validName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

func Parse(s string) (GAV, error) {
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return GAV{}, fmt.Errorf("invalid GAV format %q: expected groupId:artifactId:version", s)
	}
	g := GAV{
		GroupID:    strings.TrimSpace(parts[0]),
		ArtifactID: strings.TrimSpace(parts[1]),
		Version:    strings.TrimSpace(parts[2]),
	}
	if g.GroupID == "" || g.ArtifactID == "" || g.Version == "" {
		return GAV{}, fmt.Errorf("invalid GAV %q: groupId, artifactId and version must not be empty", s)
	}
	if !validName(g.GroupID) {
		return GAV{}, fmt.Errorf("invalid GAV %q: groupId contains invalid characters", s)
	}
	if !validName(g.ArtifactID) {
		return GAV{}, fmt.Errorf("invalid GAV %q: artifactId contains invalid characters", s)
	}
	if strings.ContainsAny(g.Version, ": \t") {
		return GAV{}, fmt.Errorf("invalid GAV %q: version must not contain %q or whitespace", s, ":")
	}
	return g, nil
}

func ParseFile(path string) ([]GAV, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read GAV list file %s: %w", path, err)
	}
	var out []GAV
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		g, err := Parse(line)
		if err != nil {
			return nil, fmt.Errorf("%s: line %d: %w", path, i+1, err)
		}
		out = append(out, g)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("GAV list file %s contains no GAVs", path)
	}
	return out, nil
}

func Merge(lists ...[]GAV) []GAV {
	seen := make(map[string]struct{})
	var out []GAV
	for _, list := range lists {
		for _, g := range list {
			if _, ok := seen[g.String()]; ok {
				continue
			}
			seen[g.String()] = struct{}{}
			out = append(out, g)
		}
	}
	return out
}
