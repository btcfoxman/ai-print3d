"""Outbound-only Print3D workstation. No printer access or machine commands."""
import argparse
from contextlib import contextmanager
from threading import Lock
from datetime import datetime
from http.client import IncompleteRead
import json
import os
import re
import shutil
import ssl
from pathlib import Path
import subprocess
import sys
import tempfile
import time
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode, urlsplit
from urllib.request import Request, build_opener, HTTPRedirectHandler
from zipfile import ZipFile

import trimesh as tm
import ai_meter
import model_cache
import node_log
import node_update
import portrait
import print_check
from node_log import record
from pedestal import measure, accepted_cut, UncertainBase
from prepare import PRODUCTS, QR_DEPTH_MM, QR_SIDE_MM, has_qr_recess, load_model, prepare, qr_cutter

ROOT = Path(__file__).resolve().parent
QR_DESCRIPTION = f"底面二维码方槽 {QR_SIDE_MM:g}×{QR_SIDE_MM:g} mm，深 {QR_DEPTH_MM:g} mm"
LIMIT = 256 << 20
MIN_PART = 128 << 10
MAX_PART = 1 << 20
TRANSIENT = (408, 429, 500, 502, 503, 504)
NETWORK_ERRORS = (TimeoutError, ConnectionError, IncompleteRead, URLError, ssl.SSLEOFError)
SCHEMA = {
    "refine": {"weld_digits": [5, 6, 7, 8], "smooth_passes": [0, 1, 2, 3]},
    "slice": {"layer_height": [0.12, 0.16, 0.2], "wall_loops": [2, 3, 4],
              "sparse_infill_density": ["8%", "10%", "12%", "15%"], "enable_support": ["1"]},
}
PROMPT = {
    "refine": "Choose vertex welding precision and Taubin smoothing passes before fixing normals, filling small holes and fusing a fixed engraved QR base. Keep fine faces. Prefer 7 and 0 if uncertain.",
    "slice": "Select print process parameters for an upright detailed FDM figurine on the configured Bambu X2D. Prefer 0.16 mm, 3 walls and 10% for balance. Preserve supports."
}


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, *args):
        return None


def call(url, secret, body=None, *, timeout=180):
    binary = isinstance(body, bytes)
    headers = {"Content-Type": "application/octet-stream" if binary else "application/json"}
    path = urlsplit(url).path
    if (path.endswith("/api/v1/node/prints") or "/api/v1/node/prints/" in path or
            "/api/v1/node/tasks/" in path) and not path.endswith("/chat/completions"):
        headers.update(node_update.identity())
    if url.endswith("/api/v1/node/claim"):
        headers.update(node_update.identity())
        if body and body.get("studio"):
            headers["X-Print3D-Studio"] = "1"
        headers["X-Print3D-Direct-Output"] = "1"
        headers["X-Print3D-Inspection"] = "1"
        headers["X-Print3D-Rounds"] = "1"
        headers["X-Print3D-Vision"] = "1"
        headers["X-Print3D-Auto-Base"] = "1"
        headers["X-Print3D-External-Input"] = "1"
    if secret:
        headers["Authorization"] = "Bearer " + secret
    ai = url.endswith("/chat/completions")
    budget = ai_meter.active.get() if ai else None
    meter = {}
    if budget:
        body = budget.before(body)
    data = body if binary or body is None else json.dumps(body).encode()
    op = urlsplit(url).path.rsplit("/",1)[-1]
    if "/api/v1/node/versions/" in url:
        op = "versions/" + op
    category = "ai" if ai else ("poll" if op in ("claim", "prints") else "request")
    title = "POST /chat/completions" if ai else ("GET " if data is None else "POST ") + "/node/" + op
    started = time.monotonic()
    status, result, failed, task_id = 0, None, True, None
    try:
        with build_opener(NoRedirect).open(Request(url, data, headers), timeout=timeout) as reply:
            status = reply.status
            if ai:
                ai_meter.identify(meter, url, getattr(reply, "headers", None))
            raw = reply.read(1 << 20)
            if ai:
                result = raw.decode("utf8", "replace")
            value = json.loads(raw)
            if ai:
                meter.update(ai_meter.usage(value, getattr(reply, "headers", {})))
            if ai and isinstance(value, dict) and value.get("choices"):
                # Preserve the actual decision even if vendor metadata is very large.
                try:
                    result = {"content": value["choices"][0]["message"]["content"],
                              "model": value.get("model"), "usage": value.get("usage")}
                except (KeyError, TypeError, IndexError):
                    pass
            if op=="claim" and value:
                task_id = value.get("id")
                category, result = "request", value.get("step")
            if op in ("source","reference","file"):
                result = {"bytes":value.get("size")}
            failed = False
            return value
    except Exception as exc:
        status = getattr(exc, "code", status)
        if ai and isinstance(exc, HTTPError):
            ai_meter.identify(meter, url, exc.headers)
            try:
                result = exc.read(4096).decode("utf8", "replace")
            except Exception:
                pass
        result = result or error_label(exc)
        raise
    finally:
        request = body if ai else ({"bytes":len(body)} if binary else None)
        if ai and isinstance(body,dict) and any(isinstance(m,dict) and isinstance(m.get("content"),list) for m in body.get("messages",[])):
            # Do not persist data URIs, image bytes or error responses echoing inputs.
            request = dict(body, messages=[dict(m,content=[
                p if p.get("type")=="text" else {"type":"image (omitted)"} for p in m["content"]
            ]) if isinstance(m.get("content"),list) else m for m in body["messages"]])
            if failed or not isinstance(result,dict) or re.search(r"(?i)data:|[a-z0-9+/]{128}",str(result)):
                result = "视觉响应已隐藏"
        if budget:
            budget.charge(meter)
        record(category, title, task=task_id, request=request, result=result, status=status,meter=meter,
               elapsed=time.monotonic()-started, failed=failed)


