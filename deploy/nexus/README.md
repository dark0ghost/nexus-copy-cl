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
accepted. Both can be done in the UI at http://localhost:8081, or with the
REST API:

```bash
H=http://127.0.0.1:8081
ORIG=$(docker compose -f deploy/nexus/docker-compose.yml exec -T nexus cat /nexus-data/admin.password)
NEW=$(head -c 18 /dev/urandom | base64 | tr -d '/+=' | head -c 24)   # keep it: it is not stored anywhere else

# 1. replace the password
curl -s -o /dev/null -w "%{http_code}\n" -u "admin:$ORIG" -X PUT -H 'Content-Type: text/plain' \
  "$H/service/rest/v1/security/users/admin/change-password" --data-binary "$NEW"     # 204

# 2. accept the EULA (the disclaimer text has to be sent back)
curl -s -u "admin:$NEW" "$H/service/rest/v1/system/eula" \
  | python3 -c "import sys,json; d=json.load(sys.stdin); json.dump({'accepted': True, 'disclaimer': d['disclaimer']}, open('/tmp/eula.json','w'))"
curl -s -o /dev/null -w "%{http_code}\n" -u "admin:$NEW" -X POST -H 'Content-Type: application/json' \
  "$H/service/rest/v1/system/eula" --data-binary @/tmp/eula.json                        # 204
```

Until then every upload answers `403 You must accept the End User License
Agreement (EULA) ...`, and other requests may fail while the account is
`changepassword`.

A wrong password is counted: after a few of them Nexus answers
`429 Too many authentication attempts` for about a minute, for the whole
account, with the right password too.

## Repositories

A fresh Nexus has `maven-releases` and `maven-snapshots` (hosted),
`maven-central` (proxy) and `maven-public` (group). `maven-releases` allows
each artifact to be deployed once only; for repeated test copies create
repositories that allow redeploying:

```bash
mk() { curl -s -o /dev/null -w "$1: %{http_code}\n" -u "admin:$NEW" -X POST -H 'Content-Type: application/json' \
  "$H/service/rest/v1/repositories/maven/hosted" -d "$2"; }
mk copy-test '{"name":"copy-test","online":true,"storage":{"blobStoreName":"default","strictContentTypeValidation":false,"writePolicy":"allow"},"maven":{"versionPolicy":"RELEASE","layoutPolicy":"PERMISSIVE","contentDisposition":"INLINE"}}'
mk copy-snap '{"name":"copy-snap","online":true,"storage":{"blobStoreName":"default","strictContentTypeValidation":false,"writePolicy":"allow"},"maven":{"versionPolicy":"SNAPSHOT","layoutPolicy":"PERMISSIVE","contentDisposition":"INLINE"}}'
```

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
