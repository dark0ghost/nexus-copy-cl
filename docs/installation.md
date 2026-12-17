# Installation

## Download a binary

Every [release](../../../releases) publishes zip archives for:

| Platform | Archive |
|---|---|
| Linux amd64 | `nexus-copy-cli_linux_amd64.zip` |
| Linux arm64 | `nexus-copy-cli_linux_arm64.zip` |
| macOS Intel | `nexus-copy-cli_darwin_amd64.zip` |
| macOS Apple Silicon | `nexus-copy-cli_darwin_arm64.zip` |
| Windows amd64 | `nexus-copy-cli_windows_amd64.zip` |

The binaries are statically linked and depend on nothing on the host. Each
archive holds the binary and `README.md`. `checksums.txt` next to them has
the SHA-256 of every archive:

```bash
unzip nexus-copy-cli_linux_amd64.zip -d /usr/local/bin
sha256sum --ignore-missing -c checksums.txt
nexus-copy-cli --version
```

## Build from source

Requires Go 1.27 or newer.

```bash
git clone https://github.com/<owner>/<repository>.git
cd nexus-copy-cli
go build -o nexus-copy-cli ./cmd
```

The version is embedded at build time; without it `--version` prints `dev`:

```bash
go build -trimpath -ldflags "-X main.version=v1.2.3" -o nexus-copy-cli ./cmd
```

`CGO_ENABLED=0` gives a fully static binary. Cross-compiling works out of the
box, for example:

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o nexus-copy-cli ./cmd
```

## Docker

The image is published to GitHub Container Registry on every release. Its
name is taken from the GitHub repository (`<owner>/<repository>`), so a fork
publishes under its own name:

```
ghcr.io/<owner>/<repository>:<tag>
```

| Tag | Meaning |
|---|---|
| `1.2.3` | that version |
| `1.2` | the latest `1.2.x` |
| `latest` | the latest stable release. A pre-release (`1.2.3-rc.1`) gets its own tag and leaves `latest` alone. |

Platforms: `linux/amd64`, `linux/arm64`, `linux/arm/v7`. The image is based on
Distroless: it has no shell and no package manager, and runs as the
non-root user `nonroot` (UID 65532).

```bash
docker run --rm ghcr.io/<owner>/<repository>:latest --help
```

The binary is the entrypoint, so arguments are the CLI arguments.

### Config file

The default config path inside the container is
`/config/nexus-copy-cli/config.yaml`. Mount your config directory there:

```bash
docker run --rm ghcr.io/<owner>/<repository>:latest \
  -v ~/.config/nexus-copy-cli:/config/nexus-copy-cli:ro \
  --source prod-src --dest backup com.example:lib-a:1.0.0
```

Or point `NEXUS_COPY_CONFIG` at any mounted file.

### Local repository

Bind-mount the directory and use its path in the container:

```bash
docker run --rm ghcr.io/<owner>/<repository>:latest \
  -v ~/.m2:/m2:ro \
  --source-url file:///m2/repository \
  --dest-url https://nexus-b.example.com --dest-repository maven-releases \
  com.example:lib-a:1.0.0
```

When the directory is the **destination**, it must be writable by UID 65532.
A host directory owned by your own user is not:

```bash
mkdir -p /opt/offline-repo
sudo chown 65532:65532 /opt/offline-repo
```

Alternatively run the container with your own UID: with Docker
`--user "$(id -u):$(id -g)"`, with podman `--userns=keep-id` (a plain
`--user` does not map to your host user there).

A Nexus that listens on `127.0.0.1` of the host is not reachable from a
container through `host.containers.internal`: give the container the host
network (`--network=host`) and use `http://127.0.0.1:8081`, or make Nexus
listen on another interface.

### Temp directory

Files are downloaded to a temp directory before upload, several at once (see
[Disk usage](usage.md#disk-usage)). The image's writable layer holds `/tmp`;
to keep it small, give the container a tmpfs and point `--temp-dir` at it.
A tmpfs lives in memory, size it for `--concurrency` largest files:

```bash
docker run --rm ghcr.io/<owner>/<repository>:latest \
  --tmpfs /work:size=4g,mode=1777 --temp-dir /work ...
```

Build the image locally:

```bash
docker build -t nexus-copy-cli:local \
  --build-arg VERSION=v1.2.3 .
```

## Shell completion

Completion suggests flag names. It completes no flag values and no GAVs.

| Shell | This session | Every session |
|---|---|---|
| bash | `source <(nexus-copy-cli completion bash)` | `nexus-copy-cli completion bash > /etc/bash_completion.d/nexus-copy-cli` |
| zsh | `source <(nexus-copy-cli completion zsh)` then `compdef _nexus_copy_cli nexus-copy-cli` | `nexus-copy-cli completion zsh > "${fpath[1]}/_nexus-copy-cli"`, then a new shell |
| fish | `nexus-copy-cli completion fish \| source` | `nexus-copy-cli completion fish > ~/.config/fish/completions/nexus-copy-cli.fish` |
| PowerShell | `nexus-copy-cli completion powershell \| Out-String \| Invoke-Expression` | `nexus-copy-cli completion powershell >> $PROFILE` |

```text
$ nexus-copy-cli completion
...
Available Commands:
  bash        Generate the autocompletion script for bash
  fish        Generate the autocompletion script for fish
  powershell  Generate the autocompletion script for powershell
  zsh         Generate the autocompletion script for zsh
```

`nexus-copy-cli completion <shell> --help` shows the two commands for that
shell; `completion` with a shell it does not know is an error.

The generated scripts call `nexus-copy-cli completion __complete` on every
`Tab`, so the flag list is always that of the installed binary. The script
must be regenerated only when the binary is renamed. Of the scripts, only
the bash one was run for real; the others were not executed.