def listening(cfg, notify=print):
    if not model_cache.trim(model_cache.capacity(cfg)):
        notify("模型缓存清理失败，请检查磁盘权限或是否已启动其他节点")
    def send(batch):
        # Use a separate transport so log delivery never logs itself.
        request = Request(cfg["site"].rstrip("/") + "/api/v1/node/logs",
                          json.dumps(batch, ensure_ascii=False).encode(), {"Content-Type":"application/json",
                          "Authorization":"Bearer " + cfg["token"]})
        with build_opener(NoRedirect).open(request, timeout=8) as reply:
            return json.loads(reply.read(4096))

    def reconcile(targets):
        return ai_meter.statement(build_opener(NoRedirect), cfg["ai_key"], targets)

    enabled = cfg.get("ai_key") and ai_meter.is_aiid(cfg.get("ai", "").rstrip("/") + "/chat/completions")
    return node_log.session(cfg, send, notify, reconcile if enabled else None)


class DownloadError(Exception):
    """Only local, non-sensitive diagnostics are safe to report to the site."""


def error_label(exc):
    if isinstance(exc, HTTPError):
        return "HTTP " + str(exc.code)
    if isinstance(exc, URLError):
        exc = exc.reason
    return "网络超时" if isinstance(exc, TimeoutError) else type(exc).__name__


def transient_error(exc):
    if isinstance(exc, HTTPError):
        return exc.code in TRANSIENT
    if isinstance(exc, URLError):
        exc = exc.reason
    return isinstance(exc, (TimeoutError, ConnectionError, IncompleteRead, ssl.SSLEOFError))


def post_report(route, token, message, failed):
    # A failure report is the last opportunity to release an unfinished task.
    retries = 3 if failed else 1
    for attempt in range(retries + 1):
        try:
            call(route + "report", token, {"message":message, "failed":failed}, timeout=15)
            return
        except NETWORK_ERRORS as exc:
            if not transient_error(exc):
                raise
            if attempt == retries:
                if failed:
                    raise
                # The durable diagnostic log still records missed progress.
                return
            time.sleep(2 ** attempt)


def response_span(reply, offset, end, total):
    length = reply.headers.get("Content-Length")
    if reply.headers.get("Content-Encoding", "identity") != "identity":
        raise DownloadError("模型下载响应编码异常")
    if reply.status == 206:
        match = re.fullmatch(r"bytes (\d+)-(\d+)/(\d+)", reply.headers.get("Content-Range", ""))
        if not match:
            raise DownloadError("模型分段响应缺少有效范围")
        start, last, size = map(int, match.groups())
        if start != offset or last != min(end, size) - 1 or last < start:
            raise DownloadError("模型分段位置不匹配")
    elif reply.status == 200 and length and length.isdecimal():
        # Some proxies ignore Range. A complete reply must never be appended.
        size = int(length)
        start, last = 0, size - 1
    else:
        raise DownloadError("模型下载未返回文件长度或分段信息")
    if not 0 < size <= LIMIT or (total is not None and total != size):
        raise DownloadError("模型文件大小异常或已变化")
    if length is not None and length != str(last - start + 1):
        raise DownloadError("模型分段长度不匹配")
    return start, last + 1, size


def get_source(url, secret):
    # Only the first-party control request receives the workshop credential.
    return signed_request(call(url, secret, timeout=20), "GET")


def signed_request(grant, method):
    try:
        parts = urlsplit(grant["url"])
        size = grant["size"]
        expires = datetime.fromisoformat(grant["expires_at"]).timestamp()
        if (grant["method"] != method or parts.scheme != "https" or not parts.hostname or
                parts.username is not None or parts.fragment or type(size) is not int or
                not 0 < size <= LIMIT or expires <= time.time()):
            raise ValueError()
        headers = {}
        for name, values in (grant.get("headers") or {}).items():
            if (name.lower() in ("authorization", "cookie", "host", "range", "proxy-authorization",
                                 "accept-encoding", "connection", "content-length") or
                    not isinstance(values, list) or not all(isinstance(x, str) for x in values)):
                raise ValueError()
            headers[name] = ", ".join(values)
        return grant["url"], headers, size, expires
    except (KeyError, ValueError, TypeError, AttributeError, OverflowError) as exc:
        raise DownloadError("S3 外链无效或已过期，请检查工作站时间") from exc


DOWNLOAD_PART = 8 << 20
CHECKPOINT_BYTES = 4 << 20


