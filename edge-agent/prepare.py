"""Prepare a checked print mesh for manual slicing. Dimensions are millimeters."""

import argparse
import json
import sys
from contextlib import ExitStack
from pathlib import Path

import numpy as np
import trimesh as tm
from fontTools.pens.basePen import BasePen
from fontTools.ttLib import TTFont
from shapely.affinity import scale, translate
from shapely.geometry import Polygon
from shapely.ops import unary_union


ASSETS = (Path(sys._MEIPASS) if getattr(sys, "frozen", False) else Path(__file__).resolve().parents[1]) / "server"
FONT_DIR = ASSETS / "fonts"
ART_FONTS = [
    FONT_DIR / "lobstertwo" / "LobsterTwo-BoldItalic.ttf",
    FONT_DIR / "mashanzheng" / "MaShanZheng-Regular.ttf",
]

PRODUCTS = {
    p["people"]: p
    for p in json.loads((ASSETS / "products.json").read_text("utf-8"))
}

# 28 mm label plus 0.15 mm clearance along each edge.
QR_SIDE_MM = 28.3
QR_DEPTH_MM = 1.2


def qr_cutter():
    # Extend below the bed so the opening cannot leave a coplanar skin.
    return tm.creation.box([QR_SIDE_MM, QR_SIDE_MM, QR_DEPTH_MM + 1]).apply_translation(
        [0, 0, (QR_DEPTH_MM - 1) / 2]
    )


def has_qr_recess(mesh):
    """Check the full downward-facing square, including the four corners."""
    x, y, z = mesh.vertices.T
    half = QR_SIDE_MM / 2 + 1e-4
    floor = (np.abs(z - QR_DEPTH_MM) < 1e-4) & (np.abs(x) <= half) & (np.abs(y) <= half)
    faces = mesh.faces[floor[mesh.faces].all(axis=1)]
    if not len(faces):
        return False
    a, b, c = mesh.vertices[faces].transpose(1, 0, 2)
    area = -np.cross(b - a, c - a)[:, 2].sum() / 2
    return bool(np.isclose(area, QR_SIDE_MM**2, atol=0.001, rtol=0))


class Outline(BasePen):
    def __init__(self, glyphs):
        super().__init__(glyphs)
        self.rings = []

    def _moveTo(self, p):
        self.rings.append([p])

    def _lineTo(self, p):
        self.rings[-1].append(p)

    def _curveToOne(self, a, b, c):
        p = np.array(self._getCurrentPoint())
        for t in np.linspace(0, 1, 9)[1:]:
            u = 1 - t
            self._lineTo(
                u**3 * p
                + 3 * u * u * t * np.array(a)
                + 3 * u * t * t * np.array(b)
                + t**3 * np.array(c)
            )


def lettering_shape(text, font, width):
    """Match the preview's font fallback, cap tracking and 1000-unit em."""
    if len(text) > 18:
        raise ValueError("At most 18 characters")
    shapes = []
    offset = 0
    previous = ""
    with ExitStack() as stack:
        faces = []
        for path in ([font] if font else ART_FONTS):
            face = stack.enter_context(TTFont(path, fontNumber=0))
            faces.append((face.getGlyphSet(), face.getBestCmap(), 1000 / face["head"].unitsPerEm))
        for char in text.strip():
            choices = faces if ord(char) <= 0x024F else reversed(faces)
            for glyphs, cmap, factor in choices:
                if ord(char) in cmap:
                    break
            else:
                raise ValueError("Missing glyph: " + char)
            glyph = glyphs[cmap[ord(char)]]
            pen = Outline(glyphs)
            glyph.draw(pen)
            shape = Polygon()
            for ring in pen.rings:
                if len(ring) >= 3:
                    shape = shape.symmetric_difference(Polygon(ring).buffer(0))
            if not font and previous.isupper() and char.isupper():
                offset += 45
            if not shape.is_empty:
                shapes.append(translate(scale(shape, factor, factor, origin=(0, 0)), xoff=offset))
            offset += glyph.width * factor
            previous = char
    label = unary_union(shapes)
    if label.is_empty:
        raise ValueError("No printable lettering")
    x, y, right, top = label.bounds
    ratio = min(min(104, width * 0.55) / (right - x), 7 / (top - y))
    label = scale(
        translate(label, -(x + right) / 2, -(y + top) / 2),
        ratio, max(ratio, 3 / (top - y)), origin=(0, 0)
    )
    return label.simplify(0.018)


def letters(text, font, width, front):
    label = lettering_shape(text, font, width)
    result = []
    for poly in getattr(label, "geoms", [label]):
        mesh = tm.creation.extrude_polygon(poly, 1, engine="earcut")
        mesh.apply_transform(tm.transformations.rotation_matrix(np.pi / 2, [1, 0, 0]))
        mesh.apply_translation([0, 0.2 - front, 6])
        result.append(mesh)
    return result


