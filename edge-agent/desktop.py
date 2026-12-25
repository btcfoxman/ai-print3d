"""Print3D desktop node. Configuration and local checks never claim a job."""
import io
import json
import hashlib
import os
from pathlib import Path
from queue import SimpleQueue
import sys
import tempfile
from threading import Event, Thread
import tkinter as tk
from tkinter import filedialog, messagebox, simpledialog, ttk
from urllib.error import HTTPError

import workshop as pc
import model_cache
from print_station import Station, ACTIONS, STATES
import node_log
import node_update


def read_settings(path):
    try:
        cfg = json.loads(path.read_text("utf-8-sig"))
    except json.JSONDecodeError as exc:
        raise ValueError(f"JSON 第 {exc.lineno} 行，第 {exc.colno} 列格式错误。路径请用正斜杠。") from None
    except (OSError, UnicodeError):
        raise ValueError("无法读取配置。请选择 UTF-8 格式的 node.json。") from None
    if not isinstance(cfg, dict) or not all(isinstance(v, str) for v in cfg.values()):
        raise ValueError("请导入原节点的 node.json，配置项需为文本。")
    return cfg


def save_settings(path, cfg):
    path.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.NamedTemporaryFile(dir=path.parent, delete=False, mode="w", encoding="utf-8") as out:
        temp = Path(out.name)
        json.dump(cfg, out, ensure_ascii=False, indent=2)
    try:
        temp.replace(path)
    finally:
        temp.unlink(missing_ok=True)


def serve(cfg, stop, updates, config):
    try:
        with pc.listening(cfg, updates.put), Station(cfg, updates) as station:
            updates.put(("station-queue", station.commands))
            handoff = poll_tasks(cfg, stop, updates, config, station)
        if handoff:
            updates.put(("restarted",))
    finally:
        updates.put(None)


def poll_tasks(cfg, stop, updates, config, station):
    while not stop.is_set():
        try:
            if station.denied.is_set():
                updates.put("节点令牌被拒绝，请核对站点、令牌和节点启用状态。")
                break
            if not station.ready.wait(2) or stop.is_set():
                continue
            task = pc.call(cfg["site"].rstrip("/") + "/api/v1/node/claim", cfg["token"], {"studio": True})
            if task.get("upgrade"):
                try:
                    return node_update.activate(task["upgrade"], cfg, stop, updates.put,
                                                ["--resume", "--config", str(config.resolve())])
                except Exception as exc:
                    node_log.record("runtime", "节点更新失败", failed=True, result=pc.error_label(exc))
                    updates.put("更新失败，已暂停接单 · " + pc.error_label(exc) + " · 60 秒后重试")
                    stop.wait(60)
                    continue
            if task:
                updates.put("正在执行任务 #" + str(task["id"]))
                refine = task["step"] == "refine" and task.get("inspection") != "check"

                def preview(section, title, pictures):
                    updates.put(("preview", section, title, pictures))

                if refine:
                    updates.put(("begin", task["id"]))
                ok = False
                try:
                    ok = pc.execute(cfg, task, updates.put, preview if refine else None, station.saved)
                finally:
                    if refine:
                        updates.put(("end", ok))
                updates.put("已回传，待人工审核" if ok else "任务失败，请在订单步骤中查看原因")
            else:
                updates.put("已连接 · 正在等待任务")
        except HTTPError as exc:
            if exc.code == 426:
                updates.put("请在管理端系统配置下载新版 Windows 节点。")
                break
            if exc.code == 403:
                updates.put("节点令牌被拒绝，请核对站点、令牌和节点启用状态。")
                break
            updates.put(f"站点返回 HTTP {exc.code}，10 秒后重试")
        except Exception as exc:
            updates.put(f"请求失败（{type(exc).__name__}），10 秒后重试")
        stop.wait(10)


