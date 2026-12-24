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
        self.next_old_check = 0
        self.bill_state = None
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
        if kind == "ai" and meter is not None:
            item["meter"] = dict(meter)
            if meter.get("aiidRequest"):
                item["aiidRequest"] = item["meter"].pop("aiidRequest")
        with self.lock, self.db:
            self.db.execute("INSERT INTO events VALUES(?,?,?,0,?)",
                            (item["id"], self.scope, item["ts"], json.dumps(item, ensure_ascii=False)))

    def reconcile(self, lookup):
        # Reuse event IDs and the durable upload queue. A changed statement
        # replaces the previous receipt, including when the net charge is zero.
        now = int(time.time())
        with self.lock:
            rows = self.db.execute(
                """SELECT data FROM events WHERE scope=? AND ts>? AND data LIKE '%"aiidRequest"%'
                   ORDER BY ts DESC LIMIT 1000""", (self.scope, now - DAY)).fetchall()
        events = {}
        for row, in rows:
            event = json.loads(row)
            rid = event.get("aiidRequest")
            if rid and event["task"] and event["kind"] == "ai":
                events[rid] = event
        if not events or (now < self.next_old_check and
                          all(e["ts"] < now - 3600 for e in events.values())):
            return False
        # No DB lock while waiting for the upstream service.
        try:
            bills = lookup(set(events))
        except Exception as exc:
            # Never include provider payloads, URLs, IDs or exception text.
            code = getattr(exc, "code", None)
            state = f"HTTP {code}" if type(code) is int else type(exc).__name__
            if state != self.bill_state:
                self.append("runtime", "AIID 对账", failed=True, result=state)
                self.bill_state = state
            raise
        state = f"近 24 小时匹配 {len(bills)}/{len(events)} 笔"
        if state != self.bill_state:
            self.append("runtime", "AIID 对账", result=state)
            self.bill_state = state
        self.next_old_check = now + 3600
        with self.lock, self.db:
            for rid, bill in bills.items():
                event = events[rid]
                old = event.get("aiidBill")
                if old and (old["debit"] > bill["debit"] or old["refund"] > bill["refund"]
                            or old == bill):
                    continue  # statement window truncated, or already synced
                event["aiidBill"] = bill
                self.db.execute("UPDATE events SET data=?,sent=0 WHERE id=? AND scope=?",
                                (json.dumps(event, ensure_ascii=False), event["id"], self.scope))

        return True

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
        reply = send(batch)
        if reply.get("ok") is not True:
            raise ValueError("unconfirmed log batch")
        with self.lock, self.db:
            # During a rolling upgrade an older backend acknowledges logs only.
            if reply.get("billing") is True:
                self.db.execute("UPDATE events SET sent=0 WHERE scope=? AND sent=2", (self.scope,))
            self.db.executemany("UPDATE events SET sent=? WHERE id=?", [
                (2 if "aiidBill" in v and not reply.get("billing") else 1, v["id"]) for v in batch
            ])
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
def session(cfg, send, notify=print, lookup=None):
    journal = None
    worker = None
    stop = Event()
    previous = 0
    marker = _active.set(None)

    def sync():
        backoff = 5
        offline = False
        billing_offline = False
        next_check = 0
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
                if lookup and not stop.is_set() and time.monotonic() >= next_check:
                    try:
                        checked = journal.reconcile(lookup)
                        next_check = time.monotonic() + (120 if checked else 30)
                        if billing_offline and checked:
                            notify("AIID 账单查询已恢复")
                            billing_offline = False
                    except Exception:
                        if not billing_offline:
                            notify("AIID 账单暂不可用，稍后自动重试，不影响接单")
                        billing_offline = True
                        next_check = time.monotonic() + 120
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
