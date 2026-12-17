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
