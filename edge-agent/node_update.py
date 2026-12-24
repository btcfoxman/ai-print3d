"""Signed, side-by-side Windows updates. Only the claim loop can request a handoff."""
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
from urllib.request import Request, build_opener, HTTPRedirectHandler
from uuid import uuid4

from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PublicKey
import node_log

VERSION = "dev"
PUBLIC_KEY = bytes.fromhex("14d6740ed9c5e98eae1eca0ffa1d7c8482eb38a47f3afafafbcc4ab2d2e44be7")


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def home():
    return node_log.store_path().parent


def identity():
    base = home()
    base.mkdir(parents=True, exist_ok=True)
    path = base / "install.id"
    if not path.exists():
        try:
            with path.open("x", encoding="ascii") as out:
                out.write(uuid4().hex)
        except FileExistsError:
            pass
    device = path.read_text("ascii").strip()
    if not re.fullmatch("[0-9a-f]{32}", device):
        raise ValueError("invalid installation ID")
    return {"X-Print3D-Install": device, "X-Print3D-Version": VERSION}


def verify(meta):
    version, rev, size, sha = (meta[k] for k in ("version", "revision", "size", "sha256"))
    if (not re.fullmatch(r"1\.0\.[1-9][0-9]{0,8}", version)
            or not re.fullmatch("[0-9a-f]{40}", rev)
            or not re.fullmatch("[0-9a-f]{64}", sha)
            or type(size) is not int or not 1 <= size <= 256 << 20):
        raise ValueError("invalid release")
    message = f"print3d-win-x64\n{version}\n{rev}\n{size}\n{sha}\n".encode("ascii")
    Ed25519PublicKey.from_public_bytes(PUBLIC_KEY).verify(bytes.fromhex(meta["signature"]), message)
    return home() / "versions" / f"Print3D-{version}.exe"


def valid(file, meta):
    if not file.is_file() or file.stat().st_size != meta["size"]:
        return False
    with file.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest() == meta["sha256"]


def launch(path, args, check=False):
    cmd = [str(path), *args]
    env = dict(os.environ, PYINSTALLER_RESET_ENVIRONMENT="1")
    if check:
        subprocess.run(cmd, cwd=path.parent, env=env, check=True, timeout=150)
    else:
        subprocess.Popen(cmd, cwd=path.parent, env=env)


def activate(meta, cfg, stop, notify, args):
    target = verify(meta)
    if VERSION == meta["version"]:
        raise ValueError("same version")
    target.parent.mkdir(parents=True, exist_ok=True)
    notify(f"正在更新至 v{meta['version']}，暂停领取新任务")
    if not valid(target, meta):
        url = cfg["site"].rstrip("/") + "/api/v1/node/versions/" + meta["version"]
        opener = build_opener(NoRedirect)
        size = meta["size"]
        with tempfile.TemporaryDirectory(dir=target.parent) as tmp:
            partial = Path(tmp) / "node.part"
            with partial.open("xb") as out:
                while out.tell() < size:
                    if stop.is_set():
                        return False
                    start = out.tell()
                    end = min(start + (1 << 20), size) - 1
                    req = Request(url, headers={"Authorization":"Bearer " + cfg["token"],
                                  "Range":f"bytes={start}-{end}", "Accept-Encoding":"identity"})
                    for attempt in range(4):
                        try:
                            with opener.open(req, timeout=45) as reply:
                                if reply.status != 206 or reply.headers.get("Content-Range") != f"bytes {start}-{end}/{size}":
                                    raise ValueError("invalid range")
                                chunk = reply.read(end-start+2)
                                if len(chunk) != end-start+1:
                                    raise ConnectionError("short response")
                            break
                        except OSError:
                            if attempt == 3:
                                raise
                            if stop.wait(2**attempt):
                                return False
                    out.write(chunk)
                    notify(f"更新 v{meta['version']} · 已下载 {out.tell()*100//size}%")
            if not valid(partial, meta):
                raise ValueError("package hash mismatch")
            partial.replace(target)
    notify("已验证更新签名和文件，正在进行离线自检…")
    launch(target, ["--self-test"], check=True)
    if stop.is_set():
        return False
    if not valid(target, meta):
        raise ValueError("package changed")
    with tempfile.TemporaryDirectory(dir=target.parent) as tmp:
        manifest = Path(tmp) / "active.json"
        manifest.write_text(json.dumps(meta), encoding="utf-8")
        manifest.replace(target.parent / "active.json")
    target.touch()
    launch(target, args)
    return True


def prune_cache():
    try:
        folder = home() / "versions"
        files = [p for p in folder.glob("Print3D-*.exe")
                 if re.fullmatch(r"Print3D-1\.0\.[1-9][0-9]{0,8}\.exe", p.name)]
        for old in sorted(files, key=lambda f:f.stat().st_mtime, reverse=True)[5:]:
            try:
                old.unlink()
            except OSError:
                pass
    except OSError:
        pass


def redirect():
    # The user's original shortcut remains valid. Never execute a cached path
    # supplied by metadata or one that fails signature or digest validation.
    try:
        meta = json.loads((home() / "versions/active.json").read_text("utf-8"))
        target = verify(meta)
        if meta["version"] != VERSION and valid(target, meta):
            launch(target, [])
            return True
    except Exception:
        pass
    return False
