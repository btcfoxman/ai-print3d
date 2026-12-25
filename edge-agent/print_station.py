"""On-site slice review and print handoff. Studio remains under operator control."""
from contextvars import copy_context
import hashlib
from pathlib import Path
from queue import Empty, Queue
import re
import shutil
import subprocess
import tempfile
import time
from threading import Event, Thread
from urllib.error import HTTPError
from uuid import uuid4
from zipfile import ZipFile

import node_log
import workshop as pc


STATES = {"review": "切片待审核", "assigned": "待核对领取", "claimed": "本机已领取"}
ACTIONS = {
    "review": ("approve-slice", "审核通过并领取", "reject-slice", "驳回重切"),
    "assigned": ("claim-print", "核对并领取", "return-print", "退回待分派"),
    "claimed": ("print", "登记已开打", "return-print", "退回待分派"),
}


def digest(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def launch(studio, file):
    # Pass exactly one file. Never include a printer, dispatch or start option.
    exe = Path(studio).resolve(strict=True)
    with pc.studio_environment():
        subprocess.Popen([str(exe), str(file.resolve(strict=True))], cwd=exe.parent,
                         stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


class Station:
    def __init__(self, cfg, updates):
        self.cfg, self.updates = cfg, updates
        self.url = cfg["site"].rstrip("/") + "/api/v1/node/prints"
        self.commands = Queue()
        self.done = Event()
        self.ready = Event()
        self.denied = Event()
        self.files = {}
        self.opened = {}
        self.jobs = []
        self.name = ""

    def __enter__(self):
        self.temp = tempfile.TemporaryDirectory(prefix="print3d-studio-", ignore_cleanup_errors=True)
        self.folder = Path(self.temp.name)
        self.worker = Thread(target=copy_context().run, args=(self.run,), daemon=True)
        self.worker.start()
        return self

    def __exit__(self, *_):
        self.done.set()
        self.commands.put(None)
        self.worker.join()
        self.temp.cleanup()

    def saved(self, key, source, task):
        # The slice worker removes its work directory immediately on return.
        path = self.folder / (uuid4().hex + ".gcode.3mf")
        shutil.copyfile(source, path)
        self.commands.put(("saved", (key, task), path))

    def send(self, message="", focus=None):
        opened = [j["key"] for j in self.jobs if self.opened.get(j["key"]) == j["revision"]]
        self.updates.put(("station", self.name, self.jobs, opened, message, focus))

    def sync(self):
        data = pc.call(self.url, self.cfg["token"], timeout=12)
        jobs = data["jobs"]
        for job in jobs:
            if (not re.fullmatch("[a-z0-9-]{1,80}", job["id"]) or
                    not re.fullmatch(r"[0-9a-f]{40}\.(3mf|gcode)", job["key"]) or
                    type(job["revision"]) is not int or job["state"] not in STATES):
                raise ValueError("invalid print ticket")
        previous = {j["key"] for j in self.jobs}
        current = {j["key"] for j in jobs}
        for key in self.files.keys() - current:
            path, _ = self.files.pop(key)
            self.opened.pop(key, None)
            try:
                path.unlink(missing_ok=True)
            except OSError:
                pass  # Studio may still hold a read handle. Retry at session cleanup.
        changed = self.jobs != jobs or self.name != data["station"]
        self.name, self.jobs = data["station"], jobs
        self.ready.set()
        if changed:
            self.send(focus=next((j["key"] for j in jobs if j["key"] not in previous), None))

    def open_file(self, job, local=None):
        key = job["key"]
        self.opened.pop(key, None)
        cached = self.files.get(key)
        if local:
            path = local
        elif cached and cached[0].is_file() and digest(cached[0]) == cached[1]:
            path = cached[0]
        else:
            last_sync = time.monotonic()

            def progress(text, force):
                nonlocal last_sync
                if time.monotonic() - last_sync >= 30:
                    self.sync()
                    last_sync = time.monotonic()
                if self.done.is_set() or job not in self.jobs:
                    raise InterruptedError()
                self.send(text.replace("模型", "切片"))
            suffix = ".gcode.3mf" if key.endswith(".3mf") else ".gcode"
            path = self.folder / (uuid4().hex + suffix)
            self.send("正在从 S3C 获取当前切片…")
            url = self.url + "/" + job["id"] + "/file?revision=" + str(job["revision"])
            try:
                pc.download_model(url, self.cfg["token"], path, progress)
                # Another operator could have replaced or recalled it during a long download.
                self.sync()
                if job not in self.jobs or self.done.is_set():
                    raise InterruptedError()
            except Exception:
                path.unlink(missing_ok=True)
                raise
        if path.suffix == ".3mf":
            with ZipFile(path) as archive:
                if not any(e.filename.lower().endswith(".gcode") and e.file_size for e in archive.infolist()):
                    raise ValueError("missing toolpath")
        if path.name.startswith(job["id"] + "-"):
            display = path
        else:
            display = path.with_name(job["id"] + "-" + key[:10] + "-" + path.name[:6] +
                                     (".gcode.3mf" if path.suffix == ".3mf" else ".gcode"))
            path.replace(display)
        self.files[key] = (display, digest(display))
        launch(self.cfg["studio"], display)
        self.opened[key] = job["revision"]
        self.send("已请求 Studio 打开 " + display.name + "，请核对实际预览。", key)

    def handle(self, command):
        action, job, note = command
        if action == "saved":
            (key, task), local = job, note
            # A lost final upload acknowledgement may have no key. Use the
            # server-authorized inbox rather than guessing from the filename.
            item = next((j for j in self.jobs if j["state"] == "review" and j.get("task") == task
                         and (not key or j["key"] == key)), None)
            if item:
                self.open_file(item, local)
            else:
                local.unlink(missing_ok=True)
                self.send("切片已回传，请在打印任务中打开当前版本。")
            return
        if job not in self.jobs:
            self.send("任务已变化，请重新核对。")
            return
        if action == "open":
            self.open_file(job)
            return
        accept, _, decline, _ = ACTIONS[job["state"]]
        if action not in (accept, decline):
            raise ValueError("invalid action")
        key = job["key"]
        if action == accept:
            if self.opened.get(key) != job["revision"] or key not in self.files:
                self.send("请先在 Studio 打开本次切片。")
                return
            path, expected = self.files[key]
            if not path.is_file() or digest(path) != expected:
                self.opened.pop(key, None)
                self.send("本地切片有变动，已停止提交。请重新打开远端原件并核对。")
                return
        pc.call(self.url + "/" + job["id"] + "/" + action, self.cfg["token"],
                dict(key=key, revision=job["revision"], confirmed=True, note=note), timeout=20)
        self.sync()
        if action in ("approve-slice", "claim-print"):
            claimed = next((j for j in self.jobs if j["key"] == key and j["state"] == "claimed"), None)
            if claimed:
                self.opened[key] = claimed["revision"]
                self.send("本机已领取。请先确认设备空闲、已清床，再在 Studio 手动开打并登记。", key)
                return
        self.send("现场操作已登记。")

    def run(self):
        command = None
        reconnecting = False
        while not self.done.is_set():
            synced = False
            try:
                self.sync()
                synced = True
                if reconnecting:
                    self.send("已重新连接，请核对任务状态。")
                    reconnecting = False
                if command:
                    self.handle(command)
            except Exception as exc:
                node_log.record("runtime", "现场打印操作未确认", failed=True, result=pc.error_label(exc))
                if not synced:
                    reconnecting = True
                    self.opened.clear()
                    if isinstance(exc, HTTPError) and exc.code == 403:
                        self.denied.set()
                    if not self.ready.is_set():
                        self.updates.put("正在等待现场打印服务连接 · " + pc.error_label(exc))
                if not synced and command and command[0] == "saved":
                    self.send("切片已回传，正在等待连接恢复后打开预览。")
                    self.done.wait(10)
                    continue
                if isinstance(exc, HTTPError) and exc.code in (403, 409):
                    self.opened.clear()
                    self.send("任务、授权或检测状态已变化。请刷新核对，切勿重复开打。")
                elif command and command[0] in ("open", "saved"):
                    self.send("未能打开预览，请检查网络和 Studio 路径后重新打开。")
                else:
                    self.send("同步未确认，请核对管理端状态，切勿重复开打。")
            try:
                command = self.commands.get(timeout=10)
            except Empty:
                command = None
