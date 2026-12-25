from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from io import BytesIO
from pathlib import Path
import tempfile
from threading import Thread
import unittest
from unittest.mock import Mock, patch

import workshop as pc


class DownloadTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.output = Path(tmp.name) / "input.glb"
        self.url = "http://127.0.0.1:1/node/tasks/1/input"
        self.progress = Mock()
        self.real_source = pc.get_source
        fake = patch.object(pc, "get_source", side_effect=lambda url, secret: (url, {}, None, float("inf")))
        self.get_source = fake.start()
        self.addCleanup(fake.stop)

    def test_truncated_range_then_service_unavailable_resumes_at_exact_byte(self):
        data = bytes(range(251)) * 18000
        requests = []

        class Server(BaseHTTPRequestHandler):
            def do_GET(self):
                requested = self.headers["Range"]
                requests.append((requested, self.headers.get("Authorization")))
                if len(requests) == 2:
                    self.send_error(503)
                    return
                start, end = map(int, requested.removeprefix("bytes=").split("-"))
                end = min(len(data), end + 1)
                self.send_response(206)
                self.send_header("Content-Range", f"bytes {start}-{end - 1}/{len(data)}")
                self.send_header("Content-Length", str(end - start))
                self.end_headers()
                self.wfile.write(data[start:132303 if len(requests) == 1 else end])

            def log_message(self, *args):
                pass

        with ThreadingHTTPServer(("127.0.0.1", 0), Server) as server:
            worker = Thread(target=server.serve_forever, daemon=True)
            worker.start()
            try:
                with patch.object(pc.time, "sleep"):
                    pc.download_model(f"http://127.0.0.1:{server.server_port}/input",
                                      "fixture", self.output, self.progress)
            finally:
                server.shutdown()
                worker.join()
        self.assertEqual(self.output.read_bytes(), data)
        self.assertEqual(len(requests), 3)
        self.assertEqual(requests[1], (f"bytes=132303-{len(data)-1}", None))
        self.assertEqual(requests[1], requests[2])
        self.assertIn("100%", self.progress.call_args.args[0])

    def reply(self, body, span=None, length=None):
        result = BytesIO(body)
        result.status = 206 if span else 200
        result.headers = {"Content-Length": str(len(body) if length is None else length)}
        if span:
            result.headers["Content-Range"] = span
        return result

    def fetch(self, responses):
        with patch.object(pc, "build_opener") as opener, patch.object(pc.time, "sleep"):
            opener.return_value.open.side_effect = responses
            pc.download_model(self.url, "fixture", self.output, self.progress)

    def test_two_hours_of_healthy_progress_no_longer_aborts_or_reconnects(self):
        # Simulate a slow workstation without sleeping or making external requests.
        data = bytes(range(256)) * 16384
        clock = [0]
        first = self.reply(data, f"bytes 0-{len(data)-1}/{len(data)}")
        read = first.read1

        def slow(n):
            clock[0] += 4
            return read(min(2048, n))

        first.read1 = slow
        with patch.object(pc.time, "monotonic", side_effect=lambda: clock[0]), \
                patch.object(pc, "build_opener") as opener:
            opened = opener.return_value.open
            opened.return_value = first
            pc.download_model(self.url, "fixture", self.output, self.progress)
            opened.assert_called_once()
        self.assertGreater(clock[0], 7200)
        self.assertIn("预计剩余", self.progress.call_args_list[-2].args[0])
        self.assertIn("100%", self.progress.call_args.args[0])
        self.assertEqual(self.output.read_bytes(), data)

    def test_repeated_full_responses_at_same_offset_are_bounded(self):
        with self.assertRaisesRegex(pc.DownloadError, "无进展"):
            self.fetch([self.reply(b"abc", length=8) for _ in range(4)])
        self.assertEqual(self.output.read_bytes(), b"abc")

    def test_new_task_gets_fresh_grant_and_resumes_verified_partial_model(self):
        root = self.output.parent / "cache"
        self.enterContext(patch.object(pc.model_cache, "directory", return_value=root))
        cfg = dict(site="https://fixture.example", token="node")
        key = "e" * 40 + ".glb"
        self.get_source.side_effect = lambda url, secret: ("https://objects.example/" + url, {}, 8, 9999999999)
        with patch.object(pc, "build_opener") as factory, patch.object(pc.time, "sleep"):
            opened = factory.return_value.open
            opened.side_effect = [self.reply(b"abc", "bytes 0-7/8", 8)] + [TimeoutError()] * 3
            with self.assertRaisesRegex(pc.DownloadError, "已保存"):
                pc.download_model("task1", "node", self.output, self.progress,
                                  cache=pc.model_cache.ModelCache(cfg), key=key)
            self.assertEqual(pc.model_cache.usage(), 3)
            self.output.unlink()
            opened.side_effect = [self.reply(b"defgh", "bytes 3-7/8")]
            cache = pc.model_cache.ModelCache(cfg)
            self.assertFalse(pc.download_model("task2", "node", self.output, self.progress, cache=cache, key=key))
            request = opened.call_args.args[0]
            self.assertEqual(request.full_url, "https://objects.example/task2")
            self.assertEqual(request.get_header("Range"), "bytes=3-7")
            self.assertNotIn("Authorization", request.headers)
            self.assertEqual(self.output.read_bytes(), b"abcdefgh")
            cache.store(key, self.output)
            self.assertFalse(list(root.glob("*.resume")))
            self.assertEqual(pc.model_cache.usage(), 8)

    def test_periodic_checkpoint_survives_restart_without_failure_handler(self):
        root = self.output.parent / "cache"
        self.enterContext(patch.object(pc.model_cache, "directory", return_value=root))
        cfg = dict(site="https://fixture.example", token="node")
        key = "f" * 40 + ".stl"
        self.get_source.side_effect = lambda *_: ("https://storage.example", {}, 12, 9999999999)
        with patch.object(pc, "build_opener") as factory, patch.object(pc, "CHECKPOINT_BYTES", 4):
            reply = self.reply(b"abcdefghijkl", "bytes 0-11/12")
            parts = iter((b"abcd", b"efgh", b"ijkl"))
            def read(_):
                part = next(parts)
                if part == b"ijkl":
                    copy = BytesIO()
                    self.assertEqual(pc.model_cache.ModelCache(cfg).resume(key, 12, copy), 8)
                    self.assertEqual(copy.getvalue(), b"abcdefgh")
                return part
            reply.read1 = read
            factory.return_value.open.return_value = reply
            pc.download_model(self.url, "node", self.output, self.progress, cache=pc.model_cache.ModelCache(cfg), key=key)
        self.assertEqual(self.output.read_bytes(), b"abcdefghijkl")

    def test_timeout_and_proxy_ignoring_range_does_not_duplicate_bytes(self):
        self.fetch([self.reply(b"ab", "bytes 0-3/4", 4), TimeoutError(),
                    self.reply(b"abcd")])
        self.assertEqual(self.output.read_bytes(), b"abcd")
        self.assertIn("网络超时", self.progress.call_args_list[1].args[0])

    def test_reject_mismatched_ranges_and_unbounded_files(self):
        for invalid in [self.reply(b"xx", "bytes 0-1/4"),
                        self.reply(b"cd", "bytes 2-3/5"),
                        self.reply(b"cd", "bytes 2-3/4", 3),
                        self.reply(b"", length=pc.LIMIT + 1)]:
            self.output.unlink(missing_ok=True)
            with self.assertRaises(pc.DownloadError):
                self.fetch([self.reply(b"ab", "bytes 0-3/4", 4), invalid])

    def test_external_link_refresh_keeps_offset_and_isolates_secret(self):
        def grant(url, token):
            self.assertEqual((url, token), (self.url, "fixture"))
            response = dict(url="https://cdn.example/input?signed=1", method="GET", size=4,
                            headers={"X-Signed": ["yes"]}, expires_at="2099-01-01T00:00:00Z")
            with patch.object(pc, "call", return_value=response):
                return self.real_source(url, token)

        self.get_source.side_effect = grant
        with patch.object(pc, "build_opener") as opener, patch.object(pc.time, "sleep"):
            opened = opener.return_value.open
            opened.side_effect = [self.reply(b"ab", "bytes 0-3/4", 4),
                                  pc.HTTPError("https://cdn.example", 403, "", {}, None),
                                  self.reply(b"cd", "bytes 2-3/4")]
            pc.download_model(self.url, "fixture", self.output, self.progress)
            self.assertEqual(self.get_source.call_count, 2)
            for args in opened.call_args_list:
                req = args.args[0]
                self.assertEqual(req.host, "cdn.example")
                self.assertNotIn("Authorization", req.headers)
                self.assertEqual(req.get_header("X-signed"), "yes")
            self.assertEqual(opened.call_args.args[0].get_header("Range"), "bytes=2-3")
        self.assertEqual(self.output.read_bytes(), b"abcd")

    def test_reject_cancelled_task_without_retry(self):
        with self.assertRaisesRegex(pc.DownloadError, "HTTP 409"):
            self.fetch([pc.HTTPError(self.url, 409, "cancelled", {}, None)])

    def test_bounded_download_failure_never_reaches_ai(self):
        task = dict(id=1, step="refine", source="input.glb")
        with patch.object(pc, "build_opener") as opener, patch.object(pc.time, "sleep"), \
                patch.object(pc, "call") as report, patch.object(pc, "plan_work") as ai:
            opener.return_value.open.side_effect = TimeoutError("sensitive")
            self.assertFalse(pc.execute(dict(site=self.url, token="fixture"), task))
            self.assertEqual(opener.return_value.open.call_count, 4)
            result = report.call_args.args[2]
            self.assertTrue(result["failed"])
            self.assertIn("网络超时", result["message"])
            self.assertNotIn("sensitive", result["message"])
            ai.assert_not_called()

    def test_parse_error_is_distinct_from_network_failure(self):
        task = dict(id=1, step="refine", source="input.glb")
        with patch.object(pc, "call") as report, patch.object(pc, "download_model"), \
                patch.object(pc, "load_model", side_effect=ValueError("sensitive")):
            self.assertFalse(pc.execute(dict(site=self.url, token="fixture"), task))
            self.assertIn("解析失败", report.call_args.args[2]["message"])