def fit_base(contacts, width, depth):
    """Minimize area without shrinking the figure or either stock dimension."""
    x, y = np.abs(contacts[:, 0]), contacts[:, 1]
    if np.max(x) >= 114 or np.max(np.abs(y)) >= 114:
        raise ValueError("Contact exceeds print margin")
    # Keep one mm inside the inscribed polygon and the flat lettering face.
    min_depth = depth
    while min_depth <= 230 and min(y) < 1 - round(min_depth * .395):
        min_depth += 1
    best = None
    for w in range(max(width, int(np.ceil(2*max(x)+2.01))), 231):
        required = np.max(np.abs(y) / np.sqrt(1 - (x / (w/2 - 1))**2))
        d = max(min_depth, int(np.ceil(2 * required + 2.01)))
        if d <= 230 and (best is None or w*d < best[0]*best[1]):
            best = w, d
        if best == (width, depth):
            break
    if best is None:
        raise ValueError("Contact exceeds print margin")
    return best


def prepare(person, text="", font=None, up="z", people=1, base_cut_percent=0, smooth_passes=0,
            adaptive=False, dimensions=None):
    spec = PRODUCTS[people]
    width, depth, height = spec["width"], spec["depth"], spec["height"]
    front = round(depth * 0.395)
    if up == "y":
        person.apply_transform(tm.transformations.rotation_matrix(np.pi / 2, [1, 0, 0]))
    person.process(validate=True)
    person.fill_holes()
    person.fix_normals(multibody=True)
    if base_cut_percent:
        if not 0 < base_cut_percent < 50 or not person.is_volume:
            raise ValueError("Review base height and mesh before cutting")
        # Cut before smoothing so that the measured boundary still matches the mesh.
        low, high = person.bounds
        cut = low[2] + person.extents[2] * base_cut_percent / 100
        block = tm.creation.box(person.extents * 2)
        block.apply_translation([*person.bounds.mean(axis=0)[:2], cut - person.extents[2]])
        person = tm.boolean.difference([person, block], engine="manifold")
    if not person.is_volume or not 1 <= person.body_count <= people:
        raise ValueError("Inspect disconnected or non-manifold mesh manually")
    if smooth_passes:
        tm.smoothing.filter_taubin(person, iterations=2 * smooth_passes)
    person.apply_scale((height - 11.7) / person.extents[2])
    center = person.bounds.mean(axis=0)
    person.apply_translation([-center[0], -center[1], 11.7 - person.bounds[0, 2]])
    if max(person.extents[:2]) > 230:
        raise ValueError("Too wide for the production margin. Review the group layout")
    feet = person.vertices[person.vertices[:, 2] <= 12]
    if adaptive and len(feet):
        width, depth = fit_base(feet, width, depth)
        front = round(depth * .395)
    if dimensions is not None:
        dimensions.update(width=width, depth=depth, actual_depth=depth/2 + front,
                          enlarged=width > spec["width"] or depth > spec["depth"])
    if not len(feet) or np.any((feet[:, 0] / (width/2 - 1))**2 + (feet[:, 1] / (depth/2 - 1))**2 >= 1) or feet[:, 1].min() < 1 - front:
        raise ValueError("Reposition the feet inside the shared base")
    base = tm.creation.cylinder(radius=1, height=12, sections=160)
    base.apply_scale([width/2, depth/2, 1])
    base.apply_translation([0, 0, 6])
    flat = tm.creation.box([width + 8, depth, 20]).apply_translation([0, -front - depth/2, 6])
    base = tm.boolean.difference([base, flat, qr_cutter()], engine="manifold")
    parts = letters(text, font, width, front) if text.strip() else []
    merged = tm.boolean.union([person, base, *parts], engine="manifold")
    if (
        not merged.is_volume
        or merged.body_count != 1
        or not has_qr_recess(merged)
        or max(merged.extents[:2]) > 230
        or abs(merged.extents[2] - height) > 0.01
    ):
        raise ValueError("Check feet, lettering and base connection manually")
    return merged


def load_model(source):
    if source.suffix.lower() == ".glb":
        # Bake transforms and instances into the geometry before sizing the print.
        scene = tm.load_scene(source, file_type="glb", skip_materials=True, process=True)
        return scene.to_mesh(), "y"
    return tm.load_mesh(source, process=True), "z"


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("source", type=Path)
    cli.add_argument("target", type=Path)
    cli.add_argument("--people", type=int, choices=sorted(PRODUCTS), default=1)
    cli.add_argument("--text", default="")
    cli.add_argument("--font", type=Path)
    cli.add_argument("--up", choices=["z", "y"], help="default Y for GLB, Z for STL")
    cli.add_argument("--base-cut-percent", type=float,
                     help="measured pedestal height as percent of total height, 0 if already removed")
    args = cli.parse_args()
    if args.source.suffix.lower() == ".glb" and args.base_cut_percent is None:
        cli.error("Inspect the GLB pedestal and set --base-cut-percent before adding a print base")
    if args.target.exists() or args.target.suffix.lower() != ".stl":
        cli.error("Choose a new STL filename")
    model, default_up = load_model(args.source)
    mesh = prepare(model, args.text, args.font, args.up or default_up, args.people, args.base_cut_percent or 0)
    mesh.export(args.target)
    print(
        json.dumps(
            {
                "people": args.people,
                "sku": PRODUCTS[args.people]["sku"],
                "dimensions_mm": mesh.extents.round(2).tolist(),
                "triangles": len(mesh.faces),
                "manual_review_required": True,
            }
        )
    )
