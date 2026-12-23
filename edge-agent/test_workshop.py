from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
from zipfile import ZipFile

import trimesh as tm
import workshop as pc


class WorkshopTest(unittest.TestCase):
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
            task = dict(id=1, source="mesh.stl", people=1, engraving="ABC", step="refine", revision=2, instruction="", cut=0)
            files = []
            def api(url, key, body=None, output=None):
                if url.endswith("/chat/completions"):
                    self.assertEqual(key, "local")
                    self.assertNotIn("ABC", str(body))
                    plan = {k:v[0] for k,v in pc.SCHEMA[task["step"]].items()}
                    return {"choices":[{"message":{"content": pc.json.dumps(plan)}}]}
                self.assertEqual(key, "node")
                if output:
                    output.write_bytes(source if not files else files[-1])
                elif "result?" in url:
                    files.append(body)
                    return {"offset":len(body), "key":"ok"}
                else:
                    self.assertFalse(body["failed"])
            def studio(command, **kwargs):
                self.assertNotIn("--print", command)
                tuned = Path(kwargs["cwd"]) / "process.json"
                self.assertEqual(pc.json.loads(tuned.read_text())["wall_loops"], "2")
                with ZipFile(command[command.index("--export-3mf")+1], "w") as z:
                    z.writestr("Metadata/plate_1.gcode", "G1 X2 E1")
            with patch.object(pc, "call", api), patch.object(pc.subprocess, "run", studio):
                self.assertTrue(pc.execute(cfg, task))
                task.update(id=2, step="slice", revision=4)
                self.assertTrue(pc.execute(cfg, task))
                self.assertEqual(len(files), 2)
                self.assertTrue(files[-1].startswith(b"PK"))
