import unittest

import trimesh as tm

from prepare import PRODUCTS, lettering_shape, prepare


class PrintTests(unittest.TestCase):
    def test_shared_base(self):
        for n, spec in PRODUCTS.items():
            with self.subTest(people=n):
                figures = []
                for i in range(n):
                    x, y = ((i % 3) * 40 + (i // 3) * 15, (i // 3) * 34) if n == 6 else (i * 30, 0)
                    figures.append(tm.creation.box([10, 12, 110]).apply_translation([x, y, 55]))
                mesh = prepare(tm.util.concatenate(figures), people=n)
                self.assertTrue(mesh.is_volume)
                self.assertEqual(mesh.body_count, 1)
                self.assertAlmostEqual(mesh.extents[2], spec["height"], places=2)
                self.assertAlmostEqual(mesh.extents[0], spec["width"], places=2)

    def test_art_lettering(self):
        for n, text in [(1, "MIA"), (2, "Luna & Leo"), (3, "我们仨 2026")]:
            with self.subTest(text=text):
                person = tm.creation.box([12, 12, 100])
                mesh = prepare(person, text=text, people=n)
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
