"""Orthographic software depth buffer and bounded millimetre edits on the print mesh."""

from dataclasses import dataclass

import numpy as np
from PIL import Image
from scipy.ndimage import gaussian_filter, maximum_filter, minimum_filter


class Review(Exception):
    """Only operator-safe text may be used here."""


@dataclass(frozen=True)
class Camera:
    yaw: int
    x: float
    z: float
    width: float
    size: int

    @property
    def basis(self):
        a = np.radians(self.yaw)
        c, s = np.cos(a), np.sin(a)
        # Screen right, screen down, towards viewer. At yaw 0 the base text faces us.
        return np.array([[c, s, 0], [0, 0, -1], [s, -c, 0]])

    @classmethod
    def overview(cls, mesh, yaw):
        corners = mesh.bounding_box.vertices @ cls(yaw, 0, 0, 1, 1).basis.T
        return cls(
            yaw,
            corners[:, 0].mean(),
            -corners[:, 1].mean(),
            np.ptp(corners[:, :2], axis=0).max() * 1.06,
            960,
        )

    def detail(self, x, y, span):
        return Camera(
            self.yaw,
            self.x + (x / 1000 - 0.5) * self.width,
            self.z - (y / 1000 - 0.5) * self.width,
            span * self.width / 1000,
            512,
        )

    def oblique(self, depth, offset):
        # Rotate around the visible face, not the origin of a group model.
        k = self.size // 3
        region = depth[k:-k, k:-k]
        visible = region[np.isfinite(region)]
        if not visible.size:
            raise Review("特写中心没有可见表面")
        anchor = np.array([self.x, -self.z, np.median(visible)]) @ self.basis
        yaw = self.yaw + offset
        side = Camera(yaw, 0, self.z, self.width * 1.12, 384)
        return Camera(yaw, float(anchor @ side.basis[0]), self.z, side.width, side.size)

    def boundaries(self, image, depth):
        # Depth breaks are exclusion hints only. Connectivity and mesh checks
        # still run in 3D for every brush, including apparently clear regions.
        visible = np.isfinite(depth)
        z = np.where(visible, depth, 0)
        jumps = maximum_filter(z, 3) - minimum_filter(z, 3)
        edges = (jumps > max(0.5, 5 * self.width / self.size)) | ~visible
        overlay = np.array(image.convert("RGB"))
        overlay[maximum_filter(edges, 5) & visible] = (255, 151, 31)
        overlay[~visible] = (24, 30, 35)
        return Image.fromarray(overlay)

    def render(self, mesh):
        points = np.asarray(mesh.vertices) @ self.basis.T
        points[:, :2] -= [self.x, -self.z]
        points[:, :2] *= self.size / self.width
        points[:, :2] += (self.size - 1) / 2
        depth = np.full((self.size, self.size), -np.inf)
        for start in range(0, len(mesh.faces), 50000):
            raster(depth, points[mesh.faces[start : start + 50000]])
        mask = np.isfinite(depth)
        if mask.sum() < 100:
            raise Review("选区没有足够可见的模型表面，请核对朝向")
        # Surface lighting from depth gradients. Avoid sampling across silhouettes.
        z = np.where(mask, depth, 0)
        scale = self.size / self.width
        dy, dx = np.gradient(z * scale)
        light = (0.83 + 0.38 * dx + 0.41 * dy) / np.sqrt(1 + dx * dx + dy * dy)
        relief = np.clip((z - gaussian_filter(z, 3)) * scale, -1, 1)
        gray = (
            np.where(mask, 90 + 143 * light + 12 * relief, 39)
            .clip(20, 250)
            .astype("uint8")
        )
        return Image.fromarray(gray), depth

    def hit(self, depth, x, y):
        col, row = (np.array([x, y]) * self.size / 1000).astype(int)
        d = depth[row, col]
        if not np.isfinite(d):
            raise Review("五官定位落在背景或遮挡边缘")
        unit = self.width / self.size
        return (
            np.array(
                [
                    self.x + (col + 0.5 - self.size / 2) * unit,
                    -self.z + (row + 0.5 - self.size / 2) * unit,
                    d,
                ]
            )
            @ self.basis
        )


