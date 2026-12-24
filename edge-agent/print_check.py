"""Millimetre print checks. Never pass a sampled quantity off as an exact minimum."""

import math
from pathlib import Path
import time

import manifold3d as ml
import numpy as np
from scipy.spatial import cKDTree
import trimesh as tm

from surface import Review


def threshold(cfg):
    mm = float(cfg.get("wall_mm", "1"))
    if not 0.2 <= mm <= 3:
        raise ValueError("wall_mm")
    return mm


def orient(mesh, up):
    if up == "y":
        mesh.apply_transform(tm.transformations.rotation_matrix(np.pi / 2, [1, 0, 0]))
        mesh.apply_scale(1000)
    return mesh


def topology(mesh):
    # Encode undirected edges without constructing a Python dictionary per edge.
    f = np.asarray(mesh.faces)
    edges = np.empty((3, len(f)), np.uint64)
    for i in range(3):
        a, b = f[:, i], f[:, (i + 1) % 3]
        edges[i] = np.minimum(a, b).astype(np.uint64) << 32 | np.maximum(a, b).astype(
            np.uint64
        )
    unique, counts = np.unique(edges, return_counts=True)
    return unique, int((counts == 1).sum()), int((counts > 2).sum())


def penetrations(mesh, solid, edges, progress):
    """Count edges piercing a nonincident triangle, excluding common endpoints.
    Tangent and coplanar contact are not classified as penetrations."""
    v, f = np.asarray(mesh.vertices), np.asarray(mesh.faces)
    total = 0
    last = time.monotonic()
    for start in range(0, len(edges), 25000):
        batch = edges[start : start + 25000]
        i, j = batch >> 32, batch & 0xFFFFFFFF
        a, b = v[i], v[j]
        for k, (p, q) in enumerate(zip(a.tolist(), b.tolist())):
            for hit in solid.ray_cast(p, q):
                if (
                    1e-6 < hit.distance < 1 - 1e-6
                    and hit.crossing
                    and i[k] not in f[hit.face_id]
                    and j[k] not in f[hit.face_id]
                ):
                    total += 1
                    break
        if time.monotonic() - last >= 12:
            progress(f"自交穿透检查 · {100 * (start + len(batch)) // len(edges)}%")
            last = time.monotonic()
    return total


def sample_walls(mesh, solid, limit, count):
    # Stratify by cumulative triangle area. Equal weight per probe even on a
    # mixed mesh with broad planar facets and millions of tiny facial triangles.
    rng = np.random.default_rng(321)
    areas = np.cumsum(mesh.area_faces)
    selected = np.searchsorted(
        areas, (np.arange(count) + rng.random(count)) * areas[-1] / count
    )
    a, b, c = mesh.triangles[selected].transpose(1, 0, 2)
    u, w = rng.random((2, count, 1))
    root = np.sqrt(u)
    points = a * (1 - root) + root * (b * (1 - w) + c * w)
    normals = mesh.face_normals[selected]
    span = float(np.linalg.norm(mesh.extents)) + 1
    distance = np.full(count, np.nan)
    opposite = np.zeros_like(points)
    for k, (p, end) in enumerate(
        zip((points - normals * 1e-6).tolist(), (points - normals * span).tolist())
    ):
        hits = solid.ray_cast(p, end)
        if hits and hits[0].crossing < 0:
            distance[k] = hits[0].distance * (span - 1e-6) + 1e-6
            if distance[k] < limit:
                opposite[k] = hits[0].normal
    good = np.isfinite(distance)
    thin = np.flatnonzero(distance < limit - 1e-6)
    valid = int(good.sum())
    # One marker per 1 mm cell, thinnest first. Bound transfer and GPU cost.
    markers, seen = [], set()
    for i in thin[np.argsort(distance[thin])]:
        cell = tuple(np.floor(points[i]))
        if cell in seen:
            continue
        seen.add(cell)
        markers.append([*points[i].round(3).tolist(), round(float(distance[i]), 4)])
        if len(markers) == 256:
            break
    metrics = dict(
        samples=count,
        valid=valid,
        thin=len(thin),
        markers=markers,
        minimum=round(float(distance[good].min()), 4) if valid else None,
        percent=round(100 * len(thin) / valid, 4) if valid else None,
    )
    # Only opposing surfaces; edge tips, sharp creases and grazing hits need review.
    eligible = thin[
        (np.sum(normals[thin] * opposite[thin], axis=1) < -0.85)
        & (distance[thin] >= limit * 0.55)
    ]
    return metrics, (points[eligible], normals[eligible], distance[eligible])


