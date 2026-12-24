"""Runner-only direct S3C transfer. Never print signed requests or transport errors."""
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import time
from urllib.request import build_opener, HTTPRedirectHandler, Request


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def command(ssh, action, manifest):
    for attempt in range(3):
        try:
            result = subprocess.run(
                [*ssh, "docker exec -i ai-print3d-api-1 /usr/bin/print3d node-release " + action],
                input=manifest, capture_output=True, check=True, timeout=180)
            return json.loads(result.stdout)
        except Exception:
            if attempt == 2:
                raise
            time.sleep(3 * (attempt+1))


def transfer(ticket, method, payload=None):
    if ticket["Method"] != method or not ticket["URL"].startswith("https://"):
        raise ValueError("invalid ticket")
    headers = {k: ", ".join(v) for k,v in (ticket.get("Headers") or {}).items()}
    request = Request(ticket["URL"], data=payload, method=method, headers=headers)
    request.add_header("User-Agent", "Print3D-Release/1.0")
    with build_opener(NoRedirect).open(request, timeout=150) as reply:
        if reply.status // 100 != 2:
            raise ValueError("transfer failed")
        if method == "GET":
            return hashlib.file_digest(reply, "sha256").hexdigest()


def publish(ssh, manifest, exe):
    meta = json.loads(manifest)
    if len(exe) != meta["size"] or hashlib.sha256(exe).hexdigest() != meta["sha256"]:
        raise ValueError("incorrect artifact")
    for attempt in range(3):
        ticket = command(ssh, "prepare", manifest)
        try:
            if "put" in ticket:
                transfer(ticket["put"], "PUT", exe)
                ticket = command(ssh, "complete", manifest)
            if transfer(ticket["get"], "GET") != meta["sha256"]:
                raise ValueError("digest mismatch")
            break
        except Exception:
            if attempt == 2:
                raise
            time.sleep(3 * (attempt+1))
    if command(ssh, "publish", manifest)["published"] != meta["version"]:
        raise ValueError("missing publication receipt")


if __name__ == "__main__":
    try:
        publish(sys.argv[2:], Path(sys.argv[1]).read_bytes(), Path("Print3D.exe").read_bytes())
    except Exception as exc:
        print("S3C release not confirmed:", type(exc).__name__, file=sys.stderr)
        sys.exit(1)
