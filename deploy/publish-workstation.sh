#!/usr/bin/env bash
# Only runs on the Actions runner. Ship the exact binary that passed the
# Windows offline test. No application builds or dependency installs on host.
set -euo pipefail
umask 077
[[ "$GITHUB_SHA" =~ ^[0-9a-f]{40}$ && "$GITHUB_RUN_NUMBER" =~ ^[1-9][0-9]{0,8}$ ]]
[[ "$DEPLOY_PORT" =~ ^[0-9]+$ ]]
v=1.0.$GITHUB_RUN_NUMBER
tmp=$(mktemp -d "$RUNNER_TEMP/node-publish.XXXXXXXX")
trap 'rm -f "$tmp/key" "$tmp/known_hosts" "$tmp/sign" "$tmp/message" "$tmp/sig" "$tmp/manifest"; rmdir "$tmp"' EXIT
printf '%s\n' "$DEPLOY_SSH_KEY" | tr -d '\r' > "$tmp/key"
printf '%s\n' "$DEPLOY_KNOWN_HOSTS" | tr -d '\r' > "$tmp/known_hosts"
printf '%s\n' "$RELEASE_KEY" | tr -d '\r' > "$tmp/sign"
unset RELEASE_KEY DEPLOY_SSH_KEY
sha=$(sha256sum Print3D.exe | cut -d' ' -f1)
size=$(stat -c %s Print3D.exe)
printf 'print3d-win-x64\n%s\n%s\n%s\n%s\n' "$v" "$GITHUB_SHA" "$size" "$sha" > "$tmp/message"
openssl pkeyutl -sign -rawin -inkey "$tmp/sign" -in "$tmp/message" -out "$tmp/sig"
pub=$(openssl pkey -in "$tmp/sign" -pubout -outform DER | tail -c 32 | xxd -p -c 64)
grep -q "$pub" edge-agent/node_update.py
grep -q "$pub" server/node_versions.go
jq -n --arg version "$v" --arg revision "$GITHUB_SHA" --argjson size "$size" \
  --arg sha256 "$sha" --arg signature "$(xxd -p -c 128 "$tmp/sig")" \
  '{$version,$revision,$size,$sha256,$signature}' > "$tmp/manifest"
host="$DEPLOY_USER@$DEPLOY_HOST"
opts=(-F /dev/null -i "$tmp/key" -p "$DEPLOY_PORT" -o "UserKnownHostsFile=$tmp/known_hosts" -o GlobalKnownHostsFile=/dev/null -o BatchMode=yes -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=20 -o ServerAliveInterval=20)
# During the first cutover the API deploy runs in parallel. Never send an
# unknown command to an older binary, or put a fallback copy on the host.
for attempt in {1..80}; do
  if ssh "${opts[@]}" "$host" 'docker exec ai-print3d-api-1 printenv NODE_RELEASE_CLOUD' | grep -qx '1'; then
    python3 deploy/publish_node.py "$tmp/manifest" ssh "${opts[@]}" "$host"
    echo "Verified and published Print3D $v via S3C · $sha"
    exit 0
  fi
  sleep 20
done
echo "Cloud release endpoint unavailable" >&2
exit 1
