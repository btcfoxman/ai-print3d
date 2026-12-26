import tempfile
import unittest
from pathlib import Path

import numpy as np
import trimesh as tm

from prepare import PRODUCTS, lettering_shape, load_model, prepare


class PrintTests(unittest.TestCase):
    def assert_square_recess(self, mesh):
        # Measure the actual downward-facing surface, not the cutter dimensions.
        floor = np.isclose(mesh.triangles[:, :, 2], 1.2).all(axis=1)
        self.assertAlmostEqual(mesh.area_faces[floor].sum(), 28.3**2, places=3)
        self.assertTrue((mesh.face_normals[floor, 2] < -0.99999).all())
        points = mesh.triangles[floor, :, :2].reshape(-1, 2)
        np.testing.assert_allclose(points.min(axis=0), [-14.15, -14.15], atol=1e-5)
        np.testing.assert_allclose(points.max(axis=0), [14.15, 14.15], atol=1e-5)
        # Each wall runs vertically to the open mouth at bed level.
        walls = (mesh.triangles[:, :, 2].min(axis=1) < 0.001) & (
            np.isclose(mesh.triangles[:, :, 2].max(axis=1), 1.2)
        )
        self.assertAlmostEqual(mesh.area_faces[walls].sum(), 4 * 28.3 * 1.2, places=3)
        self.assertTrue((np.abs(mesh.face_normals[walls, 2]) < 1e-5).all())

    def test_glb_transforms_and_stl(self):
        with tempfile.TemporaryDirectory() as folder:
            source = Path(folder) / "couple.glb"
            scene = tm.Scene()
            for x in (-15, 15):
                scene.add_geometry(tm.creation.box([10, 100, 12]),
                                   transform=tm.transformations.translation_matrix([x, 50, 0]))
            source.write_bytes(scene.export(file_type="glb"))
            mesh, up = load_model(source)
            self.assertEqual(up, "y")
            self.assertAlmostEqual(mesh.extents[0], 40)
            result = prepare(mesh, up=up, people=2)
            self.assertTrue(result.is_volume)
            self.assertEqual(result.body_count, 1)
            target = source.with_suffix(".stl")
            result.export(target)
            printed, up = load_model(target)
            self.assert_square_recess(printed)
            self.assertEqual(up, "z")
            self.assertAlmostEqual(printed.extents[2], PRODUCTS[2]["height"], places=2)

    def test_replace_generated_base(self):
        body = tm.creation.box([10, 12, 92]).apply_translation([0, 0, 54])
        platform = tm.creation.box([90, 70, 10]).apply_translation([0, 0, 5])
        source = tm.boolean.union([body, platform], engine="manifold")
        printed = prepare(source, base_cut_percent=10)
        self.assert_square_recess(printed)
        self.assertEqual(printed.body_count, 1)
        self.assertAlmostEqual(printed.extents[0], PRODUCTS[1]["width"], places=2)
        self.assertAlmostEqual(printed.extents[2], PRODUCTS[1]["height"], places=2)

    def test_shared_base(self):
        for n, spec in PRODUCTS.items():
            with self.subTest(people=n):
                figures = []
                for i in range(n):
                    x, y = ((i % 3) * 40 + (i // 3) * 15, (i // 3) * 34) if n == 6 else (i * 30, 0)
                    figures.append(tm.creation.box([10, 12, 110]).apply_translation([x, y, 55]))
                mesh = prepare(tm.util.concatenate(figures), people=n)
                self.assert_square_recess(mesh)
                self.assertTrue(mesh.is_volume)
                self.assertEqual(mesh.body_count, 1)
                self.assertAlmostEqual(mesh.extents[2], spec["height"], places=2)
                self.assertAlmostEqual(mesh.extents[0], spec["width"], places=2)

    def test_art_lettering(self):
        for n, text in [(1, "MIA"), (2, "Luna & Leo"), (3, "我们仨 2026")]:
            with self.subTest(text=text):
                person = tm.creation.box([12, 12, 100])
                mesh = prepare(person, text=text, people=n)
                self.assert_square_recess(mesh)
                self.assertTrue(mesh.is_volume)
                self.assertEqual(mesh.body_count, 1)
                self.assertAlmostEqual(mesh.bounds[0, 1], -round(PRODUCTS[n]["depth"] * 0.395) - 0.8, places=2)
        left, bottom, right, top = lettering_shape("爱" * 18, None, 76).bounds
        self.assertLessEqual(right - left, 41.81)
        self.assertGreaterEqual(top - bottom, 2.99)
        with self.assertRaisesRegex(ValueError, "Missing glyph"):
            lettering_shape("\U0010ffff", None, 76)

    def test_reject_overhang_and_floating_parts(self):
        with self.assertRaisesRegex(ValueError, "wide"):
            prepare(tm.creation.box([260, 20, 100]), people=5)
        with self.assertRaisesRegex(ValueError, "feet"):
            prepare(tm.creation.box([110, 20, 100]), people=1)
        person = tm.creation.box([15, 15, 100])
        floating = person.copy().apply_translation([32, 0, 20])
        with self.assertRaisesRegex(ValueError, "connection"):
            prepare(tm.util.concatenate([person, floating]), people=2)