class Desktop:
    def __init__(self, root, path):
        self.root, self.path = root, path
        self.purge_logs()
        self.running = False
        self.stop = Event()
        self.updates = SimpleQueue()
        self.fields, self.controls = {}, []
        root.title("Print3D  ·  生产节点  v" + node_update.VERSION)
        root.option_add("*Font", "{Microsoft YaHei UI} 10")
        root.protocol("WM_DELETE_WINDOW", self.close)
        root.columnconfigure(0, weight=1)
        panel = ttk.Frame(root, padding=(24, 18))
        panel.grid(sticky="nsew")
        panel.columnconfigure(1, weight=1)
        ttk.Label(panel, text="生产节点", font=("Microsoft YaHei UI", 16, "bold")).grid(row=0, column=0, sticky="w")
        ttk.Label(panel, text="v" + node_update.VERSION, foreground="#006963").grid(row=0, column=1, sticky="w")
        importer = ttk.Button(panel, text="导入旧配置", command=self.import_config)
        importer.grid(row=0, column=2)
        self.controls.append(importer)
        defaults = read_settings(pc.ROOT / "node.example.json")
        notice = "请先填写或导入配置。接单期间屏幕保持常亮，脱敏日志自动同步到本站。"
        if path.is_file():
            try:
                defaults.update(read_settings(path))
                notice = "已读取本机配置。接单期间屏幕保持常亮，脱敏日志自动同步到本站。"
            except ValueError as exc:
                notice = str(exc)
        names = {"site": "站点地址", "token": "节点令牌", "ai": "AI 地址", "model": "模型名称",
                 "ai_key": "AI 密钥（可选）", **pc.FILES}
        for i, (key, label) in enumerate(names.items(), 1):
            gap = (15, 3) if key in ("site", "ai", "studio") else (3, 3)
            ttk.Label(panel, text=label).grid(row=i, column=0, sticky="w", padx=(0, 12), pady=gap)
            var = self.fields[key] = tk.StringVar(value=defaults.get(key, ""))
            box = ttk.Entry(panel, textvariable=var, width=44, show="*" if key in ("token", "ai_key") else "")
            box.grid(row=i, column=1, columnspan=1 if key in pc.FILES else 2, sticky="ew", pady=gap)
            self.controls.append(box)
            if key in pc.FILES:
                choose = ttk.Button(panel, text="选择文件", command=lambda k=key: self.choose(k))
                choose.grid(row=i, column=2, padx=(8, 0), pady=gap)
                self.controls.append(choose)
        self.profiles = {k:v for k,v in defaults.items() if k.startswith("wall_profile_")}
        self.wall = tk.StringVar(value=defaults.get("wall_mm","1"))
        self.profile = self.profile_key()
        self.wall.set(self.profiles.get(self.profile,self.wall.get()))
        ttk.Label(panel,text="薄壁阈值 (mm)").grid(row=10,column=0,sticky="w",pady=5)
        wall = ttk.Entry(panel,textvariable=self.wall,width=10)
        wall.grid(row=10,column=1,sticky="w")
        self.controls.append(wall)
        ttk.Label(panel,text="按打印机、喷嘴和耗材预设保存").grid(row=10,column=2,sticky="e")
        for key in ("machine","filament"):
            self.fields[key].trace_add("write", self.switch_profile)
        ttk.Label(panel, text="模型缓存上限 (GB)").grid(row=11, column=0, sticky="w", pady=5)
        self.cache_gb = tk.StringVar(value=defaults.get("cache_gb", model_cache.DEFAULT_GB))
        size = ttk.Entry(panel, textvariable=self.cache_gb, width=10)
        size.grid(row=11, column=1, sticky="w")
        self.cache_info = tk.StringVar()
        ttk.Label(panel, textvariable=self.cache_info).grid(row=11, column=1, sticky="w", padx=(94, 0))
        clear = ttk.Button(panel, text="清空模型缓存", command=self.clear_cache)
        clear.grid(row=11, column=2, sticky="e")
        self.controls.extend((size, clear))
        self.refresh_cache()
        self.status = tk.StringVar(value=notice)
        ttk.Label(panel, textvariable=self.status, wraplength=565, foreground="#006963").grid(
            row=12, columnspan=3, sticky="w", pady=(10, 8))
        toolbar = ttk.Frame(panel)
        toolbar.grid(row=13, columnspan=3, sticky="ew")
        for label, callback in (("检查配置", self.check), ("保存配置", self.save)):
            b = ttk.Button(toolbar, text=label, command=callback)
            b.pack(side="left", padx=(0, 6))
            self.controls.append(b)
        ttk.Button(toolbar, text="待补传", command=self.open_recovery).pack(side="left", padx=(0, 6))
        self.gallery = {}
        self.viewer = None
        self.preview_timer = None
        self.preview_button = ttk.Button(toolbar, text="精修预览", command=self.open_preview, state="disabled")
        self.preview_button.pack(side="left", padx=(0, 6))
        self.print_window = None
        self.print_queue = None
        self.print_jobs = []
        self.print_opened = []
        self.station_title = tk.StringVar()
        self.print_notice = tk.StringVar(value="启动节点后同步现场任务")
        self.print_button = ttk.Button(toolbar, text="打印任务", command=self.open_prints, state="disabled")
        self.print_button.pack(side="left", padx=(0, 6))
        self.toggle = ttk.Button(toolbar, text="启动节点", command=self.switch)
        self.toggle.pack(side="right")
        root.after(250, self.poll)

    def choose(self, key):
        path = filedialog.askopenfilename(title=pc.FILES[key], filetypes=[(pc.FILES[key], "*.exe" if key == "studio" else "*.json")])
        if path:
            self.fields[key].set(path)

    def import_config(self):
        path = filedialog.askopenfilename(title="选择原 edge-agent 目录的 node.json", filetypes=[("节点配置", "*.json")])
        if not path:
            return
        try:
            self.populate(read_settings(Path(path)))
        except ValueError as exc:
            self.status.set(str(exc))

    def profile_key(self):
        values=[]
        for k in ("machine","filament"):
            path=self.fields[k].get().strip()
            values.append(os.path.normcase(path))
            try:
                obj=json.loads(Path(path).read_text("utf-8-sig"))
                values.extend([obj.get("name"),obj.get("nozzle_diameter")])
            except (OSError,ValueError,AttributeError):
                pass
        return "wall_profile_"+hashlib.sha256(json.dumps(values).encode()).hexdigest()[:24]

    def switch_profile(self, *_):
        key=self.profile_key()
        if key != self.profile:
            if self.wall.get().strip():
                self.profiles[self.profile]=self.wall.get().strip()
            self.profile=key
            self.wall.set(self.profiles.get(key,"1"))

    def populate(self, cfg):
        for key, field in self.fields.items():
            field.set(cfg.get(key, ""))
        self.profiles = {k:v for k,v in cfg.items() if k.startswith("wall_profile_")}
        self.profile=self.profile_key()
        self.wall.set(self.profiles.get(self.profile,cfg.get("wall_mm","1")))
        self.cache_gb.set(cfg.get("cache_gb", model_cache.DEFAULT_GB))
        self.status.set("已导入。请核对站点和 AI 地址，再保存配置。")

    def values(self):
        cfg={k: v.get().strip() for k, v in self.fields.items()}
        wall=self.wall.get().strip() or "1"
        return dict(cfg, **self.profiles, wall_mm=wall, cache_gb=self.cache_gb.get().strip()) | {self.profile:wall}

    def check(self):
        errors = pc.issues(self.values())
        self.status.set("\n".join(errors) if errors else "本地检查通过 · 尚未连接站点或调用 AI")
        return not errors

    def refresh_cache(self):
        try:
            mib = model_cache.usage() / (1 << 20)
            self.cache_info.set(f"已用 {mib:.1f} MB · 0 关闭")
        except OSError:
            self.cache_info.set("缓存目录不可读")

    def clear_cache(self):
        if not messagebox.askyesno("清空模型缓存", "删除本机缓存的全部模型？云端原件和待补传文件会保留。"):
            return
        ok = model_cache.trim(0)
        self.refresh_cache()
        self.status.set("模型缓存已清空" if ok else "清理未完成，请检查缓存目录权限或文件占用")

    def save(self):
        cfg = self.values()
        try:
            limit = model_cache.capacity(cfg)
            save_settings(self.path, cfg)
        except ValueError as exc:
            self.status.set(str(exc))
            return False
        except OSError:
            self.status.set("无法保存，请确认当前用户可写入本机配置目录。")
            return False
        trimmed = model_cache.trim(limit)
        self.refresh_cache()
        self.status.set("配置已保存到 " + str(self.path) if trimmed else "配置已保存，缓存清理未完成，请检查目录权限或文件占用")
        return True

    def open_recovery(self):
        pc.purge_recovery()
        try:
            folder = pc.recovery_dir()
            folder.mkdir(parents=True, exist_ok=True)
            os.startfile(folder)
        except OSError:
            self.status.set("无法打开待补传目录，请检查本地目录权限。")

    def purge_logs(self):
        pc.purge_recovery()
        if hasattr(self, "cache_info"):
            self.refresh_cache()
        if not getattr(self, "running", False):
            node_log.purge_idle()
        self.root.after(60000, self.purge_logs)

    def switch(self):
        if self.running:
            self.stop.set()
            self.status.set("等待当前请求或工单结束后停止。")
            self.toggle.configure(state="disabled")
            return
        if not self.check() or not self.save():
            return
        self.running = True
        self.stop.clear()
        self.status.set("正在连接站点…")
        self.toggle.configure(text="停止接单")
        for control in self.controls:
            control.configure(state="disabled")
        Thread(target=serve, args=(self.values(), self.stop, self.updates, self.path), daemon=True).start()

    def clear_preview(self):
        if self.preview_timer:
            self.root.after_cancel(self.preview_timer)
            self.preview_timer = None
        self.gallery.clear()
        self.photos = []
        self.preview_button.configure(state="disabled")
        if self.viewer:
            self.viewer.destroy()
            self.viewer = None

    def open_preview(self):
        if self.viewer:
            self.viewer.lift()
            return
        window = self.viewer = tk.Toplevel(self.root)
        window.title(f"精修预览 · PC #{self.preview_id}")
        window.resizable(False, False)
        frame = ttk.Frame(window, padding=14)
        frame.pack()
        ttk.Label(frame, textvariable=self.preview_status, foreground="#006963").pack(anchor="w")
        self.picker = ttk.Combobox(frame, state="readonly", width=56)
        self.picker.pack(fill="x", pady=8)
        self.picker.bind("<<ComboboxSelected>>", lambda _: self.draw_preview())
        self.preview_body = ttk.Frame(frame)
        self.preview_body.pack()
        self.page = tk.IntVar(value=1)
        bar = ttk.Frame(frame)
        bar.pack(fill="x", pady=(8, 0))
        ttk.Button(bar, text="上一组", command=lambda: self.draw_preview(-1)).pack(side="left")
        self.counter = ttk.Label(bar)
        self.counter.pack(side="left", padx=10)
        ttk.Button(bar, text="下一组", command=lambda: self.draw_preview(1)).pack(side="left")
        ttk.Label(bar, text="自动复核，无需操作").pack(side="right")
        def close():
            window.destroy()
            self.viewer = None
            self.photos = []
        window.protocol("WM_DELETE_WINDOW", close)
        self.update_picker()

    def update_picker(self):
        if self.viewer and self.gallery:
            self.picker.configure(values=[s for s, _ in self.gallery.values()])
            self.picker.current(len(self.gallery) - 1)
            self.draw_preview()

    def draw_preview(self, change=0):
        # Only model renders enter the window. No photos or previews written to disk.
        section = list(self.gallery)[self.picker.current()]
        _, pictures = self.gallery[section]
        columns = 1 if section in ("detail", "evidence") else 2
        pages = (len(pictures) + columns - 1) // columns
        page = (self.page.get() - 1 + change) % pages if change else 0
        self.page.set(page + 1)
        self.counter.configure(text=f"{page+1} / {pages}")
        for widget in self.preview_body.winfo_children():
            widget.destroy()
        self.photos = []
        width = min(960, self.root.winfo_screenwidth() - 100) // columns
        height = min(540, self.root.winfo_screenheight() - 235)
        for i, (caption, img) in enumerate(pictures[page*columns:(page+1)*columns]):
            picture = img.copy()
            picture.thumbnail((width, height))
            buffer = io.BytesIO()
            picture.save(buffer, format="PNG")
            photo = tk.PhotoImage(data=buffer.getvalue(), format="png")
            self.photos.append(photo)
            ttk.Label(self.preview_body, text=caption).grid(row=0, column=i, pady=(0, 6))
            ttk.Label(self.preview_body, image=photo).grid(row=1, column=i, padx=2)

    def preview_event(self, event):
        if event[0] == "begin":
            self.clear_preview()
            self.preview_timer = self.root.after(86400000, self.clear_preview)
            self.preview_id = event[1]
            self.preview_status = tk.StringVar(value="处理中 · 仅供查看，以回传结果为准")
        elif event[0] == "preview":
            _, section, title, pictures = event
            self.gallery.pop(section, None)
            self.gallery[section] = (title, pictures)
            self.preview_button.configure(state="normal")
            self.update_picker()
        elif event[0] == "end":
            self.preview_status.set("已回传 · 请在管理端审核成品" if event[1] else "本次未确认回传，候选不可用于生产")
            if "final" in self.gallery:
                self.gallery["final"] = ("成品 STL · 已回传" if event[1] else "成品 STL · 回传未确认",
                                         self.gallery["final"][1])
            self.update_picker()

    def open_prints(self):
        if not self.print_window or not self.print_window.winfo_exists():
            window = self.print_window = tk.Toplevel(self.root)
            window.protocol("WM_DELETE_WINDOW", window.withdraw)
            panel = ttk.Frame(window, padding=18)
            panel.pack(fill="both", expand=True)
            ttk.Label(panel, textvariable=self.station_title,
                      font=("Microsoft YaHei UI", 13, "bold")).pack(anchor="w")
            self.print_picker = ttk.Combobox(panel, state="readonly", width=66)
            self.print_picker.pack(fill="x", pady=12)
            self.print_picker.bind("<<ComboboxSelected>>", lambda _: self.select_job())
            ttk.Label(panel, wraplength=540, text="请在拓竹 Studio 核对订单号、切片编号、机型、耗材、首层和支撑。"
                      "领取后由现场人员手动开打。退回或重做后请关闭旧预览。").pack(anchor="w")
            buttons = ttk.Frame(panel)
            buttons.pack(fill="x", pady=12)
            self.print_actions = []
            for index, label in enumerate(("打开 Studio 预览", "审核通过并领取", "退回待分派")):
                button = ttk.Button(buttons, text=label, command=lambda i=index: self.print_command(i))
                button.pack(side="left", padx=(0, 8))
                self.print_actions.append(button)
            ttk.Label(panel, textvariable=self.print_notice, wraplength=540, foreground="#006963").pack(anchor="w")
        self.print_window.deiconify()
        self.print_window.lift()
        self.render_jobs()

    def render_jobs(self, focus=None):
        self.print_button.configure(text=f"打印任务 ({len(self.print_jobs)})")
        if not self.print_window or not self.print_window.winfo_exists():
            return
        self.station_title.set(self.station_label + "  ·  现场审核与打印")
        self.print_window.title(self.station_title.get())
        labels = [f"{STATES[j['state']]}  ·  {j['people']} 人  ·  {j['id']}  ·  {j['key'][:10]}"
                  for j in self.print_jobs]
        before = self.print_picker.get()
        self.print_picker.configure(values=labels)
        if labels:
            index = next((i for i, j in enumerate(self.print_jobs) if j["key"] == focus),
                         labels.index(before) if before in labels else 0)
            self.print_picker.current(index)
        else:
            self.print_picker.set("暂无现场任务")
        self.print_controls()

    def selected_print(self):
        i = self.print_picker.current()
        if self.print_queue and not self.stop.is_set() and 0 <= i < len(self.print_jobs):
            return self.print_jobs[i]

    def select_job(self):
        self.print_notice.set("请核对当前订单和切片编号。")
        self.print_controls()

    def print_controls(self):
        job = self.selected_print()
        for button in self.print_actions:
            button.configure(state="normal" if job else "disabled")
        if job:
            _, yes, _, no = ACTIONS[job["state"]]
            self.print_actions[1].configure(text=yes, state="normal" if job["key"] in self.print_opened else "disabled")
            self.print_actions[2].configure(text=no)

    def print_command(self, index):
        job = self.selected_print()
        if not job:
            return
        accept, yes, decline, no = ACTIONS[job["state"]]
        action = ("open", accept, decline)[index]
        title = "订单 " + job["id"] + " · 切片 " + job["key"][:10]
        note = ""
        if index == 1:
            prompt = ("已在 Studio 手动开打这份切片？只登记已发生的开打，不会发送打印指令。"
                      if action == "print" else "已在 Studio 逐层核对当前切片并确认通过？将由本机领取，不适合本机时可退回。")
            if not messagebox.askyesno(yes, title + "\n" + prompt, parent=self.print_window):
                return
        if index == 2:
            note = simpledialog.askstring(no, title + "\n确认尚未开打，请填写原因（1–200 字）", parent=self.print_window)
            if note is None:
                return
            note = note.strip()
            if not 1 <= len(note) <= 200:
                self.print_notice.set("请填写 1–200 字原因")
                return
        # Modal dialogs can process an incoming assignment while open.
        if self.selected_print() != job:
            self.print_notice.set("任务已变化，请重新核对。")
            return
        self.print_notice.set("正在处理…")
        for button in self.print_actions:
            button.configure(state="disabled")
        self.print_queue.put((action, job, note))

    def station_event(self, msg):
        if msg[0] == "station-queue":
            self.print_queue = msg[1]
            self.station_label = "正在连接"
            self.print_notice.set("正在同步现场任务…")
            self.print_button.configure(state="normal")
            return
        _, name, self.print_jobs, self.print_opened, message, focus = msg
        self.station_label = "PC-" + name if name else "正在连接"
        if message:
            self.print_notice.set(message)
        elif focus:
            self.print_notice.set("请打开当前切片，完成现场核对。")
        else:
            self.print_notice.set("请核对当前订单和切片编号。" if self.print_jobs else "暂无现场任务")
        if focus:
            self.open_prints()
        self.render_jobs(focus)

    def poll(self):
        while not self.updates.empty():
            msg = self.updates.get()
            if msg == ("restarted",):
                self.root.destroy()
                return
            if isinstance(msg, tuple):
                try:
                    if msg[0] in ("station-queue", "station"):
                        self.station_event(msg)
                    else:
                        self.preview_event(msg)
                except (tk.TclError, ValueError, OSError):
                    self.status.set("本机预览不可用，任务继续执行")
                continue
            if msg is not None:
                self.status.set(msg)
                continue
            self.running = False
            self.print_queue = None
            self.print_jobs = []
            self.print_opened = []
            self.print_button.configure(state="disabled", text="打印任务")
            if self.print_window and self.print_window.winfo_exists():
                self.print_window.destroy()
            self.refresh_cache()
            self.clear_preview()
            if self.stop.is_set():
                self.status.set("已停止接单")
            self.toggle.configure(text="启动节点", state="normal")
            for control in self.controls:
                control.configure(state="normal")
        self.root.after(250, self.poll)

    def close(self):
        if self.running:
            if not self.stop.is_set():
                self.switch()
            messagebox.showinfo("正在停止", "请等当前任务结束后再关闭。")
            return
        self.root.destroy()


