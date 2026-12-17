package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

const benchDstRepos = `[
	{"name": "rel", "format": "maven2", "type": "hosted", "url": "http://dst.example.com/repository/rel"},
	{"name": "snap", "format": "maven2", "type": "hosted", "url": "http://dst.example.com/repository/snap"}
]`

const benchDstSettings = `[
	{"name": "rel", "format": "maven2", "type": "hosted", "maven": {"versionPolicy": "RELEASE"}},
	{"name": "snap", "format": "maven2", "type": "hosted", "maven": {"versionPolicy": "SNAPSHOT"}}
]`

// BenchmarkExecuteIOEndToEnd runs the whole CLI (flag parsing, preflight,
// ResolveAll, engine over HTTP against a local httptest Nexus 3 fake, report)
// for a few release and snapshot GAVs. The destination is recreated before
// every iteration (outside the timer) so each run copies instead of skipping.
func BenchmarkExecuteIOEndToEnd(b *testing.B) {
	src := newNX3("repo")
	var gavs []string
	for i := 0; i < 3; i++ {
		rel := fmt.Sprintf("com/example/bench-lib-%d/1.0.%d", i, i)
		pom, jar := rel+fmt.Sprintf("/bench-lib-%d-1.0.%d.pom", i, i), rel+fmt.Sprintf("/bench-lib-%d-1.0.%d.jar", i, i)
		src.files[pom] = []byte("<project/>")
		src.files[jar] = []byte("jar-bytes-" + strings.Repeat("0123456789", 100))
		src.setComponents("com.example", fmt.Sprintf("bench-lib-%d", i), fmt.Sprintf("1.0.%d", i), []string{pom, jar})
		gavs = append(gavs, fmt.Sprintf("com.example:bench-lib-%d:1.0.%d", i, i))

		snap := fmt.Sprintf("com/example/bench-lib-%d/1.1.0-SNAPSHOT", i)
		tsPom := fmt.Sprintf("%s/bench-lib-%d-1.1.0-20261215.101500-7.pom", snap, i)
		tsJar := fmt.Sprintf("%s/bench-lib-%d-1.1.0-20261215.101500-7.jar", snap, i)
		src.files[snap+"/maven-metadata.xml"] = []byte(strings.ReplaceAll(snapshotMetaXML, "lib-a", fmt.Sprintf("bench-lib-%d", i)))
		src.files[snap+fmt.Sprintf("/bench-lib-%d-1.1.0-SNAPSHOT.pom", i)] = []byte("<project/>")
		src.files[snap+fmt.Sprintf("/bench-lib-%d-1.1.0-SNAPSHOT.jar", i)] = []byte("snap-jar")
		src.files[tsPom] = []byte("<project/>")
		src.files[tsJar] = []byte("ts-jar")
		src.setComponents("com.example", fmt.Sprintf("bench-lib-%d", i), "1.1.0-SNAPSHOT", []string{tsPom, tsJar,
			snap + fmt.Sprintf("/bench-lib-%d-1.1.0-SNAPSHOT.pom", i), snap + fmt.Sprintf("/bench-lib-%d-1.1.0-SNAPSHOT.jar", i),
			snap + "/maven-metadata.xml"})
		gavs = append(gavs, fmt.Sprintf("com.example:bench-lib-%d:1.1.0-SNAPSHOT", i))
	}
	srcSrv := httptest.NewServer(src)
	defer srcSrv.Close()
	tempDir := b.TempDir()

	var out, errBuf bytes.Buffer
	var code int
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		dst := newNX3("rel")
		dst.repos = benchDstRepos
		dst.settings = benchDstSettings
		dstSrv := httptest.NewServer(dst)
		args := append(copyArgs(srcSrv.URL, dstSrv.URL), "--temp-dir", tempDir)
		args = append(args, gavs...)
		out.Reset()
		errBuf.Reset()
		b.StartTimer()

		code = ExecuteIO(io.Discard, &errBuf, args...)

		b.StopTimer()
		dstSrv.Close()
		b.StartTimer()
	}
	if code != 0 {
		b.Fatalf("exit code = %d; stderr: %s", code, errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "copied: ") {
		b.Fatalf("unexpected stderr: %s", errBuf.String())
	}
}
