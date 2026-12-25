import json
import tempfile
from pathlib import Path
import unittest
from unittest.mock import patch

import numpy as np
import trimesh as tm

import print_check as check
import workshop as pc
from prepare import prepare


def plate():
    return tm.creation.box([40, 40, 0.8]).apply_translation([0, 0, 0.4])


class PrintCheckTests(unittest.TestCase):
    def test_area_weighted_plate_wall_and_markers(self):
        result, _ = check.scan(plate(), 1, count=5000)
        self.assertFalse(result["blocked"])
        self.assertTrue(result["watertight"])
        self.assertEqual(result["crossings"], 0)
        self.assertEqual(result["nonmanifold"], 0)
        self.assertAlmostEqual(result["minimum"], 0.8, places=4)
        self.assertAlmostEqual(result["percent"], 100 * 40 / (40 + 1.6), delta=0.12)
        self.assertLessEqual(len(result["markers"]), 256)
        self.assertEqual(result["markers"][0][3], 0.8)
        self.assertEqual(check.scan(plate(), 0.8, count=1500)[0]["thin"], 0)
        self.assertLess(len(json.dumps(result)), 64000)

    def test_topology_and_bed_failures(self):
        shape = plate()
        incomplete = tm.Trimesh(shape.vertices, shape.faces[1:], process=False)
        broken = check.scan(incomplete, 1)[0]
        self.assertEqual(broken["opened"], 3)
        self.assertTrue(broken["blocked"])
        duplicated = tm.Trimesh(
            shape.vertices, np.vstack([shape.faces, shape.faces[0]]), process=False
        )
        self.assertEqual(check.scan(duplicated, 1)[0]["nonmanifold"], 3)
        joined = shape + plate().apply_translation([1, 1, 0.1])
        result = check.scan(joined, 1)[0]
        self.assertGreater(result["crossings"], 0)
        self.assertEqual(result["bodies"], 2)
        self.assertTrue(result["blocked"])
        shape.apply_translation([0, 0, 2])
        self.assertTrue(check.scan(shape, 1, count=500)[0]["blocked"])

    def test_reinforcement_rechecked_preserves_head_and_base(self):
        path = np.array(
            [
                [0, 0],
                [9, 0],
                [9, 12],
                [2, 12],
                [2, 18],
                *[[0.4, z] for z in np.linspace(19, 38, 96)],
                [2, 39],
                [2, 96],
                [0, 96],
            ]
        )
        mesh = tm.creation.revolve(path, sections=16)
        with tempfile.TemporaryDirectory() as folder:
            file = Path(folder) / "refined.stl"
            original = mesh.export(file)
            mesh = tm.load_mesh(file)
            reject = check.inspect_file(
                file, 1, lambda _: None, True, lambda *_: False, count=15000
            )
            self.assertEqual(reject["changed"], 0)
            self.assertEqual(file.read_bytes(), original)
            result = check.inspect_file(file, 1, lambda _: None, True, count=15000)
            self.assertFalse(result["blocked"])
            self.assertGreater(result["changed"], 0)
            self.assertLess(result["percent"], result["before"])
            out = tm.load_mesh(file)
            self.assertTrue(out.is_volume)
            fixed = lambda m: {tuple(p) for p in m.vertices if p[2] <= 14 or p[2] > 46}
            self.assertEqual(fixed(mesh), fixed(out))

    def test_glb_in_meters_and_wall_threshold(self):
        shape = plate()
        shape.apply_transform(tm.transformations.rotation_matrix(-np.pi / 2, [1, 0, 0]))
        shape.apply_scale(0.001)
        check.orient(shape, "y")
        self.assertAlmostEqual(shape.extents[2], 0.8, places=5)
        self.assertEqual(check.threshold({}), 1)
        self.assertEqual(check.threshold({"wall_mm": "1.2"}), 1.2)
        for value in ["nan", "inf", 0, 8]:
            with self.assertRaises(ValueError):
                check.threshold({"wall_mm": value})

    def test_standalone_check_and_failed_slice_skip_paid_and_machine_work(self):
        for mode in ("check", "slice"):
            task = dict(
                id=8,
                revision=3,
                source="old.stl",
                inspection=mode,
                step="slice" if mode == "slice" else "refine",
                people=1,
            )
            solid = prepare(tm.creation.box([10, 10, 98]))
            if mode == "slice":
                solid.update_faces(np.arange(1, len(solid.faces)))
            data = solid.export(file_type="stl")

            def download(url, secret, file, cb, **kwargs):
                file.write_bytes(data)

            reports = []

            def api(url, secret, body, **kwargs):
                self.assertTrue(url.endswith(("/report", "/inspection")))
                if url.endswith("/inspection"):
                    reports.append(body["report"])
                return {}

            cfg = dict(token="fixture", site="https://example.org")
            with (
                patch.object(pc, "download_model", download),
                patch.object(pc, "call", api),
                patch.object(pc, "plan_work") as ai,
                patch.object(pc, "slice_model") as studio,
            ):
                self.assertEqual(pc.execute(cfg, task), mode == "check")
                self.assertEqual(len(reports), 1)
                self.assertEqual(reports[0]["blocked"], mode == "slice")
                self.assertEqual(reports[0]["changed"], 0)
                ai.assert_not_called()
                studio.assert_not_called()

    def test_engraved_export(self):
        mesh = prepare(tm.creation.box([10, 12, 100]), text="星光 A")
        with tempfile.TemporaryDirectory() as folder:
            f = Path(folder) / "base.stl"
            mesh.export(f)
            result = check.inspect_file(f, 1, lambda _: None, count=2000)
            self.assertFalse(result["blocked"])
            self.assertGreater(result["overhang"], 0)
            self.assertGreater(result["contact"], 100)
            self.assertEqual(result["crossings"], 0)
