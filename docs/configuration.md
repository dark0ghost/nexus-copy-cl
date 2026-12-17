# Configuration

Three sources define the source and the destination. A value given in a
higher-priority source wins per field:

1. Command-line flags, for example `--source-url`.
2. Environment variables, for example `NEXUS_COPY_SOURCE_URL`.
3. A named server from the YAML config file, selected with `--source NAME` or
   `--dest NAME`.

The sources can be mixed: a named server supplies the URL and credentials,
and a flag redirects just the repository.

```bash
nexus-copy-cli --source prod-src --dest backup \
  --dest-repository maven-releases-test com.example:lib-a:1.0.0
```

## Config file

The file is looked up in this order:

1. `--config PATH`
2. `NEXUS_COPY_CONFIG`
3. `~/.config/nexus-copy-cli/config.yaml` (the user config directory)

If none of the three is given, or the default file does not exist, the config
is empty, which is not an error: everything can come from flags and
environment variables. A file that is given explicitly but missing is an
error.

Example:

```yaml
servers:
  prod-src:
    url: https://nexus-a.example.com
    repository: maven-public
    api: auto                    # auto | nexus2 | nexus3
    username: reader
    password: secret
  backup:
    url: https://nexus-b.example.com
    repository: maven-releases
    snapshot_repository: maven-snapshots
    api: nexus3
    username: deployer
    password: secret
concurrency: 8
```

### Server fields

| Field | Required | Meaning |
|---|---|---|
| `url` | yes | Base URL of the server (`https://host`), or a `file://` directory. No `/repository/<name>` suffix, no query or fragment. |
| `repository` | yes for a server | Maven repository name. Must be empty for a `file://` directory. |
| `snapshot_repository` | no, destination only | Repository that receives `-SNAPSHOT` versions. When empty, snapshots go to `repository`. Must be empty for a `file://` directory. |
| `api` | no | `auto` (default), `nexus2` or `nexus3`. Ignored for a `file://` directory. |
| `username`, `password` | no | Basic auth credentials. `password` without `username` is an error. Ignored for a `file://` directory. |

### Top-level fields

| Field | Default | Meaning |
|---|---|---|
| `concurrency` | 8 | Parallel file transfers. Must be `>= 1`. |

### Security notes

- The file is plain YAML: there is no variable or environment interpolation in
  it. `${VAR}` in a value stays a literal.
- The config file holds passwords in clear text unless you keep them out.
  Leave `password` unset in the file and export `NEXUS_COPY_*_PASSWORD`
  instead, or restrict the file: `chmod 600 ~/.config/nexus-copy-cli/config.yaml`.
- `--source-password` and `--dest-password` on the command line are visible
  in the process list and in the shell history. Prefer the config file or the
  environment variables.

## Flags

```text
nexus-copy-cli [flags] groupId:artifactId:version...
```

| Flag | Default | Description |
|---|---|---|
| `--config PATH` | auto | Path to the YAML config file. |
| `--source NAME`, `--dest NAME` | | Named servers from the config file. |
| `--source-url`, `--dest-url` | | Base URL, or `file:///path/to/directory`. `~` is expanded (`file://~/.m2/repository`). |
| `--source-repository`, `--dest-repository` | | Repository name. |
| `--dest-snapshot-repository` | | Repository for `-SNAPSHOT` versions. |
| `--source-api`, `--dest-api` | `auto` | `auto`, `nexus2` or `nexus3`. |
| `--source-username`, `--source-password` | | Source credentials. |
| `--dest-username`, `--dest-password` | | Destination credentials. |
| `--file PATH` | | File with a GAV list, one per line. `#` starts a comment, blank lines are ignored. GAVs from the file and from the arguments are merged. |
| `--concurrency N` | 8 | Parallel file transfers. |
| `--overwrite` | off | Copy files that already exist on the destination with the same checksum. |
| `--dry-run` | off | Print the plan, transfer nothing. |
| `--retries N` | 3 | Retries per download or upload on network errors, timeouts, 5xx, 408, 429 and checksum mismatches. |
| `--timeout DURATION` | `30m` | Timeout for one download or one upload. |
| `--temp-dir PATH` | system temp | Directory for the files being transferred. |
| `--quiet` | off | Only errors and the summary. |
| `--verbose` | off | Debug log to stderr: every HTTP request and response with its status. |
| `--help`, `-h` | | Help. |
| `--version`, `-v` | | Version. |

`--help` lists the same flags as the running binary sees them; it is the
source of truth if this table and the binary disagree.

## Environment variables

| Variable | Replaces |
|---|---|
| `NEXUS_COPY_CONFIG` | `--config` |
| `NEXUS_COPY_SOURCE_URL` | `--source-url` |
| `NEXUS_COPY_SOURCE_REPOSITORY` | `--source-repository` |
| `NEXUS_COPY_SOURCE_API` | `--source-api` |
| `NEXUS_COPY_SOURCE_USERNAME` | `--source-username` |
| `NEXUS_COPY_SOURCE_PASSWORD` | `--source-password` |
| `NEXUS_COPY_DEST_URL` | `--dest-url` |
| `NEXUS_COPY_DEST_REPOSITORY` | `--dest-repository` |
| `NEXUS_COPY_DEST_SNAPSHOT_REPOSITORY` | `--dest-snapshot-repository` |
| `NEXUS_COPY_DEST_API` | `--dest-api` |
| `NEXUS_COPY_DEST_USERNAME` | `--dest-username` |
| `NEXUS_COPY_DEST_PASSWORD` | `--dest-password` |
| `NEXUS_COPY_CONCURRENCY` | `--concurrency` |

An empty variable counts as unset.

## Validation

The configuration is checked before anything is transferred. A violation
exits with code `2` and a message that names the field:

| Rule | Message fragment |
|---|---|
| `url` missing | `source.url: required parameter` |
| Scheme is not `http`, `https` or `file` | `source.url: scheme must be http or https` |
| `repository` missing for a server | `source.repository: required parameter` |
| `api` is not `auto`, `nexus2`, `nexus3` | `source.api: allowed values are` |
| `password` without `username` | `source.password: set without source.username` |
| Source and destination are the same repository | `source and dest point to the same repository` |
| `concurrency` below 1 | `concurrency: must be >= 1` |

Rules specific to `file://` sides are in
[Local repositories](local-repositories.md).
