"""Bounded workstation cache for immutable Print3D model versions only."""
from contextlib import contextmanager
import hashlib
import os
import re
from uuid import uuid4

import node_log

GIB = 1 << 30
DEFAULT_GB = "2"
MODEL = re.compile(r"[0-9a-f]{40}\.(glb|stl)")
ENTRY = re.compile(r"([0-9a-f]{64})-([0-9a-f]{64})\.(glb|stl)")
# Independently verified contiguous blocks. A crash during publication loses
# at most the last block. No grants, credentials or order details go on disk.
BLOCK = re.compile(r"([0-9a-f]{64})-([0-9]{1,9})-([0-9]{1,9})-([0-9a-f]{64})\.resume")
PARTIAL = re.compile(r"[0-9a-f]{32}\.part")


def capacity(cfg):
    value = str(cfg.get("cache_gb", DEFAULT_GB)).strip()
    if not re.fullmatch(r"[0-9]{1,6}(?:\.[0-9]{1,3})?", value):
        raise ValueError("模型缓存上限请填写非负数，最多三位小数，0 表示关闭")
    return int(float(value) * GIB)


def directory():
    return node_log.store_path().parent / "ModelCache"


def entries(root):
    if root.is_symlink() or root.is_junction():
        raise OSError("unsafe cache directory")
    if root.is_dir():
        for path in root.iterdir():
            if (ENTRY.fullmatch(path.name) or PARTIAL.fullmatch(path.name) or BLOCK.fullmatch(path.name)) and (
                    not path.is_symlink() and path.is_file()):
                yield path, path.stat()


def usage():
    return sum(stat.st_size for _, stat in entries(directory()))


@contextmanager
def exclusive(root):
    # Keep eviction and publication serialized even if a second EXE is open.
    # Contention is a cache miss, never a reason to block production.
    root.mkdir(mode=0o700, parents=True, exist_ok=True)
    if root.is_symlink() or root.is_junction():
        raise OSError("unsafe cache directory")
    with (root / ".lock").open("a+b") as lock:
        if os.name == "nt":
            import msvcrt
            lock.seek(0)
            msvcrt.locking(lock.fileno(), msvcrt.LK_NBLCK, 1)
        else:
            import fcntl
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield


def prune(root, limit, replace=None, keep=None):
    # Evict all blocks of a partial model together, never leave an unusable tail.
    total = 0
    groups = {}
    for path, stat in entries(root):
        identity = path.name.split("-", 1)[0]
        if PARTIAL.fullmatch(path.name) or replace == identity or not limit:
            path.unlink()
        else:
            total += stat.st_size
            if identity != keep:
                groups.setdefault(identity, []).append((stat.st_mtime_ns, path, stat.st_size))
    for files in sorted(groups.values(), key=lambda group: max(group)[0]):
        if total <= limit:
            break
        for _, path, size in files:
            path.unlink()
            total -= size
    if total > limit:
        raise OSError("cache space unavailable")


def trim(limit):
    root = directory()
    if not root.exists():
        return True
    try:
        with exclusive(root):
            prune(root, limit)
        return True
    except OSError:
        node_log.record("runtime", "模型缓存清理失败", failed=True)
        return False


def copy_digest(source, dest):
    digest = hashlib.sha256()
    with source.open("rb") as src:
        while chunk := src.read(1 << 20):
            digest.update(chunk)
            dest.write(chunk)
    return digest.hexdigest()