def download_model(url, secret, output, progress, *, cache=None, key=None):
    # Authorization is task-specific. Reusable bytes are scoped to the immutable
    # model key, not the signed URL or the task that originally downloaded them.
    opener = build_opener(NoRedirect)
    total = None
    expires = retries = saved = high_water = 0
    can_save = False
    last_progress = last_save = started_at = time.monotonic()
    initial = 0

    def checkpoint():
        nonlocal saved, can_save, last_save
        position = dest.tell()
        if can_save and saved < position < total:
            dest.flush()
            can_save = cache.checkpoint(key, total, output, saved)
            if can_save:
                saved = position
                last_save = time.monotonic()

    def report(now):
        nonlocal last_progress
        pos = dest.tell()
        mib = 1 << 20
        speed = max(0, pos - initial) / max(0.1, now - started_at)
        text = f"正在下载模型 · {pos * 100 // total}% · {pos / mib:.1f}/{total / mib:.1f} MiB"
        if speed and pos < total:
            left = int((total - pos) / speed)
            text += f" · {speed / 1024:.0f} KiB/s · 预计剩余 {left // 60}分{left % 60:02d}秒"
        progress(text, False)
        last_progress = now

    with output.open("xb") as dest:
        try:
            while total is None or dest.tell() < total:
                authorizing = expires <= time.time() + 30
                try:
                    if authorizing:
                        target, headers, size, expires = get_source(url, secret)
                        if total is not None and size is not None and size != total:
                            raise DownloadError("S3 续传文件大小已变化")
                        if total is None and cache:
                            if cache.restore(key, size, dest):
                                return True
                            can_save = bool(cache.identity(key) and size and size <= cache.limit)
                            if can_save:
                                initial = high_water = saved = cache.resume(key, size, dest)
                                if saved:
                                    progress(f"已校验下载断点 · 从 {saved / (1 << 20):.1f} MiB 继续下载", True)
                        total = size or total
                        authorizing = False
                    offset = dest.tell()
                    end = min(offset + DOWNLOAD_PART, total or LIMIT)
                    request = Request(target, headers={**headers, "Accept-Encoding": "identity",
                                                       "Range": f"bytes={offset}-{end - 1}"})
                    started = time.monotonic()
                    with opener.open(request, timeout=20) as reply:
                        start, stop, total = response_span(reply, offset, end, total)
                        if start != offset:
                            # A proxy ignored Range. A full response must replace, never append.
                            dest.seek(0)
                            dest.truncate()
                            initial = 0
                            started_at = started
                        while dest.tell() < stop:
                            # Keep healthy streams open, even on very slow links.
                            chunk = reply.read1(min(65536, stop - dest.tell()))
                            if not chunk:
                                raise ConnectionError("short read")
                            dest.write(chunk)
                            now = time.monotonic()
                            if can_save and (dest.tell() - saved >= CHECKPOINT_BYTES or now - last_save >= 120):
                                checkpoint()
                            if now - last_progress >= 3 or dest.tell() == total:
                                report(now)
                    record("request", "GET S3", status=reply.status, elapsed=time.monotonic()-started,
                           request={"offset": offset, "end": end}, result={"received": dest.tell()-start, "size": total})
                    high_water = dest.tell()
                    retries = 0
                except NETWORK_ERRORS as exc:
                    if not authorizing:
                        record("request", "GET S3", status=getattr(exc, "code", 0), failed=True,
                               request={"offset": offset}, result=error_label(exc), elapsed=time.monotonic()-started)
                    if isinstance(exc, HTTPError):
                        exc.close()
                        if not authorizing and exc.code in (401, 403):
                            expires = 0
                        elif exc.code not in TRANSIENT:
                            where = "申请模型外链失败" if authorizing else "S3 下载模型失败"
                            raise DownloadError(where + " · " + error_label(exc)) from exc
                    # Only consecutive stalls count. Repeated 200 responses that
                    # die at the same offset cannot keep this loop alive.
                    if dest.tell() > high_water:
                        high_water = dest.tell()
                        retries = 0
                    detail = f"{error_label(exc)} · 已下载 {dest.tell() / (1 << 20):.1f} MiB"
                    if retries >= 3:
                        checkpoint()
                        hint = f" · 已保存 {saved / (1 << 20):.1f} MiB 断点" if saved else ""
                        raise DownloadError("下载模型失败 · " + detail + " · 连续 3 次重试无进展" + hint) from exc
                    retries += 1
                    progress(f"{detail} · 第 {retries}/3 次重试", True)
                    time.sleep(2 ** retries)
        finally:
            checkpoint()
    return False


def check_plan(step, plan, allowed=None):
    allowed = allowed or SCHEMA[step]
    if not isinstance(plan, dict) or plan.keys() != allowed.keys():
        raise ValueError("unexpected AI properties")
    for k, value in plan.items():
        if type(value) is not type(allowed[k][0]) or value not in allowed[k]:
            raise ValueError("invalid AI parameter")
    return plan


def plan_work(cfg, task, mesh, evidence=None):
    step = task["step"]
    metrics = {"faces": len(mesh.faces), "watertight": bool(mesh.is_watertight),
               "extents": mesh.extents.round(3).tolist(), "target_mm": PRODUCTS[task["people"]]["height"],
               "instruction": task["instruction"]}
    allowed = SCHEMA[step]
    system = PROMPT[step]
    if evidence is not None:
        metrics["pedestal"] = evidence
        allowed = dict(allowed, pedestal=["remove", "absent", "review"])
        system += (" Assess the measured lower mesh. Select remove for a stable broad plinth with a flat "
                   "ledge and a sharp drop in cross section above, absent for narrow body contacts with no "
                   "plinth. rounded_plinth means a verified flat underside, stable sides and a gently "
                   "curved rim followed by sustained smaller body contacts; select remove for this evidence. "
                   "Select review for uncertain contact, seats or clothing at risk. Never propose a height.")
    system += " Return exactly one JSON object with one allowed value for every key. " + json.dumps(allowed)
    body = {"model": cfg["model"], "messages": [{"role": "system", "content": system},
            {"role": "user", "content": json.dumps(metrics, ensure_ascii=False)}]}
    raw = call(cfg["ai"].rstrip("/") + "/chat/completions", cfg.get("ai_key", ""), body)
    return check_plan(step, json.loads(raw["choices"][0]["message"]["content"]), allowed)


