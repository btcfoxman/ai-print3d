import unittest

import trimesh as tm

from prepare import PRODUCTS, prepare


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

    def test_reject_overhang_and_floating_parts(self):
        with self.assertRaisesRegex(ValueError, "wide"):
            prepare(tm.creation.box([260, 20, 100]), people=5)
        with self.assertRaisesRegex(ValueError, "feet"):
            prepare(tm.creation.box([110, 20, 100]), people=1)
        person = tm.creation.box([15, 15, 100])
        floating = person.copy().apply_translation([32, 0, 20])
        with self.assertRaisesRegex(ValueError, "connection"):
            prepare(tm.util.concatenate([person, floating]), people=2)
