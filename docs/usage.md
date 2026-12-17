# Usage

```text
nexus-copy-cli [flags] groupId:artifactId:version...
```

```bash
nexus-copy-cli \
  --source-url https://nexus-a.example.com --source-repository maven-public \
  --dest-url https://nexus-b.example.com --dest-repository maven-releases \
  --dest-snapshot-repository maven-snapshots \
  com.example:lib-a:1.0.0 com.example:lib-a:1.0-SNAPSHOT
```

How the source and destination are given is described in
[Configuration](configuration.md).

## Giving the artifacts

- As arguments: one or more `groupId:artifactId:version`.
- In a file with `--file PATH`: one GAV per line, `#` starts a comment, blank
  lines are ignored. Entries from the file and from the arguments are merged.

Only exact versions are copied. There is no "latest" or version range: give
the version, or resolve it beforehand.

## What gets copied

For each GAV the tool lists the version directory
(`<groupId with / instead of .>/<artifactId>/<version>/`) on the source.

**Release version**: every file of the directory, that is the `pom`, the main
artifact, classifier variants (`-sources`, `-javadoc`, `-tests`), signatures,
plus the `.sha1` and `.md5` checksum of each. `maven-metadata.xml` is left
out.

**SNAPSHOT version**: only the current build. `maven-metadata.xml` selects it;
when there is none, the latest timestamp in the file names does. Copied are:

- the timestamped files of that build, for example
  `lib-a-1.0-20261215.101500-7.jar`,
- their base-named copies, for example `lib-a-1.0-SNAPSHOT.jar`,
- `maven-metadata.xml`.

Older timestamped builds stay where they are.

Each file keeps its path: what was at `com/example/lib-a/1.0.0/x.jar` in the
source repository lands at the same path in the destination repository.

## Where snapshots go

| Destination setting | Release GAVs | SNAPSHOT GAVs |
|---|---|---|
| `--dest-repository R` only | `R` | `R` |
| `--dest-repository R` and `--dest-snapshot-repository S` | `R` | `S` |
| `file://` directory | the directory | the same directory |

On the source side `snapshot_repository` is not used: one source repository
serves all GAVs. To copy releases and snapshots from two different source
repositories, run the tool twice.

## How a run goes

1. **Validate** the configuration (exit code `2` on an error).
2. **Preflight the destination**: every target repository must exist, be a
   Maven repository, be *hosted* (only hosted repositories accept uploads),
   and, on Nexus 3, have a version policy that fits: a `RELEASE` repository
   rejects snapshots and a `SNAPSHOT` repository rejects releases.
3. **Resolve** every GAV: list its files, read checksums. A GAV that is not
   found or fails here is reported as `FAILED` and the others continue.
4. **Decide** per file: copy, or skip because the destination already has a
   file with the same SHA-1.
5. **Transfer**: download to a temp file, verify the SHA-1, upload, delete the
   temp file. Up to `--concurrency` files at a time.

With `--dry-run` the run stops after step 4 and prints the plan.

## Output

Progress, errors and the summary go to **stderr**. Only the `--dry-run` plan
goes to **stdout**, so it can be piped to a file.

```text
COPIED  com/example/lib-a/1.0.0/lib-a-1.0.0.jar (2.1 MiB, 1s)
SKIPPED com/example/lib-a/1.0.0/lib-a-1.0.0.pom
FAILED  com/example/lib-a/1.0.0/lib-a-1.0.0-sources.jar: HTTP 404 Not Found from https://...
FAILED  com.example:missing:1.0. component com.example:missing:1.0 in repository "maven-public": not found
copied: 5 (2.2 MiB), skipped: 1, failed: 2, duration: 2s
```

| Line | Meaning |
|---|---|
| `COPIED path (size, time)` | Uploaded. `time` is the upload, not the download. |
| `SKIPPED path` | The destination already has this file with the same checksum. |
| `FAILED path: error` | A file could not be transferred. |
| `FAILED gav: error` | A GAV could not be resolved on the source. |
| `copied: N (size), skipped: N, failed: N, duration: T` | Summary. Always printed, also with `--quiet`. |

