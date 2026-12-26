from io import BytesIO
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
from zipfile import ZipFile

import numpy as np
import trimesh as tm
from PIL import Image
import workshop as pc
from pedestal import measure, accepted_cut, UncertainBase


class WorkshopTest(unittest.TestCase):
    def test_local_checks_show_missing_fields_without_secrets_or_network(self):
        cfg = {"site": "https://example.org", "ai": "http://127.0.0.1:1234/v1",
               "token": "private-node-token", "ai_key": "private-ai-key", "model": ""}
        with patch.object(pc, "call") as request:
            errors = "\n".join(pc.issues(cfg))
            request.assert_not_called()
        self.assertNotIn("private", errors)
        self.assertIn("节点令牌", errors)
        self.assertIn("模型名", errors)
        for field in pc.FILES:
            self.assertIn(field, errors)

    def test_automatic_pedestal(self):
        base = tm.creation.box([90, 70, 10]).apply_translation([0, 0, 5])
        subject = tm.creation.box([12, 12, 92]).apply_translation([0, 0, 54])
        mesh = tm.boolean.union([base, subject], engine="manifold")
        boundary, evidence = measure(mesh)
        self.assertAlmostEqual(boundary, 10.1, places=2)
        self.assertEqual(evidence["evidence"], "flat_wide_ledge")
        self.assertIsNone(measure(subject)[0])
        for decision in ("absent", "review", 10):
            with self.assertRaises(UncertainBase):
                accepted_cut(boundary, decision)
        with self.assertRaises(UncertainBase):
            accepted_cut(None, "remove")
        with self.assertRaises(UncertainBase):
            measure(tm.creation.box([70, 50, 100]))
        with tempfile.TemporaryDirectory() as folder:
            target = Path(folder) / "refined.stl"
            mesh.apply_scale(.001)
            mesh.apply_transform(tm.transformations.rotation_matrix(-1.57079632679, [1,0,0]))
            pc.refine(mesh, "y", dict(people=1,engraving="ABC"),
                      dict(weld_digits=7, smooth_passes=0, pedestal="remove"), target)
            final, _ = pc.load_model(target)
            self.assertTrue(final.is_volume)
            self.assertAlmostEqual(final.extents[0], pc.PRODUCTS[1]["width"], places=2)

    def test_rounded_wide_contact_preserves_height(self):
        # Similar height/area envelope to an AI dome, without customer geometry.
        import numpy as np
        profile = np.array([[0,0],[48,0],[48,9.7],[33,11.3],[33,100],[0,100]],float)
        mesh = tm.creation.revolve(profile, sections=96)
        mesh.apply_scale([1,.92,1])
        boundary, evidence = measure(mesh)
        self.assertAlmostEqual(boundary, 11.45, places=2)
        self.assertEqual(evidence["evidence"], "rounded_plinth")
        with tempfile.TemporaryDirectory() as folder:
            target = Path(folder)/"pair.stl"
            status=pc.refine(mesh,"z",dict(people=2,engraving="ABC",cut=None),
                             dict(weld_digits=7,smooth_passes=0,pedestal="remove"),target)
            final,_=pc.load_model(target)
            self.assertIn("底座已加大", status)
            self.assertTrue(pc.has_qr_recess(final))
            self.assertTrue(final.is_volume)
            self.assertEqual(final.body_count,1)
            self.assertAlmostEqual(final.extents[2],135,places=2)
            self.assertGreaterEqual(final.extents[0],116)
            self.assertLessEqual(max(final.extents),230)

    def test_continue_refinement_upgrades_round_pocket_once_even_when_face_is_kept(self):
        base = tm.creation.box([76, 68, 12]).apply_translation([0, 0, 6])
        body = tm.creation.box([10, 10, 110]).apply_translation([0, 0, 65])
        text = tm.creation.box([6, 1, 4]).apply_translation([0, -34.3, 6])
        old = tm.creation.cylinder(radius=14.15, height=2.2, sections=120)
        old.apply_translation([0, 0, 0.1])
        original = tm.boolean.union([base, body, text], engine="manifold")
        source = tm.boolean.difference([original, old], engine="manifold")
        self.assertFalse(pc.has_qr_recess(source))
        task = dict(id=7, step="refine", source="old.stl", revision=1, people=1,
                    instruction="", refs=["mono"], continuing=True)
        cfg = dict(site="https://example.org", token="fixture", ai="https://example.net",
                   model="fixture", cache_gb="0")
        results = []

        def download(url, secret, path, *args, **kwargs):
            source.export(path)

        def upload(route, token, target, *args):
            results.append(pc.load_model(target)[0])
            return "b" * 40 + ".stl"

        def api(url, secret, body, **kwargs):
            if url.endswith("/report"):
                return {}
            return {"choices": [{"message": {"content": '{"decision":"keep","reason":"保留五官"}'}}]}

        with (
            patch.object(pc, "download_model", download),
            patch.object(pc, "read_reference", return_value=Image.new("RGB", (8, 8))),
            patch.object(pc, "call", api),
            patch.object(pc, "upload_result", upload),
        ):
            self.assertTrue(pc.execute(cfg, task))
            upgraded = results[0]
            self.assertTrue(pc.has_qr_recess(upgraded))
            self.assertTrue(upgraded.is_volume)
            self.assertEqual(upgraded.body_count, 1)
            np.testing.assert_allclose(upgraded.bounds, original.bounds, atol=1e-5)
            self.assertAlmostEqual(original.volume - upgraded.volume, 28.3**2 * 1.2, places=3)
            source = upgraded
            self.assertFalse(pc.execute(cfg, task))
            self.assertEqual(len(results), 1)

    def test_only_bounded_parameters(self):
        for payload in [{"shell": "x"}, {"weld_digits": True, "smooth_passes": 2},
                        {"weld_digits": 6, "smooth_passes": 200}]:
            with self.assertRaises(ValueError):
                pc.check_plan("refine", payload)

    def test_refine_then_slice(self):
        with tempfile.TemporaryDirectory() as d:
            profile = Path(d) / "source.json"
            profile.write_text('{"printer":"fixture"}')
            cfg = dict(site="https://example.org", token="node", ai="https://example.net/v1",
                       model="fixture", ai_key="local", studio=profile, machine=profile, process=profile, filament=profile)
            source = tm.creation.cylinder(radius=6, height=100).export(file_type="stl")
            task = dict(id=1, source="a"*40+".stl", people=1, engraving="ABC", step="refine", revision=2, instruction="", cut=None,inspection="refine")
            files = []
            result_key = "b"*40 + ".stl"
            def grant(url, key):
                self.assertTrue(url.endswith("/source"))
                self.assertEqual(key, "node")
                return "https://storage.example/temporary", {}, len(files[0] if files else source), float("inf")

            def api(url, key, body=None, *, timeout=180):
                if url.endswith("/chat/completions"):
                    self.assertEqual(key, "local")
                    self.assertNotIn("ABC", str(body))
                    plan = {k:v[0] for k,v in pc.SCHEMA[task["step"]].items()}
                    if task["step"] == "refine":
                        self.assertIn("narrow_contacts", str(body))
                        plan["pedestal"] = "absent"
                    return {"choices":[{"message":{"content": pc.json.dumps(plan)}}]}
                self.assertEqual(key, "node")
                if url.endswith("/inspection"):
                    self.assertFalse(body["report"]["blocked"])
                    self.assertEqual(body["report"]["crossings"],0)
                    return {"ok":True}
                if "result?" in url:
                    files.append(body)
                    return {"offset":len(body), "key":result_key if task["step"] == "refine" else "e"*40+".3mf"}
                else:
                    self.assertFalse(body["failed"])
            def studio(command, **kwargs):
                self.assertNotIn("--print", command)
                tuned = Path(kwargs["cwd"]) / "process.json"
                self.assertEqual(pc.json.loads(tuned.read_text())["wall_loops"], "2")
                with ZipFile(command[command.index("--export-3mf")+1], "w") as z:
                    z.writestr("Metadata/plate_1.gcode", "G1 X2 E1")
                from unittest.mock import MagicMock
                return MagicMock(returncode=0)
            response = BytesIO(source)
            response.status = 200
            response.headers = {"Content-Length": str(len(source))}
            with patch.object(pc, "call", api), patch.object(pc, "get_source", grant), \
                    patch.object(pc.model_cache, "directory", return_value=Path(d) / "cache"), \
                    patch.object(pc, "build_opener") as opener, patch.object(pc.subprocess, "Popen", studio):
                opener.return_value.open.side_effect = [response]
                previews = {}
                self.assertTrue(pc.execute(cfg, task, preview=lambda k, _, views: previews.update({k: views})))
                self.assertIn("底面二维码方槽", previews["final"][1][0])
                self.assertTrue(pc.has_qr_recess(tm.load_mesh(BytesIO(files[0]), file_type="stl")))
                task.update(id=2, source=result_key, revision=3, inspection="check")
                messages = []
                self.assertTrue(pc.execute(cfg, task, messages.append))
                self.assertTrue(any("复用本地模型缓存" in m for m in messages))
                task.update(id=3, step="slice", revision=4, inspection="slice")
                saved = []
                def ready(key, path, task_id):
                    saved.append((key, path.read_bytes(), task_id))
                self.assertTrue(pc.execute(cfg, task, slice_ready=ready))
                self.assertEqual(saved, [("e"*40+".3mf", files[-1], 3)])
                opener.return_value.open.assert_called_once()
                self.assertEqual(len(files), 2)
                self.assertTrue(files[-1].startswith(b"PK"))
