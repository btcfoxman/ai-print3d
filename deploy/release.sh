set -euo pipefail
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
for attempt in 1 2 3; do
  if timeout 360 docker compose --project-directory "$PWD" --env-file .env -f "$COMPOSE_FILE" pull -q; then break; fi
  test "$attempt" -lt 3 || exit 1
  sleep 8
done
compose up -d --no-build --pull never --wait postgres redis
if [ -n "$previous" ]; then
  compose exec -T postgres pg_dump -U print3d -Fc print3d > "backups/$(date +%Y%m%d-%H%M%S).dump"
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
if compose run --rm --no-deps --pull never migrate && compose up -d --no-build --pull never && health; then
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
