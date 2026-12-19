"""Prepare a checked print mesh for manual slicing. Dimensions are millimeters."""

import argparse
import json
from pathlib import Path

import numpy as np
import trimesh as tm
from fontTools.pens.basePen import BasePen
from fontTools.ttLib import TTFont
from shapely.affinity import scale, translate
from shapely.geometry import Polygon
from shapely.ops import unary_union


PRODUCTS = {
    p["people"]: p
    for p in json.loads((Path(__file__).resolve().parents[1] / "server" / "products.json").read_text("utf-8"))
}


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


def letters(text, font, width, front):
    if len(text) > 18:
        raise ValueError("At most 18 characters")
    face = TTFont(font, fontNumber=0)
    glyphs, cmap = face.getGlyphSet(), face.getBestCmap()
    shapes = []
    offset = 0
    for char in text:
        if ord(char) not in cmap:
            raise ValueError("Missing glyph: " + char)
        glyph = glyphs[cmap[ord(char)]]
        pen = Outline(glyphs)
        glyph.draw(pen)
        shape = Polygon()
        for ring in pen.rings:
            if len(ring) >= 3:
                shape = shape.symmetric_difference(Polygon(ring).buffer(0))
        shapes.append(translate(shape, xoff=offset))
        offset += glyph.width
    label = unary_union(shapes)
    x, y, right, top = label.bounds
    ratio = min(min(104, width * 0.55) / (right - x), 7 / (top - y))
    if ratio * (top - y) < 3:
        raise ValueError("Text too small for the base")
    label = scale(
        translate(label, -(x + right) / 2, -(y + top) / 2), ratio, ratio, origin=(0, 0)
    )
    result = []
    for poly in getattr(label, "geoms", [label]):
        mesh = tm.creation.extrude_polygon(poly, 1, engine="earcut")
        mesh.apply_transform(tm.transformations.rotation_matrix(np.pi / 2, [1, 0, 0]))
        mesh.apply_translation([0, 0.2 - front, 6])
        result.append(mesh)
    return result


def prepare(person, text="", font=None, up="z", people=1):
    spec = PRODUCTS[people]
    width, depth, height = spec["width"], spec["depth"], spec["height"]
    front = round(depth * 0.395)
    if up == "y":
        person.apply_transform(tm.transformations.rotation_matrix(np.pi / 2, [1, 0, 0]))
    person.process(validate=True)
    person.fill_holes()
    person.fix_normals(multibody=True)
    if not person.is_volume or not 1 <= person.body_count <= people:
        raise ValueError("Inspect disconnected or non-manifold mesh manually")
    person.apply_scale((height - 11.7) / person.extents[2])
    center = person.bounds.mean(axis=0)
    person.apply_translation([-center[0], -center[1], 11.7 - person.bounds[0, 2]])
    if max(person.extents[:2]) > 230:
        raise ValueError("Too wide for the production margin. Review the group layout")
    feet = person.vertices[person.vertices[:, 2] <= 12]
    if not len(feet) or np.any((feet[:, 0] / (width/2 - 1))**2 + (feet[:, 1] / (depth/2 - 1))**2 >= 1) or feet[:, 1].min() < 1 - front:
        raise ValueError("Reposition the feet inside the shared base")
    base = tm.creation.cylinder(radius=1, height=12, sections=160)
    base.apply_scale([width/2, depth/2, 1])
    base.apply_translation([0, 0, 6])
    flat = tm.creation.box([width + 8, depth, 20]).apply_translation([0, -front - depth/2, 6])
    recess = tm.creation.cylinder(
        radius=14.15, height=2.2, sections=120
    ).apply_translation([0, 0, 0.1])
    base = tm.boolean.difference([base, flat, recess], engine="manifold")
    parts = letters(text, font, width, front) if text.strip() else []
    merged = tm.boolean.union([person, base, *parts], engine="manifold")
    if (
        not merged.is_volume
        or merged.body_count != 1
        or abs(merged.extents[2] - height) > 0.01
    ):
        raise ValueError("Check feet, lettering and base connection manually")
    return merged


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("source", type=Path)
    cli.add_argument("target", type=Path)
    cli.add_argument("--people", type=int, choices=sorted(PRODUCTS), default=1)
    cli.add_argument("--text", default="")
    cli.add_argument("--font", type=Path)
    cli.add_argument("--up", choices=["z", "y"], default="z")
    args = cli.parse_args()
    if args.target.exists() or args.target.suffix.lower() != ".stl":
        cli.error("Choose a new STL filename")
    if args.text and not args.font:
        cli.error("A licensed font is required")
    model = tm.load_mesh(args.source, process=True)
    mesh = prepare(model, args.text, args.font, args.up, args.people)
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
