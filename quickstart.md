# Quickstart

`nexus-copy-cli` copies Maven artifacts by `groupId:artifactId:version` (GAV)
between two Nexus Repository Manager servers, or between a server and a local
directory such as `~/.m2/repository`.

This page takes you from a clean machine to the first copied artifact in
about five minutes. The reference for every option is in [docs/](docs/README.md).

## 1. Install

Pick one:

- **Binary**: download the archive for your platform from
  [Releases](../../releases) (Linux amd64/arm64, macOS, Windows), unpack it and
  put `nexus-copy-cli` on `PATH`. Check `SHA256SUMS`-style `checksums.txt`
  next to the archives.
- **From source** (Go 1.27+):

  ```bash
  go build -o nexus-copy-cli ./cmd
  ```

- **Docker**:

  ```bash
  docker run --rm ghcr.io/dark0ghost/nexus-copy-cli:latest --version
  ```

Check it:

```bash
nexus-copy-cli --version
```

Optional, completes flag names with `Tab`:

```bash
source <(nexus-copy-cli completion bash)
```

## 2. Copy one artifact

You need a source repository you can read and a destination *hosted* Maven
repository you can upload to.

```bash
nexus-copy-cli \
  --source-url https://nexus-a.example.com --source-repository maven-public \
  --dest-url https://nexus-b.example.com --dest-repository maven-releases \
  --dest-username deployer --dest-password "$DEPLOYER_PASSWORD" \
  com.example:lib-a:1.0.0
```

```text
COPIED  com/example/lib-a/1.0.0/lib-a-1.0.0.jar (2.1 MiB, 1s)
COPIED  com/example/lib-a/1.0.0/lib-a-1.0.0.pom (3 KiB, 0s)
...
copied: 6 (2.2 MiB), skipped: 0, failed: 0, duration: 2s
```

That is the whole tool: a source, a destination, and one or more GAVs. Every
file of the version directory goes with its checksums. The Nexus version (2 or
3) is detected on both sides. Run the same command again and the files are
`SKIPPED`.

## 3. Save the servers, stop typing URLs

Create `~/.config/nexus-copy-cli/config.yaml`:

```yaml
servers:
  prod-src:
    url: https://nexus-a.example.com
    repository: maven-public
    username: reader
    password: secret
  backup:
    url: https://nexus-b.example.com
    repository: maven-releases
    snapshot_repository: maven-snapshots
    username: deployer
    password: secret
```

```bash
nexus-copy-cli --source prod-src --dest backup com.example:lib-a:1.0.0
```

To keep a password out of the file, leave `password` unset and export it
instead; environment variables override the config:

```bash
export NEXUS_COPY_SOURCE_PASSWORD=...   # fills in prod-src
export NEXUS_COPY_DEST_PASSWORD=...
nexus-copy-cli --source prod-src --dest backup com.example:lib-a:1.0.0
```

## 4. Look before you copy

```bash
nexus-copy-cli --source prod-src --dest backup --dry-run \
  --file artifacts.txt
```

`artifacts.txt` has one GAV per line, `#` starts a comment:

```text
# week 42
com.example:lib-a:1.0.0
com.example:lib-a:1.0-SNAPSHOT
com.example:lib-b:2.3.4
```

`--dry-run` prints the plan and transfers nothing:

```text
WOULD COPY maven-releases/com/example/lib-a/1.0.0/lib-a-1.0.0.jar (2.1 MiB)
WOULD SKIP maven-releases/com/example/lib-a/1.0.0/lib-a-1.0.0.pom
would copy: 5
would skip: 1
```

Drop `--dry-run` to copy. The exit code is `0` when everything succeeded,
`1` when some file or GAV failed, `2` for a configuration or permission error,
so the command fits in a script as is.

## 5. A local directory instead of a server

Either side can be a directory in the Maven repository layout, given as a
`file://` URL. No repository name, credentials or API version are needed.

```bash
# from your Maven cache to Nexus
nexus-copy-cli --source-url file://~/.m2/repository --dest backup \
  com.example:lib-a:1.0.0

# from Nexus to a directory, for an offline machine or a backup
nexus-copy-cli --source prod-src --dest-url file:///opt/offline-repo \
  --file artifacts.txt
```

## 6. In Docker

```bash
docker run --rm ghcr.io/<owner>/nexus-copy-cli:latest \
  -v ~/.config/nexus-copy-cli:/config/nexus-copy-cli:ro \
  --source prod-src --dest backup com.example:lib-a:1.0.0
```

For a local repository as a side, bind-mount it into the container:

```bash
docker run --rm ghcr.io/<owner>/nexus-copy-cli:latest \
  -v ~/.m2:/m2:ro \
  --source-url file:///m2/repository \
  --dest-url https://nexus-b.example.com --dest-repository maven-releases \
  com.example:lib-a:1.0.0
```

## Where to go next

- [Configuration reference](docs/configuration.md): every flag, environment
  variable and config field.
- [How copying works](docs/usage.md): what is copied, SNAPSHOT handling,
  retries, output and exit codes, troubleshooting.
- [Local repositories](docs/local-repositories.md): `file://` sides in detail.
- [Installation](docs/installation.md), [CI/CD and releases](docs/ci-cd.md),
  [Development](docs/development.md).
