# Local repositories

Either side of a copy can be a directory in the Maven repository layout
instead of a Nexus server: `~/.m2/repository` of a developer machine, a
directory synced to an air-gapped network, a plain backup.

```bash
# ~/.m2 to Nexus
nexus-copy-cli --source-url file://~/.m2/repository \
  --dest-url https://nexus-b.example.com --dest-repository maven-releases \
  com.example:lib-a:1.0.0

# Nexus to a directory
nexus-copy-cli --source prod-src --dest-url file:///opt/offline-repo \
  --file artifacts.txt

# directory to directory
nexus-copy-cli --source-url file://~/.m2/repository \
  --dest-url file:///mnt/usb/repo com.example:lib-a:1.0.0
```

Everything else is the same: the same GAVs, the same SNAPSHOT handling, the
same `--dry-run`, `--overwrite`, retries and output.

## The URL is the repository root

A `file://` URL points at the directory that plays the role of the repository:
the one that directly contains the group directories.

```text
/opt/offline-repo                     <- file:///opt/offline-repo
└── com/
    └── example/
        └── lib-a/
            └── 1.0.0/
                ├── lib-a-1.0.0.jar
                ├── lib-a-1.0.0.jar.sha1
                └── lib-a-1.0.0.pom
```

Because of that, a directory has no repository name: setting `repository` is
an error. Credentials and `api` are ignored for a directory, since they often
reach it through the environment set up for the Nexus side (`NEXUS_COPY_*`).

```text
error: dest.repository: must not be set for a local directory, the URL is the repository root (got "maven-releases")
```

`--dest-snapshot-repository` is rejected too: a directory has a single tree,
snapshots go next to releases.

```text
error: dest.snapshot_repository: a local directory has a single root, snapshots are stored next to releases
```

So with the credentials of the Nexus side exported, both directions work
without touching the environment:

```bash
export NEXUS_COPY_SOURCE_PASSWORD=... NEXUS_COPY_DEST_PASSWORD=...
nexus-copy-cli --source prod-src --dest-url file:///opt/offline-repo --file artifacts.txt
```

## Path syntax

| Written as | Resolves to |
|---|---|
| `file:///opt/repo` | `/opt/repo` |
| `file://~/.m2/repository` | `$HOME/.m2/repository` |
| `file:///opt/~backup` | error: only a `~` directly after `file://` is expanded |
| `file://localhost/opt/repo` | `/opt/repo` (`localhost` is the one allowed host) |
| `file://elsewhere/repo` | error: `file URL must not have a host` |

`~` is expanded with the home directory of the user running the tool. Any
other `~` in the path is an error (`cannot expand ~`), as is a `~` that could
not be expanded because `HOME` is unset.

The same spellings work in the config file and in `NEXUS_COPY_SOURCE_URL` /
`NEXUS_COPY_DEST_URL`:

```yaml
servers:
  cache:
    url: file://~/.m2/repository
```

## What is read from a directory

The version directory is listed as is, with these exclusions:

| Excluded | Why |
|---|---|
| `*.lastUpdated` | Marker of a failed download left by Maven. |
| `*.part`, `*.part.lock` | Interrupted download. |
| `resolver-status.properties` | Maven bookkeeping. |
| `maven-metadata-<id>.xml`, `maven-metadata-<id>.xml.sha1`, ... | Metadata of the remote repository the artifact came from; meaningless elsewhere. |

`maven-metadata.xml` of a SNAPSHOT version is read to select the current
build, exactly as on Nexus. If it is missing, the latest timestamp found in
the file names is used.

A version directory that does not exist, or has no files left after the
exclusions, is reported as not found, like a missing component on Nexus:

```text
FAILED  com.example:lib-a:2.0.0: version directory of com.example:lib-a:2.0.0 not found in local repository /home/me/.m2/repository: not found
```

Checksums: when a file has a `.sha1` next to it, it is copied like any other
file and its value is the expected checksum. Without it, the source file is
uploaded unverified, and on the destination an existing file is skipped
whatever its content (see [Usage: skipping](usage.md#skipping-and-overwriting)).

## What is written to a directory

- Files are written under the same path as on the source.
- Each file is written to a temporary name in the target directory and then
  renamed. An interrupted run leaves no half-written artifact behind.
- New directories are created with mode `0755`, files with `0644`.
- The destination must be writable by the user running the tool. In Docker
  that is UID 65532, see [Installation](installation.md#local-repository).
- Nothing is ever deleted: older timestamped snapshot builds already in the
  directory are left alone.

## Checks

| Situation | Result |
|---|---|
| Source and destination are the same directory, whatever spelling | error, exit `2`: `source and dest are the same directory` |
| The directory does not exist (source) | each GAV fails with `not found` |
| The directory does not exist (destination) | it is created on the first upload |
| No permission to read | `FAILED ...: permission denied`, exit `1` |
| No permission to write | `FAILED ...: local repository: create ... permission denied`, exit `1` |
| A path tries to escape the directory | impossible: paths are resolved inside the root |

## When not to use a directory

- The directory is not in the Maven layout (a flat folder of jars): give it
  the layout first, or copy files by hand.
- You need a Nexus-specific step such as rebuild of the metadata or a
  routing rule: upload to Nexus instead.
- The directory is on a network share: works, but every checksum of an
  existing file is computed by reading it, which is slow over the network.
