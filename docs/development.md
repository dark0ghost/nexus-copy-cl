# Development

## Requirements

- Go 1.27 or newer. Tests need no Nexus server: everything that talks HTTP
  uses `httptest`, everything that touches files uses `t.TempDir()`.

## Layout

```text
cmd/main.go                 entry point; holds the version set at build time
internal/cli/               flags, config resolution, wiring, exit codes
internal/config/            YAML config, environment variables, validation
internal/gav/               groupId:artifactId:version parsing, --file lists
internal/nexus/             Nexus 2 and 3 clients over one Client interface
internal/localrepo/         the same Client interface over a directory
internal/snapshot/          maven-metadata.xml parsing, SNAPSHOT file selection
internal/transfer/          plan, preflight, retries, the copy engine
internal/report/            progress lines and the summary
```

The central abstraction is `nexus.Client` in `internal/nexus/client.go`:

```go
type Client interface {
	Kind() Kind
	RepoInfo(ctx context.Context, repo string) (RepoInfo, error)
	ListVersion(ctx context.Context, g gav.GAV) ([]File, error)
	ReadSmall(ctx context.Context, path string, max int64) ([]byte, error)
	Stat(ctx context.Context, path string) (bool, string, error)
	Download(ctx context.Context, path string) (io.ReadCloser, int64, error)
	Upload(ctx context.Context, path string, r io.Reader, size int64) error
}
```

The transfer engine in `internal/transfer` knows nothing about HTTP or the
file system; it works with two `Client`s. A new kind of source or destination
is a new implementation of this interface.

`internal/cli` is built on `urfave/cli/v3`. The help text and the error
messages of flag parsing are kept compatible with the earlier `cobra` version
(`helpTemplate`, `normalizeUsageError` in `root.go`); the tests in
`TestHelpAndVersion`, `TestShortHelpAndVersionFlags` and `TestUsageErrors`
pin that output.

## Everyday commands

```bash
go vet ./...
go test -race ./...
gofmt -l .                  # must print nothing
go build ./cmd
```

CI runs the same (`ci.yml`), plus a multi-platform `docker build`.

## Tests

```bash
go test ./...                                  # all
go test -race ./internal/transfer              # one package with the race detector
go test ./internal/cli -run TestEndToEndCopy -v
go test ./internal/nexus -run TestDetectNexus3 -count=1  # bypass the test cache
```

- `internal/cli/root_test.go` has `nx3srv`, an in-process fake of Nexus 3
  that serves components, content, checksums and accepts uploads.
- `internal/nexus/testing_test.go` has `fakeNexus` for the client tests.
- `internal/transfer/fake_test.go` has `fakeRepo`, an in-memory `Client` for
  the plan and the engine tests.
- `internal/cli/local_test.go` covers copies with a `file://` side.

## Benchmarks

Six packages have a `bench_test.go` (`cli`, `config`, `gav`, `report`,
`snapshot`, `transfer`). None of them reaches the network beyond `localhost`:

```bash
go test -run '^$' -bench . -benchtime=200x ./...     # everything, about 30 s
go test -run '^$' -bench BenchmarkResolve ./internal/transfer
go test -run '^$' -bench . ./internal/gav            # allocations are reported (b.ReportAllocs)
go test -run '^$' -bench BenchmarkResolve -cpuprofile cpu.out ./internal/transfer
go tool pprof cpu.out
```

| Area | Benchmarks | What they measure |
|---|---|---|
| `internal/gav` | `Parse`, `ParseFile`, `Merge` | Parsing of coordinates and of `--file` lists, up to 10 000 lines. |
| `internal/snapshot` | `Parse`, `Select` | `maven-metadata.xml` parsing and SNAPSHOT file selection. |
| `internal/transfer` | `Resolve`, `ResolveAll`, `EngineRunHTTP`, `RetrierDo`, `Decide`, `Preflight` | Planning and the engine over `httptest`, retries. |
| `internal/config` | `ResolveValidate`, `Load` | Configuration resolution. |
| `internal/report` | `Reporter1000Events` | Output formatting. |
| `internal/cli` | `ExecuteIOEndToEnd` | The whole tool on 6 GAVs with two `httptest` servers. |