def plan_with_retry(cfg, task, mesh, evidence, report):
    for attempt in range(3):
        try:
            return plan_work(cfg, task, mesh, evidence)
        except NETWORK_ERRORS as exc:
            if not transient_error(exc) or attempt == 2:
                raise
            time.sleep(2 ** (attempt + 1))
            # A cancelled or superseded order returns 409 here and stops retries.
            report(f"AI 参数请求中断 · {error_label(exc)} · 第 {attempt+1}/2 次重试")


def read_reference(route, token, role):
    for attempt in range(3):
        try:
            url, headers, size, _ = get_source(route+"reference?"+urlencode({"role":role}), token)
            if size > 24 << 20:
                raise portrait.Review("参考图片超过 24 MiB")
            with build_opener(NoRedirect).open(Request(url, headers=headers),timeout=35) as reply:
                data = reply.read(size+1)
                if reply.status!=200 or len(data)!=size:
                    raise IncompleteRead(b"")
            return portrait.reference(data)
        except NETWORK_ERRORS as exc:
            if attempt == 2 or not transient_error(exc):
                raise portrait.Review("参考图读取失败 · "+error_label(exc)) from exc
            time.sleep(2**attempt)


def visual_edit(cfg, task, route, report, mesh, reviewers=None, preview=None):
    report("正在读取本次授权的参考图")
    refs = [(portrait.ROLES[role],read_reference(route,cfg["token"],role)) for role in task["refs"]]

    def ask(messages):
        payload = {"model":cfg["model"], "messages":messages}
        for attempt in range(3):
            try:
                reply = call(cfg["ai"].rstrip("/")+"/chat/completions",cfg.get("ai_key",""),payload)
                text = reply["choices"][0]["message"]["content"].strip()
                if text.startswith("```"):
                    text = text.removeprefix("```json").removeprefix("```").removesuffix("```")
                return json.loads(text)
            except NETWORK_ERRORS as exc:
                if attempt == 2 or not transient_error(exc):
                    raise portrait.Review("视觉分析失败 · "+error_label(exc)+"，请检查节点 AI 是否支持多图输入") from exc
                report("正在重试视觉分析 · "+error_label(exc))
                time.sleep(2**attempt)
            except (ValueError,KeyError,IndexError,TypeError,AttributeError) as exc:
                raise portrait.Review("视觉分析结果无效，请检查节点 AI 的多图与 JSON 能力") from exc

    if reviewers is not None:
        def verify_wall(before, after):
            report("AI 正在复核局部加厚前后的外观")
            images = list(refs)
            for yaw in (0, -45, 45, 180):
                cam = portrait.Camera.overview(before, yaw)
                images.extend([(f"Before {yaw}",cam.render(before)[0]),(f"After {yaw}",cam.render(after)[0])])
            reply = ask(portrait.messages(
                "Compare paired views before and after local print reinforcement. Accept only if faces, "
                "expressions, details, proportions and base remain intact. Reply with decision accept "
                "or review and a Chinese reason.", {"instruction":task["instruction"]},images))
            return isinstance(reply,dict) and reply.get("decision")=="accept" and bool(reply.get("reason"))
        def guarded_review(before,after):
            try:
                return verify_wall(before,after)
            except ai_meter.BudgetStop:
                report("Token 预算不足，舍弃未复核的加厚候选")
                return False
        reviewers.append(guarded_review)
    try:
        return portrait.repair(mesh,task,refs,ask,report,preview)
    finally:
        if ai_meter.active.get():
            ai_meter.active.get().round=0


def refine(mesh, up, task, plan, target, edit_face=None):
    # A valid high-resolution GLB can have distinct vertices closer than
    # the proposed precision. Only weld when the mesh actually needs repair.
    if not mesh.is_volume:
        mesh.merge_vertices(digits_vertex=plan["weld_digits"])
    else:
        record("runtime","网格已闭合，保留原始顶点")
    mesh.process(validate=True)
    mesh.fill_holes()
    mesh.fix_normals(multibody=True)
    cut = task.get("cut")
    if cut is None:
        # Recheck after welding. Never reuse a measurement from a different mesh.
        if up == "y":
            mesh.apply_transform(tm.transformations.rotation_matrix(1.5707963267948966, [1, 0, 0]))
            up = "z"
        boundary, _ = measure(mesh)
        record("runtime","焊接后复测",result={"cut_percent":boundary,"decision":plan["pedestal"]})
        cut = accepted_cut(boundary, plan["pedestal"])
    dimensions = {}
    result = prepare(mesh, text=task["engraving"], people=task["people"], up=up,
                     base_cut_percent=cut, smooth_passes=plan["smooth_passes"],
                     adaptive=task.get("cut") is None, dimensions=dimensions)
    record("runtime","底座与成品尺寸",result=dict(dimensions,cut_percent=cut,
           finished_mm=result.extents.round(2).tolist(),faces=len(result.faces)))
    changes = edit_face(result) if edit_face else ""
    result.export(target)
    size = ("底座已加大，请审核" if dimensions["enlarged"] else "标准底座")
    size += f' {dimensions["width"]}×{dimensions["actual_depth"]:g}×12 mm（不含凸字）'
    return " · ".join(["已替换原底座" if cut else "已添加底座", size, QR_DESCRIPTION,
                       "成品 " + "×".join(map(str, result.extents.round(2))) + " mm", str(len(result.faces)) + " 面", "单体闭合"]) + (" · "+changes if changes else "")