class ModelCache:
    def __init__(self, cfg):
        self.limit = capacity(cfg)
        self.root = directory()
        self.scope = cfg["site"].rstrip("/") + "\0" + cfg["token"] + "\0"

    def identity(self, key):
        # The server assigns a fresh random media key to every replacement.
        # Task IDs and signed URLs change between uses of the same version.
        if self.limit and isinstance(key, str) and MODEL.fullmatch(key):
            return hashlib.sha256((self.scope + key).encode()).hexdigest()
        return None

    def restore(self, key, size, dest):
        """Copy into the task workspace so no downstream tool can edit a cached model."""
        identity = self.identity(key)
        if not identity or not size or size > self.limit or not self.root.is_dir():
            return False
        try:
            with exclusive(self.root):
                for path, stat in entries(self.root):
                    match = ENTRY.fullmatch(path.name)
                    if not match or match[1] != identity or not key.endswith(path.suffix):
                        continue
                    if stat.st_size == size and copy_digest(path, dest) == match[2] and dest.tell() == size:
                        os.utime(path, None)
                        return True
                    path.unlink()
                    node_log.record("runtime", "模型缓存校验不符，重新下载")
                    break
        except OSError:
            node_log.record("runtime", "模型缓存不可读，重新下载")
        dest.seek(0)
        dest.truncate()
        return False

    def resume(self, key, size, dest):
        """Only called after a fresh grant and a full cache miss."""
        identity = self.identity(key)
        if not identity or not size or size > self.limit or not self.root.is_dir():
            return 0
        try:
            with exclusive(self.root):
                blocks = []
                for path, stat in entries(self.root):
                    match = BLOCK.fullmatch(path.name)
                    if match and match[1] == identity:
                        blocks.append((int(match[3]), path, int(match[2]), stat.st_size, match[4]))
                damaged = False
                for offset, path, expected, length, digest in sorted(blocks):
                    valid = dest.tell()
                    if (damaged or expected != size or offset != valid or
                            not 0 < length < size - offset or copy_digest(path, dest) != digest
                            or dest.tell() != offset + length):
                        if not damaged:
                            dest.seek(valid)
                            dest.truncate()
                        damaged = True
                        path.unlink()
                    else:
                        os.utime(path, None)
                if damaged:
                    node_log.record("runtime", "下载断点校验不符，丢弃异常片段")
                return dest.tell()
        except OSError:
            node_log.record("runtime", "下载断点不可读，重新下载")
            dest.seek(0)
            dest.truncate()
            return 0

    def checkpoint(self, key, size, source, offset):
        """Append a verified block without ever publishing an incomplete model."""
        identity = self.identity(key)
        if not identity or not size or size > self.limit:
            return False
        try:
            end = source.stat().st_size
            if not offset < end < size:
                return False
            with exclusive(self.root):
                tail = 0
                for path, stat in entries(self.root):
                    if path.name.startswith(identity + "-"):
                        match = BLOCK.fullmatch(path.name)
                        if not match or int(match[2]) != size:
                            return False
                        tail = max(tail, int(match[3]) + stat.st_size)
                if tail != offset:
                    return False  # another instance changed this entry
                prune(self.root, self.limit - (end - offset), keep=identity)
                temp = self.root / (uuid4().hex + ".part")
                try:
                    digest = hashlib.sha256()
                    with source.open("rb") as src, temp.open("xb") as out:
                        src.seek(offset)
                        while chunk := src.read(1 << 20):
                            digest.update(chunk)
                            out.write(chunk)
                        if out.tell() != end - offset:
                            raise OSError("partial model changed")
                    temp.replace(self.root / f"{identity}-{size}-{offset}-{digest.hexdigest()}.resume")
                finally:
                    temp.unlink(missing_ok=True)
            return True
        except OSError:
            node_log.record("runtime", "下载断点写入失败，任务继续", failed=True)
            return False

    def store(self, key, source):
        identity = self.identity(key)
        if not identity or not key.endswith(source.suffix):
            return
        try:
            size = source.stat().st_size
            if not 0 < size <= self.limit:
                return
            with exclusive(self.root):
                prune(self.root, self.limit - size, identity)
                temp = self.root / (uuid4().hex + ".part")
                try:
                    with temp.open("xb") as out:
                        digest = copy_digest(source, out)
                        if out.tell() != size:
                            raise OSError("model changed during cache write")
                    temp.replace(self.root / (identity + "-" + digest + source.suffix))
                finally:
                    temp.unlink(missing_ok=True)
            node_log.record("runtime", "模型已缓存", result={"bytes": size})
        except OSError:
            node_log.record("runtime", "模型缓存写入失败，任务继续", failed=True)
