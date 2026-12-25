import unittest
from pathlib import Path
from queue import Queue
from tempfile import TemporaryDirectory
from unittest.mock import patch
from zipfile import ZipFile

import print_station as desk


class StationTest(unittest.TestCase):
    def setUp(self):
        temp = TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.folder = Path(temp.name)
        studio = self.folder / "Bambu Studio.exe"
        studio.touch()
        self.slice = self.folder / "output.3mf"
        with ZipFile(self.slice, "w") as archive:
            archive.writestr("Metadata/plate_1.gcode", "G1 X2 E1")
        self.job = dict(id="a"*28, key="b"*40+".3mf", state="review", revision=5, people=2, task=44)
        self.inbox = [self.job]
        self.station = desk.Station(dict(site="https://example.org", token="secret", studio=studio), Queue())
        self.station.folder = self.folder
        self.posts = []
        def api(url, secret, body=None, **_):
            self.assertEqual(secret, "secret")
            if body is None:
                self.assertEqual(url, self.station.url)
                return dict(station="abc123", jobs=self.inbox)
            action = url.rsplit("/", 1)[-1]
            self.posts.append((action, body))
            self.inbox = [] if action == "return-print" else [dict(self.job, revision=6, state="claimed")]
            return {"ok": True}
        self.enterContext(patch.object(desk.pc, "call", api))
        self.launch = self.enterContext(patch.object(desk.subprocess, "Popen"))
        self.station.sync()

    def saved(self, key=None, task=44):
        self.station.saved(key, self.slice, task)
        self.station.handle(self.station.commands.get_nowait())

    def test_only_the_returned_slice_is_opened_and_review_is_explicit(self):
        station = self.station
        station.handle(("approve-slice", self.job, ""))
        self.saved(task=43)
        self.saved("f"*40+".3mf")
        self.launch.assert_not_called()
        self.saved(self.job["key"])
        self.launch.assert_called_once()
        exe, path = self.launch.call_args.args[0]
        self.assertTrue(Path(exe).samefile(station.cfg["studio"]))
        self.assertTrue(path.endswith(".gcode.3mf"))
        self.assertEqual(Path(path).read_bytes(), self.slice.read_bytes())
        self.assertFalse(self.posts)
        station.handle(("approve-slice", self.job, ""))
        self.assertEqual(self.posts, [("approve-slice", dict(key=self.job["key"], revision=5, confirmed=True, note=""))])
        station.handle(("approve-slice", self.job, ""))
        self.assertEqual(len(self.posts), 1)
        station.handle(("return-print", station.jobs[0], "设备维护"))
        self.assertEqual(self.posts[-1][0], "return-print")
        self.assertFalse(station.jobs or Path(path).exists())

    def test_modified_preview_and_stale_assignment_cannot_be_approved(self):
        self.saved()  # lost upload acknowledgment, match immutable task ID
        station = self.station
        path, _ = station.files[self.job["key"]]
        path.write_bytes(b"changed")
        station.handle(("approve-slice", self.job, ""))
        self.assertFalse(self.posts or station.opened)
        self.inbox = [dict(self.job, state="assigned", revision=8)]
        station.sync()
        assigned = station.jobs[0]
        def download(url, token, dest, progress):
            self.assertTrue(url.endswith("/file?revision=8"))
            dest.write_bytes(self.slice.read_bytes())
            self.inbox = []
        with patch.object(desk.pc, "download_model", download), self.assertRaises(InterruptedError):
            station.handle(("open", assigned, ""))
        self.launch.assert_called_once()
        self.assertFalse(self.posts)

    def test_reassigned_slice_needs_fresh_preview(self):
        self.inbox = [dict(self.job, state="assigned")]
        self.station.sync()
        job = self.inbox[0]
        self.station.handle(("claim-print", job, ""))
        self.assertFalse(self.posts)
        with patch.object(desk.pc, "download_model", lambda url, token, dest, cb: dest.write_bytes(self.slice.read_bytes())):
            self.station.handle(("open", job, ""))
        self.station.handle(("claim-print", job, ""))
        self.assertEqual(self.posts[0][0], "claim-print")
        self.assertEqual(len(self.posts), 1)
