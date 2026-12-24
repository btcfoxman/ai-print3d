import io
import json
import unittest
from unittest.mock import patch

import numpy as np
import trimesh as tm
from PIL import Image

import portrait
from surface import Camera, Review, sculpt
import workshop as pc


def model():
    return tm.creation.icosphere(subdivisions=5, radius=18).apply_translation(
        [0, 0, 80]
    )


class TestPortrait(unittest.TestCase):
    def test_view_to_face_and_real_mesh_edit(self):
        mesh = model()
        prior = mesh.vertices.copy()
        task = dict(instruction="抬高鼻尖", people=1)
        replies = iter(
            [
                dict(
                    decision="edit",
                    reason="鼻尖偏平",
                    faces=[dict(view=0, x=500, y=500, span=800)],
                ),
                dict(
                    decision="edit",
                    reason="抬高鼻尖",
                    strokes=[
                        dict(
                            crop=1,
                            feature="nose",
                            x=500,
                            y=500,
                            radius=4,
                            move=[0, 0, 0.55],
                        )
                    ],
                ),
                dict(decision="accept", reason="鼻尖符合预期"),
            ]
        )
        requests = []

        def ask(msg):
            requests.append(msg[1]["content"])
            return next(replies)

        result = portrait.repair(
            mesh, task, [("mono", Image.new("L", (32, 32)))], ask, lambda _: None
        )
        self.assertIn("鼻部", result)
        self.assertTrue(mesh.is_volume)
        self.assertEqual(len(requests), 3)
        self.assertNotEqual(requests[-1][-1], requests[-1][-3])
        self.assertGreater(np.max(prior[:, 1] - mesh.vertices[:, 1]), 0.52)
        np.testing.assert_array_equal(
            mesh.vertices[prior[:, 1] > -17], prior[prior[:, 1] > -17]
        )
        self.assertAlmostEqual(mesh.extents[2], 36)
        reread = tm.load_mesh(io.BytesIO(mesh.export(file_type="stl")), file_type="stl")
        self.assertTrue(reread.is_volume)
        self.assertLess(reread.bounds[0, 1], -18.52)

    def test_brush_keeps_rim_vertex_connected_by_edge_of_clipped_triangle(self):
        # Uneven triangulation like a facial detail. A rim vertex shares
        # an edge with the patch but neither adjacent triangle fits wholly.
        pts = np.random.default_rng(4).normal(size=(4200, 3))
        pts /= np.linalg.norm(pts, axis=1)[:, None]
        mesh = tm.convex.convex_hull(pts * 18 + [0, 0, 80])
        center = np.array([0, -18, 80])
        original = mesh.vertices.copy()
        patch = np.linalg.norm(original - center, axis=1) < 3
        complete = mesh.faces[patch[mesh.faces].all(axis=1)]
        rim = np.setdiff1d(np.flatnonzero(patch), complete)
        self.assertGreater(len(rim), 0)
        count = sculpt(mesh, [(center, 3, np.array([0, -0.1, 0]))])
        self.assertEqual(count, patch.sum())
        self.assertTrue((mesh.vertices[rim, 1] < original[rim, 1]).all())
        np.testing.assert_array_equal(mesh.vertices[~patch], original[~patch])
        self.assertTrue(mesh.is_volume)

    def test_brush_rejects_other_surface_excess_and_base(self):
        mesh = model()
        for pos, move in [
            ([0, -18, 80], [0, 0, 1]),
            ([0, -18, 11], [0, 0, 0.2]),
            ([0, -18, 80], [np.nan, 0, 0]),
        ]:
            with self.assertRaises(Review):
                sculpt(mesh, [(pos, 4, move)])
        adjacent = mesh.copy().apply_translation([0, -37, 0])
        pair = mesh + adjacent
        prior = pair.vertices.copy()
        with self.assertRaisesRegex(Review, "多个表面"):
            sculpt(pair, [([0, -18, 80], 4, [0, 0, 0.3])])
        np.testing.assert_array_equal(pair.vertices, prior)

    def test_depth_edges_and_oblique_views_follow_off_center_person(self):
        mesh = model().apply_translation([60, 25, 0])
        cam = Camera(0, 60, 80, 42, 128)
        image, depth = cam.render(mesh)
        original = depth.copy()
        depth[:, 67:71] -= 3
        overlay = np.asarray(cam.boundaries(image, depth))
        np.testing.assert_array_equal(overlay[64, 67], [255, 151, 31])
        self.assertTrue((overlay[64, 40] == image.getpixel((40, 64))).all())
        for angle in (-48, 28):
            side = cam.oblique(original, angle)
            self.assertEqual(side.yaw, angle)
            self.assertGreater(np.isfinite(side.render(mesh)[1]).sum(), 10000)

    def test_depth_selects_nearest_surface_even_if_back_mesh_rendered_last(self):
        mesh = model()
        cam = Camera(0, 0, 80, 42, 128)
        _, depth = cam.render(mesh + mesh.copy().apply_translation([0, 60, 0]))
        self.assertAlmostEqual(cam.hit(depth, 500, 500)[1], -18, delta=0.05)
        with self.assertRaises(Review):
            cam.hit(depth, 1, 1)

    def test_remodel_preserves_existing_result(self):
        cfg = dict(
            site="https://example.org",
            token="fixture",
            ai="https://example.net",
            model="vision",
        )
        task = dict(
            id=3,
            source="input.stl",
            people=1,
            revision=2,
            refs=["mono"],
            instruction="修复眼睛",
            step="refine",
            continuing=True,
        )
        mesh = tm.creation.cylinder(radius=12, height=120).apply_translation([0, 0, 60])
        reports = []

        def api(url, secret, body, **kwargs):
            if url.endswith("/report"):
                reports.append(body)
                return {}
            self.assertTrue(url.endswith("/chat/completions"))
            return {
                "choices": [
                    {
                        "message": {
                            "content": json.dumps(
                                dict(decision="remodel", reason="五官缺失")
                            )
                        }
                    }
                ]
            }

        with (
            patch.object(pc, "download_model"),
            patch.object(pc, "load_model", return_value=(mesh, "z")),
            patch.object(
                pc, "read_reference", return_value=Image.new("RGB", (8, 8))
            ) as read,
            patch.object(pc, "call", api),
            patch.object(pc, "upload_result") as upload,
        ):
            self.assertFalse(pc.execute(cfg, task))
            upload.assert_not_called()
            self.assertEqual(read.call_args.args[-1], "mono")
            self.assertTrue(reports[-1]["failed"])
            self.assertIn("建议重新建模", reports[-1]["message"])

    def test_visual_request_logs_omit_image_and_echo(self):
        payload = dict(
            messages=portrait.messages(
                "test", {}, [("ref", Image.new("RGB", (10, 10)))]
            )
        )
        with (
            patch.object(pc, "record") as record,
            patch.object(pc, "build_opener") as client,
        ):
            reply = client.return_value.open.return_value.__enter__.return_value
            reply.read.return_value = json.dumps(payload).encode()
            reply.status = 200
            pc.call("https://example.org/chat/completions", "fixture", payload)
            self.assertIn("omitted", str(record.call_args))
            self.assertNotIn("base64", str(record.call_args))