def scan(mesh, limit, progress=lambda _: None, count=60000):
    if not len(mesh.faces) or not np.isfinite(mesh.vertices).all():
        raise Review("模型为空或含无效坐标")
    progress("检查水密性、边界和底座接触面")
    edges, opened, nonmanifold = topology(mesh)
    z = mesh.vertices[:, 2]
    zmin = z.min()
    zmax = z[mesh.faces].max(axis=1)
    area = mesh.area_faces
    downward = mesh.face_normals[:, 2]
    contact = float(area[(zmax <= zmin + 0.05) & (downward < -0.995)].sum())
    overhang = float(
        area[(zmax > zmin + 0.05) & (downward < -math.cos(math.pi / 4))].sum()
    )
    flat = bool(
        abs(zmin) <= 0.05
        and contact >= max(1, 0.01 * mesh.extents[0] * mesh.extents[1])
    )
    result = dict(
        limit=limit,
        dimensions=mesh.extents.round(3).tolist(),
        watertight=mesh.is_watertight,
        opened=opened,
        nonmanifold=nonmanifold,
        bodies=int(mesh.body_count),
        flat=flat,
        contact=round(contact, 2),
        overhang=round(100 * overhang / area.sum(), 2) if area.sum() > 0 else 0,
        solid=bool(mesh.is_volume),
        crossings=None,
        blocked=True,
        samples=0,
        valid=0,
        thin=0,
        minimum=None,
        percent=None,
        markers=[],
        changed=0,
    )
    if not result["solid"] or opened or nonmanifold:
        return result, None
    solid = ml.Manifold(
        ml.Mesh64(
            np.ascontiguousarray(mesh.vertices, dtype=np.float64),
            np.ascontiguousarray(mesh.faces, dtype=np.uint64),
            face_id=np.arange(len(mesh.faces), dtype=np.uint64),
        )
    )
    if solid.status() != ml.Error.NoError or solid.num_tri() != len(mesh.faces):
        result["solid"] = False
        return result, None
    progress("正在检查自交穿透")
    result["crossings"] = penetrations(mesh, solid, edges, progress)
    if result["crossings"] or result["bodies"] != 1:
        return result, None
    progress(f"检测壁厚 · {count:,} 个表面积采样点")
    walls, patch = sample_walls(mesh, solid, limit, count)
    result.update(walls)
    result["blocked"] = (
        not flat or result["valid"] < count * 0.98 or bool(max(mesh.extents[:2]) > 230)
    )
    return result, patch


def reinforce(mesh, patch, limit):
    """Return a separate candidate. Protect the whole head zone, lettering and base."""
    points, normals, distances = patch
    if not len(points):
        return None
    high = mesh.bounds[1, 2] * 0.48
    ends = points - normals * distances[:, None]
    ok = (np.minimum(points[:, 2], ends[:, 2]) > 15) & (
        np.maximum(points[:, 2], ends[:, 2]) < high - 1
    )
    if not ok.any():
        return None
    anchors = np.vstack((points[ok], ends[ok]))
    push = np.concatenate((normals[ok], -normals[ok]))
    amount = np.tile(np.clip((limit - distances[ok]) * 0.55, 0, 0.18), 2)
    v = np.asarray(mesh.vertices)
    radius = max(0.45, min(0.95, limit * 0.8))
    tree = cKDTree(anchors)
    distance, idx = tree.query(v, distance_upper_bound=radius)
    mask = (distance < radius) & (v[:, 2] > 14) & (v[:, 2] < high)
    if not mask.any():
        return None
    # Spread only on sides whose local normals agree with the sampled wall.
    ids = np.flatnonzero(mask)
    direction = mesh.vertex_normals[ids]
    alignment = np.sum(push[idx[ids]] * direction, axis=1)
    step = amount[idx[ids]] * (1 - (distance[ids] / radius) ** 2) ** 2
    step[alignment < 0.75] = 0
    if not np.any(step > 0.01):
        return None
    candidate = v.copy()
    candidate[ids] += direction * step[:, None]
    affected = np.asarray(mesh.faces)[mask[mesh.faces].any(axis=1)]

    def cross(p):
        a, b, c = p[affected].transpose(1, 0, 2)
        return np.cross(b - a, c - a)

    old, new = cross(v), cross(candidate)
    ratio = np.linalg.norm(new, axis=1) / np.maximum(np.linalg.norm(old, axis=1), 1e-15)
    if (
        np.any(np.sum(old * new, axis=1) <= 0)
        or ratio.min() < 0.45
        or ratio.max() > 1.8
    ):
        return None
    return tm.Trimesh(vertices=candidate, faces=mesh.faces, process=False), int(
        (step > 0).sum()
    )


def inspect_file(
    path, limit, progress=lambda _: None, repair=False, review=None, count=60000
):
    # Inspect the serialized STL, including float32 rounding, without auto-filling
    # missing triangles. Only replace the export after checking the actual candidate.
    mesh = tm.load_mesh(path, process=True)
    result, patch = scan(mesh, limit, progress, count)
    if not repair or result["blocked"] or not result["thin"]:
        return result
    progress("分析薄壁位置，保护五官、刻字与二维码槽")
    change = reinforce(mesh, patch, limit)
    if not change:
        return result
    candidate, changed = change
    tmp = Path(path).with_suffix(".check.stl")
    try:
        candidate.export(tmp)
        del candidate
        progress("正在复检局部加厚后的 STL")
        candidate = tm.load_mesh(tmp, process=True)
        checked, _ = scan(candidate, limit, progress, count)
        if (
            checked["blocked"]
            or checked["percent"] >= result["percent"]
            or checked["minimum"] < result["minimum"] - 0.01
            or checked["overhang"] > result["overhang"] + 0.5
        ):
            return result
        if review and not review(mesh, candidate):
            return result
        checked.update(changed=changed, before=result["percent"])
        tmp.replace(path)
        return checked
    finally:
        tmp.unlink(missing_ok=True)
