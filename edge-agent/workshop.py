"""Outbound-only Print3D workstation. No printer access or machine commands."""
import argparse
from datetime import datetime
from http.client import IncompleteRead
import json
import os
import re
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
from pedestal import measure, accepted_cut, UncertainBase
from prepare import load_model, prepare, PRODUCTS

ROOT = Path(__file__).resolve().parent
LIMIT = 256 << 20
MIN_PART = 128 << 10
MAX_PART = 1 << 20
TRANSIENT = (408, 429, 500, 502, 503, 504)
NETWORK_ERRORS = (TimeoutError, ConnectionError, IncompleteRead, URLError)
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
    if url.endswith("/api/v1/node/claim"):
        headers["X-Print3D-Auto-Base"] = "1"
        headers["X-Print3D-External-Input"] = "1"
    if secret:
        headers["Authorization"] = "Bearer " + secret
    data = body if binary or body is None else json.dumps(body).encode()
    with build_opener(NoRedirect).open(Request(url, data, headers), timeout=timeout) as reply:
        return json.loads(reply.read(1 << 20))


class DownloadError(Exception):
    """Only local, non-sensitive diagnostics are safe to report to the site."""


def error_label(exc):
    if isinstance(exc, HTTPError):
        return "HTTP " + str(exc.code)
    if isinstance(exc, URLError):
        exc = exc.reason
    return "网络超时" if isinstance(exc, TimeoutError) else type(exc).__name__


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
    grant = call(url, secret, timeout=20)
    try:
        parts = urlsplit(grant["url"])
        size = grant["size"]
        expires = datetime.fromisoformat(grant["expires_at"]).timestamp()
        if (grant["method"] != "GET" or parts.scheme != "https" or not parts.hostname or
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


def download_model(url, secret, output, progress):
    # Renew the same task's short-lived grant without losing the byte offset.
    opener = build_opener(NoRedirect)
    deadline = time.monotonic() + 1800
    total = None
    expires = 0
    retries = 0
    part = 256 << 10
    fast = 0
    with output.open("xb") as dest:
        while total is None or dest.tell() < total:
            if time.monotonic() >= deadline:
                raise DownloadError("下载模型超过 30 分钟，请检查工作站网络")
            offset = dest.tell()
            authorizing = expires <= time.time() + 30
            try:
                if authorizing:
                    target, headers, size, expires = get_source(url, secret)
                    if total is not None and size is not None and size != total:
                        raise DownloadError("S3 续传文件大小已变化")
                    total = size or total
                    authorizing = False
                end = min(offset + part, total or LIMIT)
                request = Request(target, headers={**headers, "Accept-Encoding": "identity",
                                                   "Range": f"bytes={offset}-{end - 1}"})
                started = time.monotonic()
                with opener.open(request, timeout=20) as reply:
                    start, stop, total = response_span(reply, offset, end, total)
                    if start != offset:
                        dest.seek(0)
                        dest.truncate()
                    while dest.tell() < stop:
                        if time.monotonic() >= deadline:
                            raise DownloadError("下载模型超过 30 分钟，请检查工作站网络")
                        # read1 preserves bytes from slow sockets without waiting
                        # for a whole buffer to fill. Only a 206 can resume.
                        chunk = reply.read1(min(65536, stop - dest.tell()))
                        if not chunk:
                            raise ConnectionError("short read")
                        dest.write(chunk)
                        if reply.status == 206 and time.monotonic() - started >= 12:
                            break
                elapsed = time.monotonic() - started
                fast = fast + 1 if elapsed < 1.5 else 0
                if elapsed >= 5:
                    part = MIN_PART
                elif fast >= 4:
                    part = min(part * 2, MAX_PART)
                    fast = 0
            except NETWORK_ERRORS as exc:
                part, fast = MIN_PART, 0
                if isinstance(exc, HTTPError):
                    exc.close()
                    if not authorizing and exc.code in (401, 403):
                        expires = 0
                    elif exc.code not in TRANSIENT:
                        where = "申请模型外链失败" if authorizing else "S3 下载模型失败"
                        raise DownloadError(where + " · " + error_label(exc)) from exc
                detail = f"{error_label(exc)} · 已下载 {dest.tell() / (1 << 20):.1f} MiB"
                if retries >= 3:
                    raise DownloadError("下载模型失败 · " + detail + " · 续传 3 次仍失败") from exc
                retries += 1
                progress(f"{detail} · 第 {retries}/3 次重试", True)
                time.sleep(2 ** retries)
                continue
            retries = 0
            progress(f"正在下载模型 · {dest.tell() * 100 // total}% · {total / (1 << 20):.1f} MiB", False)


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
                   "plinth, review for uncertain contact, seats or clothing at risk. Never propose a height.")
    system += " Return exactly one JSON object with one allowed value for every key. " + json.dumps(allowed)
    body = {"model": cfg["model"], "messages": [{"role": "system", "content": system},
            {"role": "user", "content": json.dumps(metrics, ensure_ascii=False)}]}
    raw = call(cfg["ai"].rstrip("/") + "/chat/completions", cfg.get("ai_key", ""), body)
    return check_plan(step, json.loads(raw["choices"][0]["message"]["content"]), allowed)


def refine(mesh, up, task, plan, target):
    mesh.merge_vertices(digits_vertex=plan["weld_digits"])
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
        cut = accepted_cut(boundary, plan["pedestal"])
    result = prepare(mesh, text=task["engraving"], people=task["people"], up=up,
                     base_cut_percent=cut, smooth_passes=plan["smooth_passes"])
    result.export(target)
    return " · ".join(["已替换原底座" if cut else "无原底座，已添加标准底座", "×".join(map(str, result.extents.round(2))) + " mm", str(len(result.faces)) + " 面", "单体闭合"])


