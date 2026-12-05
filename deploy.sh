#!/bin/sh
set -eu
cd "$(dirname "$0")"
[ -n "${BUSCATCHER_IMAGE:-}" ] || { echo 'Set BUSCATCHER_IMAGE to the reviewed SHA image'; exit 1; }
printf '%s\n' "$BUSCATCHER_IMAGE" | grep -Eq '^buscatcher:[a-f0-9]{40}$' || { echo 'Refusing mutable/unrelated image'; exit 1; }
docker image inspect "$BUSCATCHER_IMAGE" > /dev/null
umask 077
mkdir -p releases
# Record actual production state before replacement; a repeat never overwrites rollback state.
current=$(docker inspect -f '{{.Config.Image}}' buscatcher-app 2>/dev/null || true)
if [ -n "$current" ] && [ "$current" != "$BUSCATCHER_IMAGE" ]; then
    if [ -f releases/pending ] && [ "$(cat releases/pending)" != "$BUSCATCHER_IMAGE" ]; then
        echo 'A different deployment is pending; inspect current/previous images before retrying'; exit 1
    fi
    if [ ! -f releases/pending ]; then
        stamp=$(date -u +%Y%m%dT%H%M%SZ)
        docker exec buscatcher-app sqlite3 /state/buscatcher.db ".backup /state/pre-release.db"
        docker cp buscatcher-app:/state/pre-release.db "releases/$stamp.db"
        printf '%s\n' "$current" > releases/previous-image
        printf '%s\n' "$BUSCATCHER_IMAGE" > releases/pending
    fi
fi
docker compose -f docker-compose.prod.yml up -d --no-build --pull never app
attempt=0
until docker exec buscatcher-app wget -q -O /dev/null http://127.0.0.1:8080/health; do
    attempt=$((attempt + 1))
    if [ "$attempt" -ge 15 ]; then echo 'Health check failed; previous-image and backup retained'; exit 1; fi
    sleep 2
done
printf '%s\n' "$BUSCATCHER_IMAGE" > releases/current-image
rm -f releases/pending
echo 'Go API and database are healthy'