def publish_inspection(cfg, route, task, stats):
    payload = {"revision":task["revision"],"report":stats}
    record("runtime","打印适应性检测",result={k:v for k,v in stats.items() if k!="markers"})
    for attempt in range(3):
        try:
            call(route+"inspection",cfg["token"],payload,timeout=25)
            return
        except NETWORK_ERRORS as exc:
            if not transient_error(exc) or attempt==2:
                raise
            time.sleep(2**attempt)


class InspectionStopped(Exception):
    """The server already accepted the terminal diagnostic report."""


def print_review(path, cfg, task, route, report, reviewers):
    stats = print_check.inspect_file(path,print_check.threshold(cfg),report,
                     repair=task["inspection"]=="refine",review=reviewers[0] if reviewers else None)
    publish_inspection(cfg,route,task,stats)
    if stats["blocked"]:
        raise InspectionStopped()
    return f"薄壁 {stats['percent']:g}%（<{stats['limit']:g} mm）"


_studio_lock = Lock()


@contextmanager
def studio_environment():
    # Changing the DLL directory is process-wide, serialize both Studio launches.
    with _studio_lock:
        bundled = sys.platform == "win32" and getattr(sys, "frozen", False)
        if bundled:
            import ctypes
            ctypes.windll.kernel32.SetDllDirectoryW(None)
        try:
            yield
        finally:
            if bundled:
                ctypes.windll.kernel32.SetDllDirectoryW(sys._MEIPASS)


