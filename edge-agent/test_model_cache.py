from io import BytesIO
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock, patch
from urllib.error import HTTPError

import model_cache as mc
import workshop as pc


class ModelCacheTests(unittest.TestCase):
    def setUp(self):
        tmp = self.enterContext(tempfile.TemporaryDirectory())
        self.work = Path(tmp)
        self.root = self.work / "ModelCache"
        self.enterContext(patch.object(mc, "directory", return_value=self.root))
        self.cfg = dict(site="https://fixture.example", token="node")
        self.cache = mc.ModelCache(self.cfg)
        self.source = self.work / "input.glb"
        self.source.write_bytes(b"mesh")
        self.key = "a" * 40 + ".glb"
        self.other = "b" * 40 + ".glb"

    def read(self, key):
        out = BytesIO()
        return self.cache.restore(key, 4, out), out.getvalue()

    def test_capacity_for_old_configs_and_fractional_limits(self):
        self.assertEqual(mc.capacity({}), 2 << 30)
        self.assertEqual(mc.capacity({"cache_gb": "0.5"}), 512 << 20)
        self.assertEqual(mc.capacity({"cache_gb": "0"}), 0)
        for bad in ("-1", "nan", "1e5", "", "2 GB", "0.0001"):
            with self.assertRaises(ValueError):
                mc.capacity({"cache_gb": bad})

    def test_fresh_task_grant_hits_without_any_storage_transfer(self):
        self.cache.store(self.key, self.source)
        output = self.work / "copy.glb"
        with patch.object(pc, "get_source", return_value=("https://storage.example/new", {}, 4, float("inf"))) as grant, \
                patch.object(pc, "build_opener") as op:
            self.assertTrue(pc.download_model("control", "node", output, Mock(),
                                              cache=mc.ModelCache(self.cfg), key=self.key))
            grant.assert_called_once_with("control", "node")
            op.return_value.open.assert_not_called()
        output.write_bytes(b"edit")
        self.assertEqual(self.read(self.key), (True, b"mesh"))
        self.assertFalse(self.read(self.other)[0])
        for cfg in (dict(self.cfg, site="https://another.example"), dict(self.cfg, token="rotated")):
            self.assertFalse(mc.ModelCache(cfg).restore(self.key, 4, BytesIO()))
        self.assertFalse(self.cache.restore(self.key, 3, BytesIO()))

    def test_cancelled_task_must_not_read_cached_data(self):
        self.cache.store(self.key, self.source)
        with patch.object(pc, "get_source", side_effect=HTTPError("control", 409, "", {}, None)), \
                patch.object(self.cache, "restore") as restore, self.assertRaisesRegex(pc.DownloadError, "409"):
            pc.download_model("control", "node", self.work / "copy.glb", Mock(), cache=self.cache, key=self.key)
        restore.assert_not_called()

    def test_same_size_corruption_redownloads_from_byte_zero(self):
        self.cache.store(self.key, self.source)
        next(self.root.glob("*.glb")).write_bytes(b"oops")
        output = self.work / "copy.glb"
        response = BytesIO(b"mesh")
        response.status, response.headers = 200, {"Content-Length": "4"}
        with patch.object(pc, "get_source", return_value=("https://storage.example/new", {}, 4, float("inf"))), \
                patch.object(pc, "build_opener") as op:
            op.return_value.open.return_value = response
            self.assertFalse(pc.download_model("control", "node", output, Mock(), cache=self.cache, key=self.key))
            self.assertEqual(op.return_value.open.call_args.args[0].get_header("Range"), "bytes=0-3")
        self.assertEqual(output.read_bytes(), b"mesh")
        self.assertEqual(mc.usage(), 0)

    def test_recent_use_wins_eviction_and_clear_leaves_other_files(self):
        self.cache.limit = 8
        self.cache.store(self.key, self.source)
        self.cache.store(self.other, self.source)
        for path, _ in mc.entries(self.root):
            os.utime(path, (1000000000, 1000000000))
        self.assertTrue(self.read(self.key)[0])
        third = "c" * 40 + ".glb"
        self.cache.store(third, self.source)
        self.assertEqual(mc.usage(), 8)
        self.assertFalse(self.read(self.other)[0])
        self.assertTrue(self.read(self.key)[0])
        self.assertTrue(self.read(third)[0])
        self.assertTrue(mc.trim(4))
        self.assertEqual(mc.usage(), 4)
        unrelated = self.root / "other.stl"
        unrelated.write_bytes(b"manual")
        (self.root / ("f"*32 + ".part")).write_bytes(b"unfinished")
        self.assertTrue(mc.trim(0))
        self.assertEqual(mc.usage(), 0)
        self.assertEqual(unrelated.read_bytes(), b"manual")

    def test_disabled_oversized_or_unconfirmed_files_are_skipped(self):
        for key in (None, "bad.glb", "../" + self.key, "d"*40 + ".3mf", "e"*40 + ".stl"):
            self.cache.store(key, self.source)
        for limit in (0, 3):
            self.cache.limit = limit
            self.cache.store(self.key, self.source)
        self.assertFalse(self.root.exists())

    def test_resumable_blocks_are_scoped_verified_and_evicted_as_a_group(self):
        self.cache.limit = 12
        self.assertTrue(self.cache.checkpoint(self.key, 12, self.source, 0))
        self.source.write_bytes(b"meshmore")
        self.assertTrue(self.cache.checkpoint(self.key, 12, self.source, 4))
        self.assertFalse(self.cache.restore(self.key, 12, BytesIO()))
        self.assertEqual(mc.usage(), 8)
        self.assertEqual(self.cache.resume(self.other, 12, BytesIO()), 0)
        rotated = mc.ModelCache(dict(self.cfg, token="changed"))
        self.assertEqual(rotated.resume(self.key, 12, BytesIO()), 0)
        next(self.root.glob("*-12-4-*.resume")).write_bytes(b"oops")
        result = BytesIO()
        self.assertEqual(self.cache.resume(self.key, 12, result), 4)
        self.assertEqual(result.getvalue(), b"mesh")
        self.assertTrue(self.cache.checkpoint(self.key, 12, self.source, 4))
        self.assertTrue(mc.trim(7))
        self.assertEqual(mc.usage(), 0)

    def test_oversize_and_changed_size_never_resume(self):
        self.cache.limit = 8
        self.assertFalse(self.cache.checkpoint(self.key, 9, self.source, 0))
        self.assertTrue(self.cache.checkpoint(self.key, 8, self.source, 0))
        out = BytesIO()
        self.assertEqual(self.cache.resume(self.key, 7, out), 0)
        self.assertEqual(out.getvalue(), b"")
        self.assertEqual(mc.usage(), 0)

    def test_partial_write_and_unavailable_cache_never_publish(self):
        with patch.object(mc, "copy_digest", side_effect=OSError("full")):
            self.cache.store(self.key, self.source)
        self.assertEqual(mc.usage(), 0)
        with patch.object(mc, "exclusive", side_effect=OSError("locked")):
            self.cache.store(self.key, self.source)
            self.assertEqual(self.read(self.key), (False, b""))
        self.assertEqual(mc.usage(), 0)