With `--quiet` the `COPIED` and `SKIPPED` lines are left out; `FAILED` and
the summary stay.

`--dry-run` prints to stdout:

```text
WOULD COPY maven-releases/com/example/lib-a/1.0.0/lib-a-1.0.0.jar (2.1 MiB)
WOULD SKIP maven-releases/com/example/lib-a/1.0.0/lib-a-1.0.0.pom
WOULD SKIP maven-releases/com/example/lib-a/1.0.0/lib-a-1.0.0.jar.md5 (not on source)
would copy: 1
would skip: 2
```

A checksum that the source does not have is marked `(not on source)`: the
real run would not try to copy it.

`--verbose` adds a line per HTTP request and response to stderr:

```text
time=... level=DEBUG msg="nexus request" method=GET url=https://...
time=... level=DEBUG msg="nexus response" method=GET url=https://... status=200
```

## Skipping and overwriting

A file on the destination is skipped when its SHA-1 equals the source
checksum, or when either side has no checksum to compare. It is copied when
the checksums differ. `--overwrite` copies everything regardless.

Consequences:

- Re-running a command is cheap: everything is skipped.
- A truncated or corrupted file on the destination is detected and replaced.
- On Nexus the destination checksum is read from the `.sha1` next to the file
  when there is one.
- In a local directory the checksum of an existing file is always computed.

A file whose download does not match its expected SHA-1 is never uploaded:
the download is retried, and the file is reported as `FAILED`
(`sha1 mismatch: got ..., want ...`) if the mismatch stays.

## Retries, timeouts, interruption

- Each download and upload is retried up to `--retries` times (default `3`)
  on network errors, timeouts, HTTP 408, 429 and 5xx, and on a checksum
  mismatch. `404`, `401` and `403` are not retried.
- Errors of the local disk are not retried either: a directory that cannot
  be written, a full temp directory, a file in the way of a directory. They
  are reported at once.
- The delay starts at 1 second and doubles up to 30 seconds, with ±20% jitter.
  A `Retry-After` header larger than the delay is honoured.
- `--timeout` (default `30m`) bounds one download or upload attempt.
- `Ctrl-C` (or `SIGTERM`) stops the run and exits with `130`. The temp
  files of the downloads in progress are removed; uploads already finished
  stay in place. The upload that was in progress is cut
  short: in a local directory nothing half-written is left behind; on Nexus
  the next run copies the file again if its checksum differs.
- An upload rejected as unauthorized (`401`/`403`) stops the whole run:
  the remaining files are not attempted.

## Disk usage

Every file in flight exists on disk in `--temp-dir` (default: the system temp
directory) between download and upload. The peak is up to
`--concurrency` largest files at once. Lower `--concurrency` or raise the temp
directory's space for large artifacts.

## Exit codes

| Code | Meaning |
|---|---|
| `0` | Success: every file was copied or skipped. |
| `1` | Some file or GAV failed; the others were processed. |
| `2` | Configuration or input error, or the destination preflight failed: repository missing, not hosted, wrong version policy, no access. |
| `130` | Interrupted by the user. |

## Server requirements

- **Source**: any hosted, proxy or group Maven repository readable by the
  configured user.
- **Destination**: a *hosted* Maven repository with upload permission. On
  Nexus 3 the privilege is `nx-repository-view-maven2-<repo>-add`; on Nexus 2
  the repository must allow deployment. The version policy must fit the
  copied versions, and redeploy must be allowed unless every file is new.
- **HTTP only**: the tool talks to Nexus over its REST API and its content
  URLs. Nothing is installed on the servers.

API endpoints in use:

| | Nexus 3 | Nexus 2 |
|---|---|---|
| Detection | `GET /service/rest/v1/status` | `GET /service/local/status` |
| Preflight | `GET /service/rest/v1/repositories`, `GET /service/rest/v1/repositorySettings` | `GET /service/local/repositories` |
| Listing | `GET /service/rest/v1/search`, falling back to `GET /service/rest/v1/components` | content listing of the version directory |
| Content | `/repository/<repo>/<path>` | `/service/local/repositories/<repo>/content/<path>` |