def slice_model(cfg, mesh, up, plan, target, checked=False):
    if up == "y":
        mesh.apply_transform(tm.transformations.rotation_matrix(1.5707963267948966, [1, 0, 0]))
        # GLB uses metres, our STL work files use millimetres.
        mesh.apply_scale(1000)
    if not checked and (not mesh.is_volume or mesh.body_count != 1 or max(mesh.extents[:2]) > 230):
        raise ValueError("inspect dimensions and mesh")
    work = target.parent
    model = work / "print.stl"
    if not checked:
        mesh.export(model)
    machine, process, filament = [Path(cfg[k]).resolve(strict=True) for k in ("machine", "process", "filament")]
    settings = json.loads(process.read_text("utf-8-sig"))
    settings.update({k: str(v) for k, v in plan.items()})
    tuned = work / "process.json"
    tuned.write_text(json.dumps(settings, ensure_ascii=False), encoding="utf-8")
    cmd = [str(Path(cfg["studio"]).resolve(strict=True)), "--arrange", "1",
           "--load-settings", str(machine) + ";" + str(tuned), "--load-filaments", str(filament),
           "--slice", "0", "--export-3mf", str(target), str(model)]
    with studio_environment():
        process = subprocess.Popen(cmd, cwd=work, stdin=subprocess.DEVNULL,
                                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    # Keep the preview worker responsive while Studio processes another order.
    with process:
        try:
            process.communicate(timeout=1800)
        except BaseException:
            process.kill()
            raise
        if process.returncode:
            raise subprocess.CalledProcessError(process.returncode, cmd)
    with ZipFile(target) as archive:
        plates = [f for f in archive.infolist() if f.filename.lower().endswith(".gcode") and f.file_size]
        if len(plates) != 1:
            raise ValueError("expected one sliced plate")
    return "Studio 单盘切片完成，请核对方向、耗材和支撑"


def recovery_dir():
    return node_log.store_path().parent / "PendingUploads"


def purge_recovery():
    try:
        folder = recovery_dir()
        if not folder.exists():
            return
        for path in folder.iterdir():
            if not re.fullmatch(r"task-\d+-r\d+-[a-f0-9]{12}\.(?:stl|gcode\.3mf)", path.name):
                continue
            if path.stat().st_mtime <= time.time() - node_log.DAY:
                path.unlink(missing_ok=True)
    except OSError:
        record("runtime", "清理待补传目录失败", failed=True)


def keep_output(task, target):
    """Copy only finished output, never the source file or credentials."""
    folder = recovery_dir()
    folder.mkdir(parents=True, exist_ok=True)
    ext = "stl" if target.suffix == ".stl" else "gcode.3mf"
    name = f"task-{int(task['id'])}-r{int(task['revision'])}-{os.urandom(6).hex()}.{ext}"
    path = folder / name
    with path.open("xb") as output:
        try:
            with target.open("rb") as source:
                shutil.copyfileobj(source, output)
            output.flush()
        except OSError:
            output.close()
            path.unlink(missing_ok=True)
            raise
    return name


def direct_upload(route, secret, target, revision, report, summary):
    """Each 8 MiB part travels directly to the signed upstream URL."""
    size = target.stat().st_size
    if not 84 <= size <= LIMIT:
        raise ValueError("invalid file size")
    tags = []
    label = "精修模型" if target.suffix == ".stl" else "切片文件"
    meta = dict(revision=revision, size=size)
    with target.open("rb") as fh:
        while fh.tell() < size:
            start = fh.tell()
            chunk = fh.read(8 << 20)
            if not chunk:
                raise ValueError("short file")
            part = len(tags)+1
            progress = f"正在上传{label} · S3C 直传 · {start*100//size}% · {start/(1<<20):.1f}/{size/(1<<20):.1f} MiB"
            report(progress)
            for attempt in range(5):
                try:
                    grant = call(route+"part", secret, dict(meta,part=part),timeout=45)
                    url, headers, length, _ = signed_request(grant,"PUT")
                    if length!=len(chunk):
                        raise ValueError("part size mismatch")
                    req = Request(url,data=chunk,method="PUT",headers=headers)
                    started = time.monotonic()
                    with build_opener(NoRedirect).open(req,timeout=180) as reply:
                        etag = reply.headers.get("ETag")
                        if reply.status//100!=2 or not etag:
                            raise ValueError("missing ETag")
                        tags.append(etag)
                        record("request","PUT S3C 分片",request={"part":part,"bytes":length},
                               elapsed=time.monotonic()-started,status=reply.status)
                    break
                except (*NETWORK_ERRORS, DownloadError, ValueError) as exc:
                    if attempt==4 or isinstance(exc,HTTPError) and exc.code not in (*TRANSIENT,403):
                        raise
                    report(progress+f" · {error_label(exc)} · 第 {attempt+1}/4 次重试")
                    time.sleep(2**attempt)
    report(("PC 已生成 · "+summary)[:500])
    for attempt in range(5):
        try:
            result = call(route+"complete",secret,dict(meta,tags=tags),timeout=120)
            if result.get("key") and result.get("offset")==size:
                return result["key"]
            raise ValueError("missing receipt")
        except (*NETWORK_ERRORS,ValueError) as exc:
            try:
                receipt = call(route+"receipt?"+urlencode({"revision":revision}),secret,timeout=15)
                if receipt.get("done") is True:
                    return
            except (*NETWORK_ERRORS,ValueError):
                pass
            if attempt==4 or isinstance(exc,HTTPError) and exc.code not in TRANSIENT:
                raise
            time.sleep(2**attempt)


def upload_result(route, secret, target, revision, report, summary):
    """Send a fixed slice again on timeout. Only resize after acknowledgement."""
    size = target.stat().st_size
    if not 0 < size <= LIMIT:
        raise ValueError("invalid output size")
    label = "精修模型" if target.suffix == ".stl" else "切片文件"
    query = dict(ext=target.suffix[1:], size=size, revision=revision, offset=0)
    part = 256 << 10
    deadline = time.monotonic() + 3600
    with target.open("rb") as fh:
        while fh.tell() < size:
            start = fh.tell()
            chunk = fh.read(part)
            if not chunk:
                raise ValueError("short output")
            last = fh.tell() == size
            detail = f"正在上传{label} · {start*100//size}% · {start/(1<<20):.1f}/{size/(1<<20):.1f} MiB"
            report(detail, force=start == 0)
            if last:
                report(("PC 已生成 · " + summary)[:500])
            for attempt in range(5):
                if time.monotonic() >= deadline:
                    raise TimeoutError("upload deadline")
                started = time.monotonic()
                try:
                    response = call(route + "result?" + urlencode(query), secret, chunk, timeout=60)
                    if not isinstance(response, dict) or response.get("offset") != fh.tell():
                        raise ValueError("unexpected upload offset")
                    if last:
                        if not response.get("key"):
                            raise ValueError("unconfirmed upload")
                        return response["key"]
                    session = response.get("upload")
                    if (not isinstance(session, str) or not re.fullmatch("[a-f0-9]{32}", session)
                            or session != query.get("upload", session)):
                        raise ValueError("unexpected upload session")
                    query.update(offset=fh.tell(), upload=session)
                    elapsed = time.monotonic() - started
                    if attempt or elapsed > 8:
                        part = max(MIN_PART, part // 2)
                    elif elapsed < 3:
                        part = min(MAX_PART, part * 2)
                    break
                except (*NETWORK_ERRORS, ValueError) as exc:
                    # After commit, the original task cannot accept another POST.
                    if last and (not isinstance(exc, HTTPError) or exc.code in (*TRANSIENT, 409)):
                        try:
                            receipt = call(route + "receipt?" + urlencode({"revision":revision}), secret, timeout=12)
                            if receipt.get("done") is True:
                                record("runtime", "服务端已确认完整文件")
                                return
                        except (*NETWORK_ERRORS, ValueError):
                            pass
                    if isinstance(exc, HTTPError) and exc.code not in TRANSIENT:
                        raise
                    if attempt == 4 or (isinstance(exc, ValueError) and not isinstance(exc, json.JSONDecodeError)):
                        raise
                    message = f"{detail} · {error_label(exc)} · 第 {attempt+1}/4 次重试"
                    record("runtime", "重试上传", result=message, failed=True)
                    if not last:
                        report(message)
                    time.sleep(2 ** attempt)


def execute(cfg, task, notify=None, preview=None, slice_ready=None):
    with node_log.task_scope(task["id"]), ai_meter.scope(task):
        record("runtime","开始精修" if task["step"]=="refine" else "开始切片",
               request={"revision":task.get("revision"),"people":task.get("people")})
        try:
            ok = run_task(cfg, task, notify, preview, slice_ready)
        except Exception as exc:
            record("runtime","任务通信异常",result=error_label(exc),failed=True)
            raise
        record("runtime","任务已回传" if ok else "任务未完成",failed=not ok)
        return ok


def run_task(cfg, task, notify=None, preview=None, slice_ready=None):
    route = cfg["site"].rstrip("/") + "/api/v1/node/tasks/" + str(int(task["id"])) + "/"

    last_report = None

    def report(message, failed=False, *, force=True):
        nonlocal last_report
        if notify:
            notify(message)
        if not force and last_report is not None and time.monotonic() - last_report < 15:
            return
        last_report = time.monotonic()
        record("runtime","工序失败" if failed else "工序进度",result=message,failed=failed)
        post_report(route, cfg["token"], message, failed)

    step = task["step"]
    failure = "模型文件格式不支持"
    try:
        with tempfile.TemporaryDirectory(prefix="print3d-") as folder:
            suffix = Path(task["source"]).suffix.lower()
            if suffix not in (".stl", ".glb"):
                raise ValueError("unknown mesh type")
            work = Path(folder)
            source = work / ("input" + suffix)
            failure = "模型下载或本地写入失败，请检查网络和可用磁盘空间"
            cache = model_cache.ModelCache(cfg)
            report("正在核对模型版本和本地缓存" if cache.limit else "正在申请 S3 模型外链")
            hit = download_model(route + "source", cfg["token"], source,
                                 lambda message, force: report(message, force=force),
                                 cache=cache, key=task["source"])
            failure = "模型解析失败，请核对 GLB 或 STL 文件"
            report("已复用本地模型缓存，正在解析模型" if hit else "下载完成，正在解析模型")
            mesh, up = load_model(source)
            if not hit:
                cache.store(task["source"], source)
            visual = step=="refine" and bool(task.get("refs"))
            continuing = task.get("continuing",False)
            reviewers=[]
            def edit_face(model, *, upgrade_qr=False):
                return visual_edit(cfg, dict(task, upgrade_qr=upgrade_qr), route, report, model, reviewers, preview)
            def inspect(path):
                return print_review(path,cfg,task,route,report,reviewers)
            if task.get("inspection")=="check":
                failure = "打印适应性检测失败"
                if up=="y":
                    source=work/"check.stl"
                    print_check.orient(mesh,up).export(source)
                del mesh
                stats=print_check.inspect_file(source,print_check.threshold(cfg),report)
                publish_inspection(cfg,route,task,stats)
                return not stats["blocked"]
            if task.get("inspection")=="slice":
                failure = "切片前打印适应性检测失败"
                print_check.orient(mesh,up)
                up="z"
                model = work/"print.stl"
                mesh.export(model)
                inspect(model)
            evidence = None
            if step == "refine" and not continuing and task.get("cut") is None:
                failure = "底座识别失败，请检查模型网格"
                report("正在识别底座与人物接触面")
                if up == "y":
                    mesh.apply_transform(tm.transformations.rotation_matrix(1.5707963267948966, [1, 0, 0]))
                    up = "z"
                mesh.process(validate=True)
                mesh.fill_holes()
                mesh.fix_normals(multibody=True)
                record("runtime","网格检查",result={"faces":len(mesh.faces),"volume":bool(mesh.is_volume),
                       "extents":mesh.extents.round(5).tolist()})
                _, evidence = measure(mesh)
                record("runtime","底座识别",result=evidence)
            failure = "AI 服务或参数校验失败，请检查节点端设置和提示词"
            report("正在生成参数")
            try:
                plan = {} if continuing else plan_with_retry(cfg, task, mesh, evidence, report)
                if visual:
                    # Preserve all vertices outside the brush. No global smoothing.
                    plan["smooth_passes"] = 0
            except NETWORK_ERRORS as exc:
                if transient_error(exc):
                    failure = "AI 参数请求中断，重试后仍未收到有效响应，请检查节点到 AI 服务的网络"
                raise
            summary = cfg["model"][:80] + " · " + json.dumps(plan, ensure_ascii=False)
            report(summary)
            if step == "refine":
                failure = "精修失败，请核对模型连接、破面或刻字，原文件已保留"
                target = work / "refined.stl"
                if continuing:
                    if (not visual or up!="z" or not mesh.is_volume or mesh.body_count!=1
                            or abs(mesh.extents[2]-PRODUCTS[task["people"]]["height"])>.02
                            or abs(mesh.bounds[0,2])>.02):
                        raise portrait.Review("上次精修成果不满足继续修复条件，请从建模结果开始")
                    summary = cfg["model"][:80]+" · 沿用上次精修的刻字底座"
                    upgrade_qr = not has_qr_recess(mesh)
                    status = edit_face(mesh, upgrade_qr=upgrade_qr)
                    if upgrade_qr:
                        # Older PC bases have a circular pocket inscribed in the new square.
                        # Keep the engraving and exterior, and never re-cut a current STL.
                        report("正在补切底面二维码方槽")
                        mesh = tm.boolean.difference([mesh, qr_cutter()], engine="manifold")
                        if not mesh.is_volume or mesh.body_count != 1 or not has_qr_recess(mesh):
                            raise portrait.Review("二维码方槽未成形，请从建模结果重新精修")
                    summary += " · " + QR_DESCRIPTION
                    mesh.export(target)
                else:
                    status = refine(mesh, up, task, plan, target, edit_face if visual else None)
                if task.get("inspection")=="refine":
                    del mesh
                    failure = "打印适应性检测或报告同步失败，未替换原件"
                    status += " · "+inspect(target)
                if preview:
                    # Re-read the final STL after any accepted wall reinforcement.
                    # A display problem must never prevent upload.
                    report("正在渲染精修成品预览")
                    try:
                        result, _ = load_model(target)
                        views = [(f"{v}°", portrait.Camera.overview(result, v).render(result)[0])
                                 for v in portrait.DIRECTIONS]
                        # Only rotate the reloaded preview, never the production mesh.
                        result.apply_transform(tm.transformations.rotation_matrix(-1.5707963267948966, [1, 0, 0]))
                        bottom = portrait.Camera.overview(result, 0).render(result)[0]
                        views.insert(1, (QR_DESCRIPTION, bottom))
                        del result
                        preview("final", "成品 STL · 待回传", views)
                    except Exception:
                        record("runtime","成品预览不可用，继续回传")
            else:
                failure = "切片失败，请核对网格、尺寸、Studio 路径和完整预设"
                target = work / "plate.gcode.3mf"
                height = mesh.extents[1] * 1000 if up == "y" else mesh.extents[2]
                if abs(height - PRODUCTS[task["people"]]["height"]) > 0.5:
                    raise ValueError("height mismatch")
                status = slice_model(cfg, mesh, up, plan, target, checked=task.get("inspection")=="slice")
            failure = "生成的生产文件为空或超过 256 MiB"
            size = target.stat().st_size
            if not 0 < size <= LIMIT:
                raise ValueError("invalid output size")
            failure = "PC 文件已生成，但回传未确认，请检查节点网络与订单状态"
            try:
                upload = direct_upload if task.get("directUpload") else upload_result
                result_key = upload(route, cfg["token"], target, task["revision"], report, summary + " · " + status)
            except Exception as upload_error:
                # Never suggest reusing a cancelled, unauthorized or rejected result.
                if not isinstance(upload_error, HTTPError) or upload_error.code in TRANSIENT:
                    try:
                        name = keep_output(task, target)
                        failure = f"上传未确认 · 节点「待补传」保留 24 小时 · {name} · 请先核对订单版本"
                        record("runtime", "文件已暂存待补传", result=status)
                    except OSError:
                        failure += " · 本地暂存失败，请检查磁盘"
                raise
            if step == "refine":
                cache.store(result_key, target)
            elif slice_ready:
                # A viewer failure must never turn an already committed result into a failed task.
                try:
                    slice_ready(result_key, target, task["id"])
                except Exception as exc:
                    record("runtime", "切片预览暂存失败，请在打印任务中重新打开", result=error_label(exc), failed=True)
    except InspectionStopped:
        if notify:
            notify("打印适应性未通过，请查看检测报告")
        return False
    except portrait.Review as exc:
        report(str(exc)+" · 已停止，原件保留",True)
        return False
    except DownloadError as exc:
        report(str(exc), True)
        return False
    except UncertainBase as exc:
        record("runtime","底座判定未通过",failed=True,result=str(exc))
        reason = {"open mesh":"模型未闭合或体积异常", "unclear footprint":"底面宽度或底座高度不明确",
                  "unstable walls":"底座侧壁收缩不稳定", "no distinct planar ledge":"未找到连续的底座顶面",
                  "ambiguous body contact":"人物与底座的交界不清",
                  "geometry and AI did not agree":"AI 判断与底座测量不一致或要求复核"}
        report(reason.get(str(exc), "底座识别异常") + "，精修已停止，原件保留。", True)
        return False
    except Exception as exc:
        import traceback
        location = [f"{Path(frame.filename).name}:{frame.lineno}" for frame in traceback.extract_tb(exc.__traceback__)[-5:]]
        result = {"error": error_label(exc), "frames": location}
        if isinstance(exc, ValueError) and location and location[-1].startswith(("prepare.py:", "workshop.py:")):
            result["reason"]=str(exc)
        record("runtime",failure,failed=True,result=result)
        print("Task", task["id"], type(exc).__name__, failure, flush=True)
        report(failure + " · " + error_label(exc), True)
        return False
    print("Task", task["id"], "awaiting human review", flush=True)
    return True


FILES = {"studio": "拓竹 Studio 程序", "machine": "打印机预设", "process": "工艺预设", "filament": "耗材预设"}


def issues(cfg):
    errors = []
    if not isinstance(cfg, dict):
        return ["配置必须为 JSON 对象"]
    for name in ("site", "ai"):
        try:
            u = urlsplit(cfg.get(name, ""))
            valid = u.hostname and not (u.username or u.password or u.query or u.fragment) and (
                u.scheme == "https" or (u.scheme == "http" and u.hostname in ("localhost", "127.0.0.1", "::1"))
            )
            _ = u.port
        except (ValueError, AttributeError, TypeError):
            valid = False
        if not valid:
            errors.append(("站点" if name == "site" else "AI") + "地址无效，请使用 HTTPS 或本机 HTTP")
    if not isinstance(cfg.get("token"), str) or len(cfg["token"]) != 64:
        errors.append("请在管理端「系统配置 → PC 节点」复制 64 位节点令牌")
    if not isinstance(cfg.get("model"), str) or not cfg["model"].strip():
        errors.append("请填写本机 AI 服务提供的模型名")
    try:
        model_cache.capacity(cfg)
    except ValueError as exc:
        errors.append(str(exc))
    try:
        print_check.threshold(cfg)
    except (TypeError,ValueError):
        errors.append("薄壁阈值需为 0.2 至 3 mm")
    for k, label in FILES.items():
        if not isinstance(cfg.get(k), str) or not Path(cfg[k]).is_file():
            errors.append("找不到" + label + "（" + k + "），请重新选择文件")
    return errors


def config(path):
    cfg = json.loads(path.read_text("utf-8-sig"))
    errors = issues(cfg)
    if errors:
        raise ValueError("\n".join(errors))
    return cfg


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--config", type=Path, default=ROOT / "node.json")
    cli.add_argument("--check", action="store_true", help="Validate local files without claiming work")
    args = cli.parse_args()
    os.chdir(ROOT)
    settings = config(args.config)
    print("Local files configured. No printer connection.", flush=True)
    node_log.purge_idle()
    purge_recovery()
    if not args.check:
        with listening(settings):
            while True:
                purge_recovery()
                try:
                    task = call(settings["site"].rstrip("/") + "/api/v1/node/claim", settings["token"], {})
                    if task.get("upgrade"):
                        from threading import Event
                        if node_update.activate(task["upgrade"], settings, Event(), print,
                                                ["--resume", "--config", str(args.config.resolve())]):
                            break
                    elif task:
                        execute(settings, task)
                except Exception as exc:
                    print("Node request failed", type(exc).__name__, flush=True)
                time.sleep(10)
