import tempfile
import unittest
from pathlib import Path
from unittest.mock import Mock, patch
from urllib.error import HTTPError
from urllib.parse import parse_qs, urlsplit

import workshop as pc


class UploadTests(unittest.TestCase):
    def setUp(self):
        work = tempfile.TemporaryDirectory()
        self.addCleanup(work.cleanup)
        self.target = Path(work.name) / "refined.stl"
        self.target.write_bytes(b"data")
        self.report = Mock()
        self.sleep = self.enterContext(patch.object(pc.time, "sleep"))

    def send(self):
        pc.upload_result("https://fixture.example/node/tasks/4/", "node",
                         self.target, 2, self.report, "dimensions")

    def test_signed_multipart_never_relays_bytes_retries_only_failed_part(self):
        from datetime import datetime, timedelta
        self.target.write_bytes(b"a"*(8<<20)+b"b"*400)
        parts=[]
        def control(url,secret,data=None,*,timeout):
            self.assertEqual(secret,"node")
            self.assertNotIsInstance(data,bytes)
            if "receipt?" in url:
                return {"done":True}
            if url.endswith("/complete"):
                self.assertEqual(data["tags"],['"first"','"second"'])
                raise TimeoutError()
            self.assertTrue(url.endswith("/part"))
            parts.append(data["part"])
            return {"method":"PUT", "url":"https://storage.example/test",
                    "headers":{"X-Upload":["tag"]},"size":8<<20 if parts[-1]==1 else 400,
                    "expires_at":(datetime.now()+timedelta(minutes=10)).isoformat()}
        def put(request,timeout):
            self.assertEqual(request.method,"PUT")
            self.assertNotIn("Authorization",request.headers)
            self.assertEqual(request.get_header("X-upload"),"tag")
            self.assertEqual(len(request.data),8<<20 if parts[-1]==1 else 400)
            if len(parts)==2:
                raise TimeoutError()
            result=Mock(status=200,headers={"ETag":'"first"' if parts[-1]==1 else '"second"'})
            result.__enter__=Mock(return_value=result)
            result.__exit__=Mock(return_value=None)
            return result
        with patch.object(pc,"call",control),patch.object(pc,"build_opener") as opener:
            opener.return_value.open=put
            pc.direct_upload("https://fixture.example/node/tasks/4/","node",self.target,2,self.report,"ok")
        self.assertEqual(parts,[1,2,2])

    def test_direct_receipt_returns_the_confirmed_cache_key(self):
        key = "b"*40 + ".stl"
        self.target.write_bytes(b"x"*128)
        part = dict(method="PUT", url="https://storage.example/part", size=128, expires_at="2099-01-01T00:00:00Z")
        with patch.object(pc, "call", side_effect=[part, {"key": key, "offset":128}]), patch.object(pc,"build_opener") as op:
            response = op.return_value.open.return_value.__enter__.return_value
            response.status, response.headers = 200, {"ETag": '"tag"'}
            result = pc.direct_upload("https://fixture.example/node/tasks/4/", "node", self.target, 2, self.report, "ok")
        self.assertEqual(result, key)

    def test_slow_second_chunk_resumes_without_restarting(self):
        raw = bytes(range(256)) * 10001
        self.target.write_bytes(raw)
        offsets = []
        uploaded = bytearray()
        def server(url, secret, data, *, timeout):
            query = parse_qs(urlsplit(url).query)
            offset = int(query["offset"][0])
            offsets.append(offset)
            self.assertLessEqual(len(data), 1 << 20)
            self.assertEqual(offset, len(uploaded))
            if len(offsets) == 2:
                raise TimeoutError()
            uploaded.extend(data)
            if offset:
                self.assertEqual(query["upload"], ["a"*32])
            if len(uploaded) == len(raw):
                return {"key":"stored", "offset":len(raw)}
            return {"offset":len(uploaded), "upload":"a"*32}
        with patch.object(pc, "call", server):
            self.send()
        self.assertEqual(offsets[:3], [0, 256 << 10, 256 << 10])
        self.assertEqual(uploaded, raw)
        self.assertIn("重试", str(self.report.call_args_list))
        self.assertIn("dimensions", self.report.call_args.args[0])

    def test_lost_final_response_checks_receipt(self):
        with patch.object(pc, "call", side_effect=[TimeoutError(), {"done":True}]) as api:
            self.send()
        self.assertEqual(api.call_count, 2)
        self.assertIn("receipt?revision=2", api.call_args.args[0])
        self.sleep.assert_not_called()

    def test_expired_revision_is_not_retried(self):
        error = HTTPError("fixture", 409, "Expired", {}, None)
        with patch.object(pc, "call", side_effect=[error, {"done":False}]):
            with self.assertRaises(HTTPError):
                self.send()
        self.sleep.assert_not_called()

    def test_outage_retries_are_bounded(self):
        self.target.write_bytes(b"x" * (1 << 20))
        with patch.object(pc, "call", side_effect=TimeoutError()) as api:
            with self.assertRaises(TimeoutError):
                self.send()
        self.assertEqual(api.call_count, 5)
        self.assertEqual(self.sleep.call_count, 4)

    def test_failed_output_expires_without_removing_other_files(self):
        folder = self.target.parent / "PendingUploads"
        with patch.object(pc, "recovery_dir", return_value=folder):
            saved = folder / pc.keep_output({"id":4, "revision":2}, self.target)
            other = folder / "other.stl"
            other.write_bytes(b"keep")
            pc.purge_recovery()
            self.assertEqual(saved.read_bytes(), b"data")
            with patch.object(pc.time, "time", return_value=saved.stat().st_mtime + 86401):
                pc.purge_recovery()
            self.assertFalse(saved.exists())
            self.assertTrue(other.exists())

    def test_refuse_wrong_offset(self):
        with patch.object(pc, "call", return_value={"offset":10, "key":"wrong"}):
            with self.assertRaisesRegex(ValueError, "offset"):
                self.send()
        self.sleep.assert_not_called()
