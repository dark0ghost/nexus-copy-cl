#!/usr/bin/env bash
# First steps of a fresh Nexus stand: replace the generated admin password,
# accept the EULA, create two repositories that allow redeploying. A fresh
# Nexus refuses uploads until the first two are done.
#
#   deploy/nexus/setup.sh            # prints the new admin password once
#
# The password is not stored: save it, or run the script again after a
# `down -v` to get a new one.
set -euo pipefail
cd "$(dirname "$0")/../.."
COMPOSE=deploy/nexus/docker-compose.yml
H=${NEXUS_URL:-http://127.0.0.1:8081}

for i in $(seq 1 90); do
  [ "$(curl -s -o /dev/null -w '%{http_code}' "$H/service/rest/v1/status")" = 200 ] && break
  sleep 5
done
docker compose -f "$COMPOSE" ps --status running --format '{{.Name}}' | grep -q nexus || {
  echo "Nexus is not answering at $H: start it with" >&2
  echo "  docker compose -f $COMPOSE up -d" >&2
  exit 1
}

ORIG=$(docker compose -f "$COMPOSE" exec -T nexus cat /nexus-data/admin.password)
NEW=$(head -c 18 /dev/urandom | base64 | tr -d '/+=' | head -c 24)
EULA=$(mktemp)
trap 'rm -f "$EULA"' EXIT

curl -s -o /dev/null -w "admin password: HTTP %{http_code}\n" -u "admin:$ORIG" -X PUT -H 'Content-Type: text/plain' \
  "$H/service/rest/v1/security/users/admin/change-password" --data-binary "$NEW"
curl -s -u "admin:$NEW" "$H/service/rest/v1/system/eula" \
  | python3 -c "import sys,json; d=json.load(sys.stdin); json.dump({'accepted': True, 'disclaimer': d['disclaimer']}, open(sys.argv[1], 'w'))" "$EULA"
curl -s -o /dev/null -w "EULA: HTTP %{http_code}\n" -u "admin:$NEW" -X POST -H 'Content-Type: application/json' \
  "$H/service/rest/v1/system/eula" --data-binary @"$EULA"

mk() { curl -s -o /dev/null -w "repository $1: HTTP %{http_code}\n" -u "admin:$NEW" -X POST -H 'Content-Type: application/json' \
  "$H/service/rest/v1/repositories/maven/hosted" -d "{\"name\":\"$1\",\"online\":true,\"storage\":{\"blobStoreName\":\"default\",\"strictContentTypeValidation\":false,\"writePolicy\":\"allow\"},\"maven\":{\"versionPolicy\":\"$2\",\"layoutPolicy\":\"PERMISSIVE\",\"contentDisposition\":\"INLINE\"}}"; }
mk copy-test RELEASE
mk copy-snap SNAPSHOT

echo "admin password: $NEW"
