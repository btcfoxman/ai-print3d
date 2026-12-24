set -euo pipefail
# Parse the whole SSH payload before running commands that may read stdin.
release() {
umask 077
cd "$1"
export REGISTRY_IMAGE="$2" IMAGE_TAG="$3"
trap 'rm -f "$DOCKER_CONFIG/config.json"; rmdir "$DOCKER_CONFIG" || true' EXIT
exec 9>runtime/deploy.lock
flock -n 9
test -s .env
export COMPOSE_FILE="releases/$IMAGE_TAG.yml"
compose(){ docker compose --project-directory "$PWD" --env-file .env -f "$COMPOSE_FILE" "$@"; }
compose config --quiet
previous=$(cat releases/current 2>/dev/null || true)
mapfile -t hashes < "releases/$IMAGE_TAG.ids"
test "${#hashes[@]}" = 3
idx=0
for service in api web admin; do
  dst="$REGISTRY_IMAGE:ai-print3d-$service-$IMAGE_TAG"
  src="ghcr.io/btcfoxman/ai-print3d-$service:$IMAGE_TAG"
  expected="${hashes[$idx]}"
  if [[ "$(docker image inspect --format '{{.Id}}' "$src" 2>/dev/null || true)" == "$expected" ]]; then
    docker tag "$src" "$dst"
  elif ! timeout 75 docker pull -q "$dst"; then
    echo "TCR is still mirroring $service, pulling the same release from GHCR"
    timeout 240 docker pull -q "$src" || timeout 180 docker pull -q "$dst"
    if docker image inspect "$src" >/dev/null 2>&1; then
      test "$(docker image inspect --format '{{.Id}}' "$src")" = "$expected"
      docker tag "$src" "$dst"
    fi
  fi
  test "$(docker image inspect --format '{{.Id}}' "$dst")" = "$expected"
  idx=$((idx+1))
done
compose pull -q postgres redis
compose up -d --no-build --pull never --wait postgres redis
if [ -n "$previous" ]; then
  compose exec -T postgres pg_dump -U print3d -Fc print3d </dev/null > "backups/$(date +%Y%m%d-%H%M%S).dump"
fi
health(){
  for n in $(seq 1 30); do
    if curl -fsS --max-time 3 http://127.0.0.1:18301/healthz 2>/dev/null | grep -q "$IMAGE_TAG" &&
       curl -fsS --max-time 4 http://127.0.0.1:18300/ >/dev/null 2>&1 &&
       curl -fsS --max-time 3 http://127.0.0.1:18302/admin/ >/dev/null 2>&1; then return 0; fi
    sleep 5
  done
  return 1
}
import_releases(){
  # One-time cutover. Read only signed metadata from the old deployment.
  # The binaries must already be verified in S3C before changing the API.
  if [ -d runtime/node-versions ] && grep -q 'NODE_RELEASE_CLOUD' "$COMPOSE_FILE"; then
    local metadata=(runtime/node-versions/1.0.*.json)
    if [ -f "${metadata[0]}" ]; then
      cat "${metadata[@]}" | compose run --rm --no-deps -T migrate node-import || return 1
    fi
  fi
}
if compose run --rm --no-deps --interactive=false migrate </dev/null && import_releases && compose up -d --no-build --pull never && health; then
  cp "$COMPOSE_FILE" docker-compose.yml
  echo "$IMAGE_TAG" > releases/current
  compose config --images > "releases/$IMAGE_TAG.images"
  echo "Release $IMAGE_TAG healthy"
else
  compose ps -a
  if [ -n "$previous" ]; then
    export IMAGE_TAG="$previous" COMPOSE_FILE="releases/$previous.yml"
    compose up -d --no-build --pull never
    health
  fi
  exit 1
fi
}
release "$@" </dev/null
