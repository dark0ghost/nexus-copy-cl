# CI/CD and releases

The repository ships two GitHub Actions workflows. Both use only the
built-in `GITHUB_TOKEN`.

| Workflow | File | Runs on | Does |
|---|---|---|---|
| CI | `.github/workflows/ci.yml` | every pull request, every push to `main` | tests and a dry build of the image |
| Release | `.github/workflows/release.yml` | every tag `v*` | builds and publishes binaries, the image and the GitHub Release |

## CI

Two jobs run in parallel:

**`test`**

```bash
go vet ./...
go test -race ./...
CGO_ENABLED=0 go build -trimpath ./cmd
```

**`docker`**: `docker buildx` builds `Dockerfile` for `linux/amd64`,
`linux/arm64` and `linux/arm/v7` without pushing. The build cache is stored in
the GitHub Actions cache. The job checks that the image builds for every
platform; the tests run in `test`.

To make them required, add `test` and `docker` as required status checks in
*Settings → Branches → Branch protection rules*. That setting lives in the
repository, not in the workflow files.

## Release

```bash
git checkout main
git pull
git tag v1.2.3
git push origin v1.2.3
```

Pushing a tag starts three jobs:

**`binaries`** builds statically linked binaries with
`CGO_ENABLED=0 -trimpath -ldflags "-s -w"`:

| `GOOS`/`GOARCH` | Archive |
|---|---|
| `linux/amd64` | `nexus-copy-cli_linux_amd64.zip` |
| `linux/arm64` | `nexus-copy-cli_linux_arm64.zip` |
| `darwin/amd64` | `nexus-copy-cli_darwin_amd64.zip` |
| `darwin/arm64` | `nexus-copy-cli_darwin_arm64.zip` |
| `windows/amd64` | `nexus-copy-cli_windows_amd64.zip` |

**`docker`** builds and pushes the image to GitHub Container Registry:

```text
ghcr.io/<owner>/<repository>:1.2.3
ghcr.io/<owner>/<repository>:1.2
ghcr.io/<owner>/<repository>:latest
```

for `linux/amd64`, `linux/arm64` and `linux/arm/v7`.

**`release`** publishes a GitHub Release with the five archives,
`checksums.txt` (SHA-256 of each) and auto-generated release notes.

### What the tag must look like

The tag must be a semantic version: `v1.2.3`, or `v1.2.3-rc.1` for a
pre-release. A tag of any other shape (`v1.2`, `v-next`, `v1.2.3+build`)
fails the `tag` job before anything is built.

The tag is the version, verbatim: `nexus-copy-cli --version` prints
`nexus-copy-cli version v1.2.3`. It also gives the image tags:

| Tag | Image tags | GitHub Release |
|---|---|---|
| `v1.2.3` | `1.2.3`, `1.2`, `latest` | normal |
| `v1.2.3-rc.1` | `1.2.3-rc.1` | marked as a pre-release; `latest` and `1.2` are not moved |

So `latest` always means the latest stable release, and a pre-release cannot
overwrite it.

### First release

1. Push the tag. The workflows need no secrets.
2. Open the package page `https://github.com/users/<owner>/packages/container/nexus-copy-cli/settings`
   (or the organization's). A package of a private repository starts private:
   change its visibility or grant access to the users and machines that pull.

### Consuming in a pipeline

```yaml
# GitHub Actions: use the published image
- name: Copy artifacts
  run: |
    docker run --rm ghcr.io/<owner>/<repository>:1.2 \
      -v ${{ github.workspace }}/config:/config/nexus-copy-cli:ro \
      --source prod-src --dest backup --file artifacts.txt
```

Pin an exact version (`1.2.3`) or the image digest in pipelines rather than
`latest`.

Inside a private network without access to `ghcr.io`, download an archive in
one job and reuse the binary, or mirror the image to your own registry.

### Failures

| Symptom | Cause |
|---|---|
| `tag` job fails: `tag ... is not a semantic version` | The tag is not `vMAJOR.MINOR.PATCH`. Delete it and push a correct one. |
| Release job waits | `release` starts only after `binaries` succeeded; it does not wait for `docker`. |
| Binary has version `dev` | Built outside the workflow without `-ldflags "-X main.version=..."`. |
| `ghcr.io/<owner>/<repository>` is not the name you expected | The image name is the GitHub repository name. A fork publishes under the fork's name. |

## Building outside GitHub Actions

Everything the workflows do can be done locally:

```bash
# all platforms
for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64; do
  CGO_ENABLED=0 GOOS=${t%/*} GOARCH=${t#*/} go build -trimpath \
    -ldflags "-s -w -X main.version=v1.2.3" -o dist/nexus-copy-cli_${t%/*}_${t#*/}/ ./cmd
done

# multi-platform image
docker buildx build --platform linux/amd64,linux/arm64,linux/arm/v7 \
  --build-arg VERSION=v1.2.3 -t nexus-copy-cli:1.2.3 --push .
```
