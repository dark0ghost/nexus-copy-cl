# Nexus 3 test stand

A disposable Sonatype Nexus Repository Manager 3 for trying `nexus-copy-cli`
against a real server: `docker-compose.yml` in this directory.

```bash
docker compose -f deploy/nexus/docker-compose.yml up -d
```

Nexus listens on http://127.0.0.1:8081 and needs about five minutes the
first time. It is ready when this answers `200`:

```bash
curl -s -o /dev/null -w "%{http_code}\n" http://127.0.0.1:8081/service/rest/v1/status
```

Without a Docker daemon, the compose file works with podman through its
Docker-compatible socket:

```bash
systemctl --user start podman.socket
```

## First steps

A fresh Nexus (Community Edition, 3.99) refuses every upload until two things
are done: the generated `admin` password is replaced, and the EULA is
accepted. The script does both through the REST API and creates the two
repositories below; it needs `python3`:

```bash
deploy/nexus/setup.sh          # ends with the new admin password: save it
```

By hand, the same is:

```bash
H=http://127.0.0.1:8081
ORIG=$(docker compose -f deploy/nexus/docker-compose.yml exec -T nexus cat /nexus-data/admin.password)
NEW=$(head -c 18 /dev/urandom | base64 | tr -d '/+=' | head -c 24)

# 1. replace the password
curl -s -o /dev/null -w "%{http_code}\n" -u "admin:$ORIG" -X PUT -H 'Content-Type: text/plain' \
  "$H/service/rest/v1/security/users/admin/change-password" --data-binary "$NEW"   # 204

# 2. accept the EULA: the disclaimer has to be sent back
curl -s -u "admin:$NEW" "$H/service/rest/v1/system/eula" > /tmp/eula-get.json
python3 -c "import json; d=json.load(open('/tmp/eula-get.json')); json.dump({'accepted': True, 'disclaimer': d['disclaimer']}, open('/tmp/eula.json', 'w'))"
curl -s -o /dev/null -w "%{http_code}\n" -u "admin:$NEW" -X POST -H 'Content-Type: application/json' \
  "$H/service/rest/v1/system/eula" --data-binary @/tmp/eula.json                    # 204
```

Until then every upload answers `403 You must accept the End User License
Agreement (EULA) ...`, and while the account is in the `changepassword` state
write requests fail. Or do both in the UI at http://localhost:8081.

A wrong password is counted: after a few of them Nexus answers
`429 Too many authentication attempts` for about a minute, for the whole
account, with the right password too.

## Repositories

A fresh Nexus has `maven-releases` and `maven-snapshots` (hosted),
`maven-central` (proxy) and `maven-public` (group). `maven-releases` allows
each artifact to be deployed once only, which makes a repeated test copy fail
with `400`; `setup.sh` creates `copy-test` (RELEASE) and `copy-snap`
(SNAPSHOT), both allowing redeploying.

Nexus shows a component in its listings about two seconds after the upload.
The tool waits for that when it reads a component it cannot find and whose
POM is there; with other clients, list again a moment later.


## Try the tool

```bash
export NEXUS_COPY_SOURCE_USERNAME=admin NEXUS_COPY_SOURCE_PASSWORD="$NEW"
export NEXUS_COPY_DEST_USERNAME=admin   NEXUS_COPY_DEST_PASSWORD="$NEW"
N=path/to/nexus-copy-cli; H=http://127.0.0.1:8081; D=$(mktemp -d)

# from the Maven Central proxy to a local directory
$N --source-url $H --source-repository maven-central --dest-url file://$D/central org.slf4j:slf4j-api:2.0.13

# from the local directory to Nexus, and back
$N --source-url file://$D/central --dest-url $H --dest-repository copy-test org.slf4j:slf4j-api:2.0.13
$N --source-url $H --source-repository copy-test --dest-url file://$D/back org.slf4j:slf4j-api:2.0.13

# the same again: everything is skipped
$N --source-url $H --source-repository copy-test --dest-url file://$D/back org.slf4j:slf4j-api:2.0.13
```

### Failures on purpose

`faultproxy.go` is a reverse proxy in front of the stand that breaks
responses on purpose. It was used to check retries, timeouts and aborts
against the real server:

```bash
go build -o /tmp/faultproxy deploy/nexus/faultproxy.go
/tmp/faultproxy :8089 http://127.0.0.1:8081 503:12 &      # the first 12 file requests answer 503
$N --source-url http://127.0.0.1:8089 --source-repository maven-releases --dest-url file://$D/x \
   com.example:real-lib:1.0.0                              # copied after the retries
```

| Mode | What it does |
|---|---|
| `503:N` | the first N file requests answer `503` |
| `drop:N` | the first N downloads are cut after 1 KiB |
| `corrupt:N` | the first N downloads of a `.jar` get one byte flipped |
| `retryafter:N` | the first N file requests answer `429` with `Retry-After: 2` |
| `slowupload:4s` | uploads are answered after 4 seconds |
| `unauth` | uploads answer `401` |
| `hang` | file requests never answer |

### The tool in a container, against the stand

The stand listens on `127.0.0.1` of the host. A container reaches it with the
host network; and the image runs as UID 65532, so a bind-mounted destination
has to be writable by that user (see `docs/installation.md`):

```bash
podman run --rm --network=host --userns=keep-id \
  -v ~/.config/nexus-copy-cli:/config/nexus-copy-cli:ro -v $D:/out \
  ghcr.io/<owner>/<repository>:latest --source-url $H --source-repository copy-test \
  --dest-url file:///out org.slf4j:slf4j-api:2.0.13
```

`--userns=keep-id` is the podman spelling of "run as my user"; with Docker it
is `--user "$(id -u):$(id -g)"`.

Upload a file by hand when a test needs a fixed artifact (Nexus 3 generates
no checksum files for an upload, so send them too if the test needs them):

```bash
curl -u "admin:$NEW" -T some.jar "$H/repository/maven-releases/com/example/lib/1.0.0/lib-1.0.0.jar"   # 201
```

## Stop and remove

```bash
docker compose -f deploy/nexus/docker-compose.yml down            # keep the data volume
docker compose -f deploy/nexus/docker-compose.yml down -v         # remove the data too
```

The stand binds to `127.0.0.1` only and runs as it ships, with its default
settings: it is not meant to be exposed or shared.