If a reverse proxy rewrites or hides these paths, set `--source-api` and
`--dest-api` to `nexus2` or `nexus3` so detection is skipped, and check that
the content paths reach Nexus.

Two things about listing on Nexus 3:

- **The listing is filtered by the tool, not by the server.** Nexus 3.99
  answers `/components` with every component of the repository whatever
  coordinates are asked for. The tool reads `/search` when the server has it
  and keeps only the files of the asked `groupId`, `artifactId` and `version`.
  A GAV that is not there is reported as `not found`, never as the files of
  another artifact.
- **The builds of a snapshot are listed separately.** Nexus 3.99 gives every
  timestamped build its own version (`1.0-20261217.101500-7`) next to the base
  one (`1.0-SNAPSHOT`). Both are read; `maven-metadata.xml` names the current
  build, and the files of the other builds are left out as before.

### Proxy and group repositories

A *hosted* repository and a *group* are listed as they are. A *proxy*
repository (a mirror of Maven Central or of another Nexus) has nothing to
list for an artifact nobody has asked it for yet. When the listing comes
back empty, the tool requests the POM and the main artifact of the GAV from
the proxy once, which makes the proxy fetch and cache them, and lists again.
Nexus indexes a component a moment after a file arrives, so the listing is
polled for up to five seconds before the GAV is called missing. The same
covers a component that was uploaded a second ago, by this tool or by
anything else.
What a proxy then holds, and what gets copied:

- the POM and the main artifact, always;
- checksum files, classifier variants (`-sources`, `-javadoc`) and other
  files only if someone requested them from that proxy before.

Classifier variants are not requested by the tool: it does not know which
ones exist upstream.

## Troubleshooting

| Message | Cause and fix |
|---|---|
| `server "name" not found in config, available servers: ...` | `--source` or `--dest` names a server that is not in the config file. |
| `source.url: required parameter` | The URL is in neither flag, variable nor config. |
| `source and dest point to the same repository (...): copying is a no-op` | Change one of the two. |
| `repository "X" not found on destination` | The destination repository is misspelled or hidden from the user. |
| `no access to repository "X" on destination (check credentials)` | `401`/`403` on the destination: wrong credentials or missing privilege. |
| `repository "X" on destination is "proxy", only hosted repositories accept uploads` | Uploads go to hosted repositories only. |
| `repository "X" does not accept SNAPSHOT versions (version policy RELEASE)` | Pass `--dest-snapshot-repository`, or use a `MIXED` repository. |
| `component g:a:v in repository "R": not found` | No such version in the source repository, or the user cannot read it. |
| `HTTP 407 ...` / `unexpected response from ...: not valid JSON` | A proxy or a login page answers instead of Nexus. Check the base URL and set the API explicitly. |
| `cannot detect Nexus version at ...: /service/rest/v1/status answered HTTP 429, ...` | Nexus throttles the account after several requests with a wrong password (`Too many authentication attempts`). Wait a minute, fix the credentials, run again. The message names what each detection URL answered. |
| `HTTP 403 ...` on every upload to a fresh Nexus | The Community Edition requires the EULA to be accepted (wizard at the UI or `POST /service/rest/v1/system/eula`), and the `admin` account must have its password changed from the generated one. |
| `sha1 mismatch: got ..., want ...` | The source served a file that differs from its checksum, or the download was cut. Run again with `--overwrite`; check the network if it stays. |
| `destination authorization failed for ...: check deploy permissions` | The uploads are rejected as unauthorized; the run was stopped. |
| `cannot write temp file: ... no space left on device` | Free the temp directory or point `--temp-dir` elsewhere. Not retried: every file fails at once. |
| `local repository: create directory: ... permission denied` | The directory side is not writable by the user running the tool. Not retried. |
| `context deadline exceeded` | One download or upload took longer than `--timeout`. Raise it for large files on a slow link. |
| `no GAVs given: pass groupId:artifactId:version arguments or use --file PATH` | Give at least one GAV. |

`--verbose` shows every request with its URL and status, which settles most
questions about proxies and permissions.