def self_test(root):
    # Exercise the frozen program, including dynamically imported mesh and font libraries.
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp)
        # Upgrade self-tests run in a separate process. Never trim the operator's cache.
        os.environ["LOCALAPPDATA"] = tmp
        config = work / "node.json"
        ui = Desktop(root, config)
        root.update()
        assert not ui.check() and not config.exists()
        ticket = dict(id="a"*28, key="b"*40+".3mf", state="review", people=2, revision=1)
        ui.station_event(("station-queue", SimpleQueue()))
        ui.station_event(("station", "fixture", [ticket], [], "", ticket["key"]))
        root.update()
        assert ui.print_actions[1].instate(["disabled"])
        ui.station_event(("station", "fixture", [ticket], [ticket["key"]], "", None))
        assert ui.print_actions[1].instate(["!disabled"])
        ui.station_event(("station", "fixture", [dict(ticket, state="claimed")], [], "", None))
        assert ui.print_actions[1].cget("text") == "登记已开打"
        ui.print_window.destroy()
        cfg = ui.values()
        cfg.update(site="http://127.0.0.1:1", token="a" * 64, model="fixture")
        cfg.update({k: str(pc.ROOT / "node.example.json") for k in pc.FILES})
        cfg.pop("cache_gb")
        ui.populate(cfg)
        assert ui.cache_gb.get() == "2"
        ui.cache_gb.set("0.5")
        ui.wall.set("1.25")
        ui.fields["filament"].set("other.json")
        assert ui.wall.get()=="1"
        ui.fields["filament"].set(cfg["filament"])
        assert ui.wall.get()=="1.25"
        cfg=ui.values()
        assert ui.check() and ui.save() and pc.config(config) == cfg
        journal = node_log.Journal(cfg, work / "test.sqlite3")
        try:
            journal.append("runtime", "离线自检")
            assert journal.flush(lambda batch: {"ok": batch[0]["title"] == "离线自检"})
        finally:
            journal.db.close()
        source = work / "sample.glb"
        # GLB is Y-up, unlike the usual Z-up print model.
        pc.tm.creation.box([10, 100, 12]).export(source)
        cache = model_cache.ModelCache(cfg)
        assert cache.limit == 512 << 20
        key = "a" * 40 + ".glb"
        cache.store(key, source)
        with (work / "reused.glb").open("xb") as out:
            assert cache.restore(key, source.stat().st_size, out)
        assert model_cache.usage() == source.stat().st_size
        ui.cache_gb.set("0")
        assert ui.save() and model_cache.usage() == 0
        mesh, up = pc.load_model(source)
        target = work / "output.stl"
        pc.refine(mesh, up, dict(engraving="星光 A", people=1),
                  dict(weld_digits=7, smooth_passes=0, pedestal="absent"), target)
        assert target.stat().st_size > 84
        stats=pc.print_check.inspect_file(target,1,count=2000)
        assert not stats["blocked"] and stats["crossings"]==0
        from surface import Camera
        from portrait import messages
        model, _ = pc.load_model(target)
        img, _ = Camera.overview(model, 0).render(model)
        assert messages("fixture", {}, [("render", img)])[1]["content"][-1]["type"]=="image_url"
        ui.preview_event(("begin", 123))
        ui.preview_event(("preview", "overview", "全貌", [("前", img), ("后", img)]))
        ui.open_preview()
        assert len(ui.photos) == 2
        ui.preview_event(("preview", "final", "成品", [("前", img), ("后", img)]))
        ui.preview_event(("end", True))
        assert "已回传" in ui.picker.get()
        ui.clear_preview()
        assert not ui.gallery and not ui.viewer
        root.destroy()


if __name__ == "__main__":
    testing = "--self-test" in sys.argv
    try:
        if not testing and "--resume" not in sys.argv and node_update.redirect():
            sys.exit(0)
        window = tk.Tk()
        if testing:
            self_test(window)
        else:
            node_update.prune_cache()
            config_path = node_update.home() / "node.json"
            if "--resume" in sys.argv and "--config" in sys.argv:
                config_path = Path(sys.argv[sys.argv.index("--config") + 1])
            ui = Desktop(window, config_path)
            if "--resume" in sys.argv:
                window.after(300, ui.switch)
            window.mainloop()
    except Exception:
        if testing:
            import traceback
            Path("self-test-error.txt").write_text(traceback.format_exc(), encoding="utf-8")
            sys.exit(1)
        raise
