import argparse
import re
import shlex
import subprocess
import sys
import time
from pathlib import Path

import requests

repo = "btcfoxman/ai-print3d"

cli = argparse.ArgumentParser(
    description="Verify and stage a private Actions recovery artifact. Does not restart services."
)
cli.add_argument("revision")
cli.add_argument("component", choices=["api", "web", "admin"])
args = cli.parse_args()
rev = args.revision
if not re.fullmatch("[0-9a-f]{40}", rev):
    cli.error("Expected full commit SHA")
component = args.component
line = str(["api", "web", "admin"].index(component) + 1)
token = subprocess.check_output(
    ["gh", "auth", "token", "--user", "btcfoxman"], text=True
).strip()


def fetch(route, kind="application/vnd.github+json"):
    r = requests.get(
        "https://api.github.com/repos/" + repo + route,
        headers={"Authorization": "Bearer " + token, "Accept": kind},
        allow_redirects=False,
        timeout=25,
    )
    if r.status_code not in [200, 302]:
        sys.exit("GitHub status " + str(r.status_code))
    return r


def run():
    for i in range(35):
        releases = fetch("/releases").json()
        release = next(
            (
                r
                for r in releases
                if r["tag_name"] == "offline-" + component + "-" + rev and r["draft"]
            ),
            None,
        )
        if release:
            files = {
                x["name"]: x for x in release["assets"] if x["state"] == "uploaded"
            }
            if len(files) == 3:
                break
        time.sleep(6)
    else:
        sys.exit("draft not ready")
    print("Runner archive size", files["image.tar.gz"]["size"], flush=True)

    def asset(name):
        return fetch(
            "/releases/assets/" + str(files[name]["id"]), "application/octet-stream"
        )

    r = asset("image.tar.gz")
    url = r.headers.get("Location", "")
    if not (
        url.startswith("https://release-assets.githubusercontent.com/")
        and not any(x in url for x in ['"', "\n", "\\"])
    ):
        sys.exit("Unexpected asset URL")

    def small(name):
        a = asset(name)
        if a.status_code == 302:
            a = requests.get(a.headers["Location"], timeout=15)
        return a.content.decode().strip()

    expected = small("image.sha256").split()[0]
    ident = small("image.id")
    if not (
        re.fullmatch("[a-f0-9]{64}", expected)
        and re.fullmatch("sha256:[a-f0-9]{64}", ident)
    ):
        sys.exit("Malformed release checksums")
    args = [
        "ssh",
        "-i",
        str(Path.home() / ".ssh/id_ed25519"),
        "-o",
        "StrictHostKeyChecking=yes",
        "-o",
        "IdentitiesOnly=yes",
        "-o",
        "BatchMode=yes",
        "print3ddeploy@159.75.55.70",
        "bash -s",
    ]
    code = (
        "component="
        + component
        + "\nline="
        + line
        + "\nasset="
        + shlex.quote(url)
        + "\nrev="
        + rev
        + "\nexpected="
        + expected
        + "\nident="
        + ident
        + "\n"
        + script
    )
    sys.exit(subprocess.run(args, check=False, input=code.encode()).returncode)


script = r"""
set -euo pipefail
cd /data/docker/ai-print3d
test "$(sed -n "${line}p" releases/$rev.ids)" = "$ident"
umask 077
dst="runtime/$component-$rev.tar.gz"
stream(){
 local route=$1
 shift
 if [[ $route == proxy ]];then opt=(-x http://127.0.0.1:10809); else opt=(--noproxy '*');fi
 printf 'url = "%s"\n' "$asset" | curl --config - -fs --proto '=https' --connect-timeout 6 "${opt[@]}" "$@"
}
for route in direct proxy;do
 result=$(stream "$route" --range 0-524287 --max-time 10 -o /dev/null -w "%{http_code} %{speed_download}" || true)
 speed=0
 [[ "$result" == 206* ]] && speed=${result##* }
 echo "$route ${speed%.*} bytes/s"
 if [[ "$route" == direct ]];then a=${speed%.*};else b=${speed%.*};fi
done
if (( a>b ));then routes=(direct proxy);else routes=(proxy direct);fi
for route in "${routes[@]}";do
 echo "Fetching from $route"
 if stream "$route" -C - --max-time 240 --speed-time 15 --speed-limit 60000 -o "$dst";then break;fi
done
echo "$expected  $dst" | sha256sum -c -
docker load -qi "$dst"
test "$(docker image inspect --format '{{.Id}}' ghcr.io/btcfoxman/ai-print3d-$component:$rev)" = "$ident"
rm -f "$dst"
echo "Verified"
"""
try:
    run()
except (
    requests.RequestException,
    OSError,
    KeyError,
    ValueError,
    subprocess.SubprocessError,
) as e:
    # Never emit a signed download URL from the underlying exception.
    sys.exit(type(e).__name__)