Numbers move between runs; compare before and after a change on the same
machine with `-count=10`, or use `benchstat`:

```bash
go test -run '^$' -bench . -benchtime=200x -count=10 ./internal/transfer > old.txt
# change the code
go test -run '^$' -bench . -benchtime=200x -count=10 ./internal/transfer > new.txt
benchstat old.txt new.txt
```

For reference, on a development machine: `gav.Parse` takes about 200 ns with
one allocation, resolving 1 500 GAVs about 26 ms, and the engine overhead is
about 140 µs and 315 allocations per file. The time of a real copy is
dominated by the network, so the benchmarks are here to catch regressions and
races, not to tune copying.

## Races

CI and the everyday commands run tests with `-race`, but the detector only
sees what the tests run in parallel. The parallel paths are covered by
dedicated tests, named `TestConcurrent…` or placed in `race_test.go`:

| Package | What runs in parallel |
|---|---|
| `internal/transfer` | `ResolveAll` with many SNAPSHOT versions and no metadata, mixed with errors; the engine with 32 workers; abort and cancel in the middle of a run; one `Retrier` shared by all workers |
| `internal/localrepo` | Uploads, listings, stats and downloads on one directory; 32 uploads of the same file; a listing while an upload finishes |
| `internal/nexus` | The first use of one client by 64 goroutines (detection happens once); concurrent reads and uploads through one client |
| `internal/report` | Events from 32 workers; lines never interleave |
| `internal/cli` | The whole tool with `--concurrency 16`, local to Nexus and back |

Two defects were found by these tests. `snapshot.tsReCache` was a plain map
written from the goroutines of `ResolveAll`; with the map put back,
`TestResolveAllConcurrentSnapshotsWithoutMetadata` fails with `DATA RACE` and
`concurrent map writes`. `localrepo.ListVersion` failed when an upload
renamed its temp file between reading the directory and `Info()`, and listed
such temp files as artifacts.

When you add a path that runs in a worker, add a test that puts many workers
on it, and run it with `-race -count=5`.

## Against a real Nexus

The unit tests run against in-process fakes and prove the logic, not that
the fakes behave like Nexus. A real server changed the code each time it was
tried, so run the copy paths against one before a release.

```bash
docker compose -f deploy/nexus/docker-compose.yml up -d      # Nexus 3, about 5 minutes
# see deploy/nexus/README.md for the first steps: password, EULA
go build -o /tmp/nexus-copy-cli ./cmd
export NEXUS_COPY_SOURCE_USERNAME=admin NEXUS_COPY_SOURCE_PASSWORD=... \
       NEXUS_COPY_DEST_USERNAME=admin NEXUS_COPY_DEST_PASSWORD=...
N=/tmp/nexus-copy-cli; H=http://127.0.0.1:8081; D=$(mktemp -d)

$N --source-url $H --source-repository maven-releases --dest-url file://$D/out com.example:real-lib:1.0.0
$N --source-url $H --source-repository maven-snapshots --dest-url file://$D/out com.example:real-lib:1.0-SNAPSHOT
$N --source-url file://$D/out --dest-url $H --dest-repository copy-test --dest-snapshot-repository copy-snap \
     com.example:real-lib:1.0.0 com.example:real-lib:1.0-SNAPSHOT
$N --source-url $H --source-repository maven-central --dest-url file://$D/central org.slf4j:slf4j-api:2.0.13
```

What a real Nexus 3 (3.99.2, Community Edition) taught, all of it now in
tests:

| Finding | Where it lives |
|---|---|
| `/components` ignores `namespace`, `name`, `version`: the whole repository comes back | `nexus3.componentsOf` filters every page by the exact coordinates; `TestNexus3ListingIsFilteredByExactGAV` |
| Asset paths start with `/` | trimmed in `ListVersion` |
| Each snapshot build is its own component | `gav.IsBuildVersion`, `buildVersion`; `TestNexus3SnapshotBuildsAreListed` |
| A proxy lists nothing until the files were requested once | `warmProxy` requests the POM and the main artifact; `TestNexus3ProxyIsWarmedUp` |
| `<packaging>bundle</packaging>` is published as `.jar` | `fileExtension`; `TestFileExtension` |
| A component shows up in the listings about two seconds after its upload: a copy read back at once was "not found" | the listing is polled for a few seconds when the POM is there; `TestNexus3ProxyIsWarmedUp` |
| A snapshot was uploaded into a `RELEASE` repository and failed one file at a time | preflight targets; `TestSnapshotIntoReleaseRepoIsRefusedBeforeUpload` |
| A throttled account (`429 Too many authentication attempts`) came as a whole HTML page, and as "cannot detect Nexus version" | `errorBody`, `describeProbe`; `TestErrorBody`, `TestDetectFailureNamesTheAnswers` |
| Credentials from the environment broke a `file://` side | credentials and `api` are ignored for a directory |
| A file system error (a directory that cannot be written, a full temp disk) was retried four times, for eight seconds | `nexus.ErrPermanent`; `TestFileSystemErrorsAreNotRetried`, `TestEngineDoesNotRetryDiskErrors` |
| A raw `PUT` leaves no `.sha1`/`.md5` next to the file: Nexus 3 generates none | not a defect: checksums are copied only when the source has them |

Checked against the real server with `deploy/nexus/faultproxy.go`, a proxy
that breaks responses on purpose:

| Scenario | Result |
|---|---|
| `503` on the first requests, retries on | copied after the backoff |
| `503` on every request, no retries | every file `FAILED`, exit `1`, nothing written |
| every download cut after 1 KiB, once per request | retried, checksum verified |
| every download cut, retries exhausted | every file `FAILED`, exit `1`, no temp file left |
| one byte flipped in each jar | `sha1 mismatch`, the jars are not uploaded |
| `429` with `Retry-After: 2` | the 2 seconds are honoured |
| the server never answers, `--timeout 1s` | `context deadline exceeded` after the timeout per attempt |
| an upload slower than `--timeout` | `FAILED`, exit `1` |
| uploads answered `401` | the run aborts, exit `2` |
| 800 MB in 4 files, local to Nexus and back, concurrency 4 and 8 | checksums verified; about 4 s and 2 s on localhost |
| `SIGTERM` in the middle of a copy | exit `130`, no half-written file, no temp file; the next run completes the copy |

The fake of Nexus 3 in `internal/cli/root_test.go` (`nx3srv`) answers both
listing endpoints with every registered component, without filters, the way
Nexus 3.99 does: keep it so when you extend it.

Never tried for real:

- **Nexus 2.** Its client is written from the documented API and tested with
  hand-made fixtures only.
- **Other versions of Nexus 3** than 3.99.2. Where an older version behaves
  differently, that is modelled in tests, not observed.
- **The release workflow.** No tag was pushed: binaries, the image in
  `ghcr.io` and the GitHub Release were never built by GitHub.
- **The fish and PowerShell completion scripts.** Not executed; bash was run
  for real.

## Building a release by hand

```bash
VERSION=v1.2.3
CGO_ENABLED=0 go build -trimpath \
  -ldflags "-s -w -X main.version=$VERSION" -o nexus-copy-cli ./cmd
./nexus-copy-cli --version          # nexus-copy-cli version v1.2.3

docker build --build-arg VERSION=$VERSION -t nexus-copy-cli:$VERSION .
```

## Commit checklist

- `go vet ./...`, `go test -race ./...` pass, `gofmt -l .` prints nothing.
- A new flag is listed in `docs/configuration.md` and has a test.
- A change in behaviour is reflected in `docs/usage.md` and in the tests that
  pin the output (`root_test.go`).
- `README.md` stays a short overview; the details go to `docs/`.
