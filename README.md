# nexus-copy-cli

`nexus-copy-cli` copies Maven artifacts by GAV coordinates
(`groupId:artifactId:version`) from one Sonatype Nexus Repository Manager 2 or
3 to another. Either side can also be a local directory such as
`~/.m2/repository`. It authenticates with basic auth per server, downloads in
parallel, verifies every file by SHA-1, skips files the destination already
has, and copies SNAPSHOT versions (only the latest timestamped build plus its
base-named copies and `maven-metadata.xml`).

## Quickstart

Install: download a binary from [Releases](../../releases), or build with
Go 1.27+:

```bash
go build -o nexus-copy-cli ./cmd
```

Copy one artifact:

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
copied: 6 (2.2 MiB), skipped: 0, failed: 0, duration: 2s
```

Save the servers once in `~/.config/nexus-copy-cli/config.yaml`:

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
# preview, then copy a list
nexus-copy-cli --source prod-src --dest backup --dry-run --file artifacts.txt
nexus-copy-cli --source prod-src --dest backup --file artifacts.txt

# a local directory instead of a server, on either side
nexus-copy-cli --source-url file://~/.m2/repository --dest backup com.example:lib-a:1.0.0
nexus-copy-cli --source prod-src --dest-url file:///opt/offline-repo --file artifacts.txt

# Docker
docker run --rm ghcr.io/<owner>/nexus-copy-cli:latest \
  -v ~/.config/nexus-copy-cli:/config/nexus-copy-cli:ro \
  --source prod-src --dest backup com.example:lib-a:1.0.0
```

The full walk-through is [quickstart.md](quickstart.md).

## Exit codes

| Code | Meaning |
|---|---|
| `0` | success: all files copied or skipped |
| `1` | some files or GAVs failed |
| `2` | configuration, input, or destination preflight/auth error |
| `130` | interrupted by the user (Ctrl-C) |

## Documentation

- [Quickstart](quickstart.md)
- [Installation](docs/installation.md): binaries, source build, Docker, shell completion
- [Configuration](docs/configuration.md): flags, environment variables, config file
- [Usage](docs/usage.md): what gets copied, SNAPSHOT handling, retries, output, troubleshooting
- [Local repositories](docs/local-repositories.md): `file://` sides
- [CI/CD and releases](docs/ci-cd.md): workflows, published artifacts, release process
- [Development](docs/development.md): layout, tests, benchmarks

## Development

```bash
go vet ./... && go test -race ./...   # no Nexus server needed
go test -run '^$' -bench . -benchtime=200x ./...
```

Details are in [docs/development.md](docs/development.md).