def raster(depth, triangles):
    # Barycentric Z-buffer. Bound temporary allocations even for large flat facets.
    a, b, c = triangles.transpose(1, 0, 2)
    u, v = b - a, c - a
    det = u[:, 0] * v[:, 1] - v[:, 0] * u[:, 1]
    lo = np.maximum(
        0, np.ceil(np.minimum(np.minimum(a[:, :2], b[:, :2]), c[:, :2]))
    ).astype(int)
    hi = np.minimum(
        len(depth) - 1, np.floor(np.maximum(np.maximum(a[:, :2], b[:, :2]), c[:, :2]))
    ).astype(int)
    wh = hi - lo + 1
    ids = np.flatnonzero((det < -1e-10) & (wh[:, 0] > 0) & (wh[:, 1] > 0))
    counts = wh[ids, 0] * wh[ids, 1]
    ends = np.cumsum(counts)
    start = 0
    while start < len(ids):
        stop = np.searchsorted(ends, ends[start] + 160000, side="right")
        ns = counts[start:stop]
        idx = np.repeat(ids[start:stop], ns)
        offset = np.arange(ns.sum()) - np.repeat(np.cumsum(ns) - ns, ns)
        row, col = np.divmod(offset, wh[idx, 0])
        row += lo[idx, 1]
        col += lo[idx, 0]
        x, y = col - a[idx, 0], row - a[idx, 1]
        f = (x * v[idx, 1] - y * v[idx, 0]) / det[idx]
        g = (y * u[idx, 0] - x * u[idx, 1]) / det[idx]
        inside = (f >= -1e-8) & (g >= -1e-8) & (f + g <= 1.00000001)
        z = a[idx, 2] + f * u[idx, 2] + g * v[idx, 2]
        np.maximum.at(depth, (row[inside], col[inside]), z[inside])
        start = stop


def sculpt(mesh, strokes):
    """Compact smooth falloff. Reject ambiguous patches and folded or stretched facets."""
    vertices = np.asarray(mesh.vertices)
    delta = np.zeros_like(vertices)
    budget = np.zeros(len(vertices))
    for index, (center, radius, move) in enumerate(strokes, 1):
        magnitude = np.linalg.norm(move)
        if (
            not np.isfinite([*center, radius, *move]).all()
            or not 1 <= radius <= 9
            or not 0.05 <= magnitude <= min(0.9, 0.28 * radius)
            or center[2] - radius < max(16, mesh.bounds[1, 2] * 0.27)
        ):
            raise Review("调整超出五官局部安全范围，请缩小改动或重新建模")
        distance = np.linalg.norm(vertices - center, axis=1)
        patch = distance < radius
        if patch.sum() < 12 or distance.min() > radius * 0.28:
            raise Review("局部网格过稀，无法可靠塑形，建议重新建模")
        # Keep an edge if both ends are inside the brush. A triangle's third
        # vertex can lie outside even when that edge connects a rim vertex.
        # Never bridge nearby surfaces using spatial proximity.
        inside = patch[mesh.faces]
        faces = mesh.faces[inside.sum(axis=1) >= 2]
        remaining = set(np.flatnonzero(patch))
        graph = {}
        for a, b, c in faces:
            for u, v in ((a, b), (b, c), (c, a)):
                if patch[u] and patch[v]:
                    graph.setdefault(u, set()).add(v)
                    graph.setdefault(v, set()).add(u)
        todo = [remaining.pop()]
        while todo:
            adjacent = graph.get(todo.pop(), set()) & remaining
            remaining.difference_update(adjacent)
            todo.extend(adjacent)
        if remaining:
            raise Review(f"第 {index} 处选区跨越多个表面，整轮未应用")
        weight = (1 - (distance[patch] / radius) ** 2) ** 2
        delta[patch] += weight[:, None] * move
        budget[patch] += magnitude / radius
    changed = budget > 0
    if (
        budget.max() > 0.48
        or np.linalg.norm(delta[changed], axis=1).max() > 1
        or np.linalg.norm(delta[changed], axis=1).max() < 0.04
    ):
        raise Review("修改重叠或抵消，请拆分精修要求")
    affected = mesh.faces[changed[mesh.faces].any(axis=1)]
    before = vertices[affected]
    after = before + delta[affected]

    def normals(t):
        return np.cross(t[:, 1] - t[:, 0], t[:, 2] - t[:, 0])

    n, m = normals(before), normals(after)
    ratio = np.linalg.norm(m, axis=1) / np.maximum(np.linalg.norm(n, axis=1), 1e-15)
    if ratio.min() < 0.48 or ratio.max() > 1.75 or (np.sum(n * m, axis=1) <= 0).any():
        raise Review("检测到局部三角面翻转或拉伸，已停止")
    height = mesh.extents[2]
    mesh.vertices = vertices + delta
    if (
        not mesh.is_volume
        or mesh.body_count != 1
        or abs(mesh.extents[2] - height) > 0.01
        or max(mesh.extents[:2]) > 230
    ):
        raise Review("局部精修后成品尺寸或闭合检查未通过")
    return int(changed.sum())
