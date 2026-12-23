"""Outbound-only Print3D workstation. No printer access or machine commands."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time
from urllib.parse import urlencode, urlsplit
from urllib.request import Request, build_opener, HTTPRedirectHandler
from zipfile import ZipFile

import trimesh as tm
from pedestal import measure, accepted_cut, UncertainBase
from prepare import load_model, prepare, PRODUCTS

ROOT = Path(__file__).resolve().parent
LIMIT = 256 << 20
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


def call(url, secret, body=None, output=None):
    binary = isinstance(body, bytes)
    headers = {"Content-Type": "application/octet-stream" if binary else "application/json"}
    if url.endswith("/api/v1/node/claim"):
        headers["X-Print3D-Auto-Base"] = "1"
    if secret:
        headers["Authorization"] = "Bearer " + secret
    data = body if binary or body is None else json.dumps(body).encode()
    with build_opener(NoRedirect).open(Request(url, data, headers), timeout=180) as reply:
        if output is None:
            return json.loads(reply.read(1 << 20))
        with output.open("xb") as dest:
            while chunk := reply.read(1 << 20):
                if dest.tell() + len(chunk) > LIMIT:
                    raise ValueError("oversized input")
                dest.write(chunk)
            if not dest.tell() or dest.tell() != int(reply.headers.get("Content-Length", dest.tell())):
                raise ValueError("input length mismatch")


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


def execute(cfg, task):
    route = cfg["site"].rstrip("/") + "/api/v1/node/tasks/" + str(int(task["id"])) + "/"

    def report(message, failed=False):
        call(route + "report", cfg["token"], {"message": message, "failed": failed})

    step = task["step"]
    failure = "下载或读取模型失败"
    try:
        with tempfile.TemporaryDirectory(prefix="print3d-") as folder:
            suffix = Path(task["source"]).suffix.lower()
            if suffix not in (".stl", ".glb"):
                raise ValueError("unknown mesh type")
            work = Path(folder)
            source = work / ("input" + suffix)
            call(route + "input", cfg["token"], output=source)
            mesh, up = load_model(source)
            evidence = None
            if step == "refine" and task.get("cut") is None:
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
    except UncertainBase:
        report("无法可靠区分原底座和人物，已停止精修并保留原件。请核对造型后重新建模或上传修好的模型。", True)
        return False
    except Exception as exc:
        print("Task", task["id"], type(exc).__name__, failure, flush=True)
        report(failure + " · " + type(exc).__name__, True)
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
