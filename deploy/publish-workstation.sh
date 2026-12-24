#!/usr/bin/env bash
# Only runs on the Actions runner. Ship the exact binary that passed the
# Windows offline test. No application builds or dependency installs on host.
set -euo pipefail
umask 077
[[ "$GITHUB_SHA" =~ ^[0-9a-f]{40}$ && "$GITHUB_RUN_NUMBER" =~ ^[1-9][0-9]{0,8}$ ]]
[[ "$DEPLOY_PATH" =~ ^/[a-zA-Z0-9_./-]+$ && "$DEPLOY_PORT" =~ ^[0-9]+$ ]]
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
dir="$DEPLOY_PATH/runtime/node-versions"
opts=(-F /dev/null -i "$tmp/key" -p "$DEPLOY_PORT" -o "UserKnownHostsFile=$tmp/known_hosts" -o GlobalKnownHostsFile=/dev/null -o BatchMode=yes -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes -o ConnectTimeout=20 -o ServerAliveInterval=20)
ssh "${opts[@]}" "$host" "mkdir -p '$dir' && chmod 755 '$dir'"
printf -v flags '%q ' "${opts[@]}"
for i in 1 2 3; do
  if timeout 240 rsync --timeout=60 --partial --append-verify -e "ssh $flags" Print3D.exe "$host:$dir/$v.part"; then break; fi
  if [[ "$i" == 3 ]]; then exit 1; fi
done
ssh "${opts[@]}" "$host" "cat > '$dir/$v.pending'" < "$tmp/manifest"
ssh "${opts[@]}" "$host" bash -s -- "$dir" "$v" "$sha" <<'REMOTE'
set -euo pipefail
cd "$1"
version=$2
exec 9>.publish.lock
flock 9
printf '%s  %s.part\n' "$3" "$version" | sha256sum --check -
if [[ -f "$version.json" ]]; then
  # Workflow retries must never replace a published version.
  cmp "$version.pending" "$version.json"
  rm -f -- "$version.part" "$version.pending"
else
  chmod 644 "$version.part" "$version.pending"
  mv "$version.part" "$version.exe"
  mv "$version.pending" "$version.json"
fi
mapfile -t old < <(find . -maxdepth 1 -type f -printf '%f\n' | grep -E '^1\.0\.[0-9]+\.json$' | sort -Vr | tail -n +6)
for entry in "${old[@]}"; do
  rm -f -- "$entry" "${entry%.json}.exe"
done
REMOTE
echo "Published signed Print3D $v · $sha"