def slice_model(cfg, mesh, up, plan, target):
    if up == "y":
        mesh.apply_transform(tm.transformations.rotation_matrix(1.5707963267948966, [1, 0, 0]))
        # GLB uses metres, our STL work files use millimetres.
        mesh.apply_scale(1000)
    if not mesh.is_volume or mesh.body_count != 1 or max(mesh.extents[:2]) > 230:
        raise ValueError("inspect dimensions and mesh")
    work = target.parent
    model = work / "print.stl"
    mesh.export(model)
    machine, process, filament = [Path(cfg[k]).resolve(strict=True) for k in ("machine", "process", "filament")]
    settings = json.loads(process.read_text("utf-8-sig"))
    settings.update({k: str(v) for k, v in plan.items()})
    tuned = work / "process.json"
    tuned.write_text(json.dumps(settings, ensure_ascii=False), encoding="utf-8")
    cmd = [str(Path(cfg["studio"]).resolve(strict=True)), "--arrange", "1",
           "--load-settings", str(machine) + ";" + str(tuned), "--load-filaments", str(filament),
           "--slice", "0", "--export-3mf", str(target), str(model)]
    # The external slicer needs its own DLLs, not the desktop bundle's copies.
    bundled = sys.platform == "win32" and getattr(sys, "frozen", False)
    if bundled:
        import ctypes
        ctypes.windll.kernel32.SetDllDirectoryW(None)
    try:
        subprocess.run(cmd, cwd=work, check=True, timeout=1800, stdin=subprocess.DEVNULL,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    finally:
        if bundled:
            ctypes.windll.kernel32.SetDllDirectoryW(sys._MEIPASS)
    with ZipFile(target) as archive:
        plates = [f for f in archive.infolist() if f.filename.lower().endswith(".gcode") and f.file_size]
        if len(plates) != 1:
            raise ValueError("expected one sliced plate")
    return "Studio 单盘切片完成，请核对方向、耗材和支撑"


def execute(cfg, task, notify=None):
    route = cfg["site"].rstrip("/") + "/api/v1/node/tasks/" + str(int(task["id"])) + "/"

    last_report = None

    def report(message, failed=False, *, force=True):
        nonlocal last_report
        if notify:
            notify(message)
        if not force and last_report is not None and time.monotonic() - last_report < 15:
            return
        last_report = time.monotonic()
        try:
            call(route + "report", cfg["token"], {"message": message, "failed": failed}, timeout=15)
        except NETWORK_ERRORS as exc:
            if failed or (isinstance(exc, HTTPError) and exc.code not in TRANSIENT):
                raise
            # A missed progress update must not invalidate the local file.
            print("Progress unavailable:", error_label(exc), flush=True)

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
            report("正在申请 S3 模型外链")
            download_model(route + "source", cfg["token"], source,
                           lambda message, force: report(message, force=force))
            failure = "模型已下载，解析失败，请核对 GLB 或 STL 文件"
            report("下载完成，正在解析模型")
            mesh, up = load_model(source)
            evidence = None
            if step == "refine" and task.get("cut") is None:
                failure = "底座识别失败，请检查模型网格"
                report("正在识别底座与人物接触面")
                if up == "y":
                    mesh.apply_transform(tm.transformations.rotation_matrix(1.5707963267948966, [1, 0, 0]))
                    up = "z"
                mesh.process(validate=True)
                mesh.fill_holes()
                mesh.fix_normals(multibody=True)
                _, evidence = measure(mesh)
            failure = "AI 服务或参数校验失败，请检查节点端设置和提示词"
            report("正在生成参数")
            plan = plan_work(cfg, task, mesh, evidence)
            summary = cfg["model"][:80] + " · " + json.dumps(plan, ensure_ascii=False)
            report(summary)
            if step == "refine":
                failure = "精修失败，请核对模型连接、破面或刻字，原文件已保留"
                target = work / "refined.stl"
                status = refine(mesh, up, task, plan, target)
            else:
                failure = "切片失败，请核对网格、尺寸、Studio 路径和完整预设"
                target = work / "plate.gcode.3mf"
                height = mesh.extents[1] * 1000 if up == "y" else mesh.extents[2]
                if abs(height - PRODUCTS[task["people"]]["height"]) > 0.5:
                    raise ValueError("height mismatch")
                status = slice_model(cfg, mesh, up, plan, target)
            failure = "上传未确认，请核对后台版本和文件大小"
            size = target.stat().st_size
            if not 0 < size <= LIMIT:
                raise ValueError("invalid output size")
            report(summary + " · " + status)
            query = dict(ext=target.suffix[1:], size=size, revision=task["revision"], offset=0)
            with target.open("rb") as fh:
                while chunk := fh.read(8 << 20):
                    result = call(route + "result?" + urlencode(query), cfg["token"], chunk)
                    if result["offset"] != fh.tell():
                        raise ValueError("unexpected upload offset")
                    query.update(offset=fh.tell(), upload=result.get("upload", ""))
                if not result.get("key"):
                    raise ValueError("unconfirmed upload")
    except DownloadError as exc:
        report(str(exc), True)
        return False
    except UncertainBase:
        report("无法可靠区分原底座和人物，已停止精修并保留原件。请核对造型后重新建模或上传修好的模型。", True)
        return False
    except Exception as exc:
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
    while not args.check:
        try:
            task = call(settings["site"].rstrip("/") + "/api/v1/node/claim", settings["token"], {})
            if task:
                execute(settings, task)
        except Exception as exc:
            print("Node request failed", type(exc).__name__, flush=True)
        time.sleep(10)
