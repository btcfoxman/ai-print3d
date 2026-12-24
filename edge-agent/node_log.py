"""Best-effort, one-day local queue. Never store headers, filenames or binary data."""
from contextlib import contextmanager
from contextvars import ContextVar
import ctypes
import hashlib
import json
import os
from pathlib import Path
import re
import sqlite3
import sys
from threading import Event, Lock, Thread
import time
from uuid import uuid4

_active = ContextVar("pc_session", default=None)
_task = ContextVar("pc_task", default=0)
DAY = 86400
CONTINUOUS = 0x80000000
SYSTEM_REQUIRED = 1
DISPLAY_REQUIRED = 2


def set_execution(state):
    if sys.platform != "win32":
        return CONTINUOUS
    fn = ctypes.WinDLL("kernel32", use_last_error=True).SetThreadExecutionState
    fn.argtypes = [ctypes.c_uint32]
    fn.restype = ctypes.c_uint32
    return fn(state)


def store_path():
    return Path(os.environ.get("LOCALAPPDATA") or Path.home() / ".local/share") / "Print3D" / "events.sqlite3"


def redact(value, secrets):
    if value is None:
        return ""
    s = value if isinstance(value, str) else json.dumps(value, ensure_ascii=False)
    for secret in secrets:
        if secret:
            s = s.replace(secret, "[hidden]")
    s = re.sub(r'(?i)https?://[^\s"<>]+|(?:bearer\s+|sk-)[\w+/=_.-]+', "[hidden]", s)
    s = re.sub(r'''(?i)(?:api[_-]?key|token|password|secret|authorization|x-amz-signature)[\\"' :=]+[^\s"\\,}]+''', "[hidden]", s)
    s = re.sub(r"(?i)[a-z]:\\[^\r\n]+", "[local path]", s)
    return s[:4096] + ("…[截断]" if len(s) > 4096 else "")


class Journal:
    def __init__(self, cfg, path):
        self.scope = hashlib.sha256((cfg["site"].rstrip("/") + "\n" + cfg["token"]).encode()).hexdigest()
        self.secrets = [cfg["token"], cfg.get("ai_key", "")]
        self.lock = Lock()
        path.parent.mkdir(parents=True, exist_ok=True)
        self.db = sqlite3.connect(path, timeout=2, check_same_thread=False)
        with self.db:
            self.db.execute("PRAGMA secure_delete=ON")
            self.db.execute("CREATE TABLE IF NOT EXISTS events(id TEXT PRIMARY KEY, scope TEXT, ts INTEGER, sent INTEGER, data TEXT)")
            self.db.execute("CREATE INDEX IF NOT EXISTS pending ON events(scope,sent,ts)")
            self.db.execute("DELETE FROM events WHERE ts<=?", (time.time() - DAY,))

    def append(self, kind, title, *, task=None, status=0, elapsed=0, request=None, result=None, failed=False, meter=None):
        item = dict(id=uuid4().hex, ts=int(time.time()), kind=kind,
                    task=_task.get() if task is None else task, title=redact(title, self.secrets)[:160],
                    status=status, elapsed=int(elapsed * 1000), failed=failed,
                    request=redact(request, self.secrets), result=redact(result, self.secrets))
        if kind=="ai" and meter is not None:
            item["meter"]=meter
        with self.lock, self.db:
            self.db.execute("INSERT INTO events VALUES(?,?,?,0,?)",
                            (item["id"], self.scope, item["ts"], json.dumps(item, ensure_ascii=False)))

    def flush(self, send):
        with self.lock, self.db:
            self.db.execute("DELETE FROM events WHERE ts<=?", (time.time() - DAY,))
            rows = self.db.execute("SELECT data FROM events WHERE scope=? AND sent=0 ORDER BY ts,rowid LIMIT 32",
                                   (self.scope,)).fetchall()
        if not rows:
            return False
        batch = []
        for row in rows:
            item = json.loads(row[0])
            if batch and len(json.dumps(batch+[item], ensure_ascii=False).encode()) > 60000:
                break
            batch.append(item)
        if send(batch).get("ok") is not True:
            raise ValueError("unconfirmed log batch")
        with self.lock, self.db:
            self.db.executemany("UPDATE events SET sent=1 WHERE id=?", [(v["id"],) for v in batch])
        return True


def record(kind, title, **fields):
    current = _active.get()
    if current:
        try:
            current.append(kind, title, **fields)
        except Exception:
            print("PC log write unavailable", flush=True)


@contextmanager
def task_scope(task_id):
    marker = _task.set(task_id)
    try:
        yield
    finally:
        _task.reset(marker)


def purge_idle():
    path = store_path()
    if not path.exists():
        return
    try:
        db = sqlite3.connect(path, timeout=1)
        try:
            with db:
                db.execute("PRAGMA secure_delete=ON")
                db.execute("DELETE FROM events WHERE ts<=?", (time.time() - DAY,))
        finally:
            db.close()
    except sqlite3.Error:
        pass


@contextmanager
def session(cfg, send, notify=print):
    journal = None
    worker = None
    stop = Event()
    previous = 0
    marker = _active.set(None)

    def sync():
        backoff = 5
        offline = False
        try:
            while True:
                try:
                    sent = journal.flush(send)
                    if sent and offline:
                        offline = False
                        notify("节点日志同步已恢复")
                    if sent and not stop.is_set():
                        backoff = 5
                        continue
                    backoff = 5
                except Exception:
                    if not offline:
                        offline = True
                        notify("节点日志暂未同步，24 小时内将自动重试")
                    backoff = min(60, backoff * 2)
                if stop.wait(backoff):
                    try:
                        journal.flush(send)
                    except Exception:
                        pass
                    return
        finally:
            journal.db.close()

    try:
        try:
            journal = Journal(cfg, store_path())
            worker = Thread(target=sync, daemon=True)
            worker.start()
            _active.set(journal)
        except (sqlite3.Error, OSError):
            notify("日志队列不可用，请检查本地目录权限")
        try:
            previous = set_execution(CONTINUOUS | SYSTEM_REQUIRED | DISPLAY_REQUIRED)
        except OSError:
            previous = 0
        record("runtime", "节点开始接单", result="屏幕及系统保持唤醒" if previous else "无法请求常亮", failed=not previous)
        if not previous:
            notify("系统未接受保持常亮请求")
        yield
    finally:
        if previous:
            try:
                set_execution(CONTINUOUS | (previous & (SYSTEM_REQUIRED | DISPLAY_REQUIRED)))
            except OSError:
                record("runtime", "无法恢复电源状态", failed=True)
        record("runtime", "节点停止接单")
        _active.reset(marker)
        stop.set()
        if worker:
            worker.join(timeout=10)
