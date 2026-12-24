from io import BytesIO
import gzip
import json
from pathlib import Path
import tempfile
import time
import unittest
from unittest.mock import MagicMock, patch
from urllib.error import HTTPError

import ai_meter

import node_log as log
import workshop as pc


class LogTests(unittest.TestCase):
    def setUp(self):
        self.cfg=dict(site="https://fixture.example",token="private-node",ai_key="private-ai")
        folder=tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.path=Path(folder.name)/"test.sqlite3"

    def test_failed_upload_replayed_once_and_redacted(self):
        journal=log.Journal(self.cfg,self.path)
        journal.append("ai","POST /chat/completions",request={"messages":["test","private-ai","private-node"]},
                       result="Bearer rawsecret https://untrusted.example/?sig=testsecret")
        batches=[]
        def retry(batch):
            batches.append(batch)
            if len(batches)==1:
                raise TimeoutError()
            return {"ok":True}
        with self.assertRaises(TimeoutError):
            journal.flush(retry)
        journal.db.close()
        journal=log.Journal(self.cfg,self.path)
        try:
            self.assertTrue(journal.flush(retry))
            self.assertFalse(journal.flush(retry))
            self.assertEqual(batches[0],batches[1])
            self.assertIn("messages",batches[1][0]["request"])
            for s in ["private-node","private-ai","rawsecret","testsecret"]:
                self.assertNotIn(s,json.dumps(batches))
            with patch.object(log.time,"time",return_value=time.time()+86401):
                journal.flush(retry)
            self.assertEqual(journal.db.execute("SELECT count(*) FROM events").fetchone()[0],0)
        finally:
            journal.db.close()

    def test_session_releases_display_and_logs_ai(self):
        events=[]
        def send(batch):
            events.extend(batch)
            return {"ok":True}
        with patch.object(log,"store_path",return_value=self.path), patch.object(log,"set_execution",return_value=log.CONTINUOUS) as power:
            with self.assertRaises(TimeoutError):
                with log.session(self.cfg,send), log.task_scope(123):
                    with patch.object(pc,"build_opener") as client:
                        reply=client.return_value.open.return_value.__enter__.return_value
                        reply.read.return_value=json.dumps({"metadata":"x"*6000,
                            "choices":[{"message":{"content":"model output"}}]}).encode()
                        reply.status=200
                        pc.call("https://example.org/chat/completions",self.cfg["ai_key"],{"messages":["prompt text"]})
                    raise TimeoutError()
            self.assertEqual([call.args[0] for call in power.call_args_list],[0x80000003,0x80000000])
            entry=next(e for e in events if e["kind"]=="ai")
            self.assertEqual(entry["task"],123)
            self.assertIn("prompt text",entry["request"])
            self.assertIn("model output",entry["result"])

    def test_aiid_id_is_taken_from_trusted_response_headers_only(self):
        rid = "20261224111111123456789abcdefghABCDEFG1"
        url = ai_meter.AIID + "/v1/chat/completions"
        headers = {"X-Oneapi-Request-Id": rid}
        for other in (url.replace("https:", "http:"), url.replace(".kg/", ".kg.example/"),
                      url.replace(".kg/", ".kg:8443/"), url.replace(".kg/", ".kg@example.com/")):
            m = {}
            ai_meter.identify(m, other, headers)
            self.assertFalse(m)
        with patch.object(pc, "record") as record, patch.object(pc, "build_opener") as factory:
            client = factory.return_value
            reply = client.open.return_value.__enter__.return_value
            reply.status = 200
            reply.headers = headers
            reply.read.return_value = b'{"request_id":"fake","usage":{"total_tokens":54}}'
            pc.call(url, "fixture", {})
            self.assertEqual(record.call_args.kwargs["meter"], {"tokens": 54, "counts": {"total_tokens": 54}, "aiidRequest": rid})
            client.open.side_effect = HTTPError(url, 502, "error", headers, BytesIO(b"{}"))
            with self.assertRaises(HTTPError):
                pc.call(url, "fixture", {})
            self.assertEqual(record.call_args.kwargs["meter"]["aiidRequest"], rid)

    def test_aiid_scoped_statement_and_replay(self):
        rid = "20261224111111123456789abcdefghABCDEFG1"
        opener = MagicMock()
        status = dict(quota_per_unit=500000, quota_display_type="CUSTOM",
                      custom_currency_symbol="💎", custom_currency_exchange_rate=1)
        logs = [
            dict(type=2, request_id="unrelated", quota=5000000, other="private"),
            dict(type=6, request_id="refund-only", quota=5),
            dict(type=2, request_id=rid, quota=45, prompt_tokens=9, completion_tokens=3),
            dict(type=2, request_id=rid, quota=10),
            dict(type=6, request_id=rid, quota=5),
        ]

        def read(req, timeout):
            reply = MagicMock()
            reply.__enter__.return_value = reply
            reply.status = 200
            if req.full_url == ai_meter.AIID + "/api/status":
                self.assertIsNone(req.get_header("Authorization"))
                data = status
            else:
                self.assertEqual(req.full_url, ai_meter.AIID + "/api/log/token")
                self.assertEqual(req.get_header("Authorization"), "Bearer private-ai")
                data = logs
            reply.headers = {"Content-Encoding": "gzip"}
            reply.read.return_value = gzip.compress(json.dumps(dict(success=True, data=data)).encode())
            return reply

        opener.open.side_effect = read
        def lookup(ids):
            return ai_meter.statement(opener, self.cfg["ai_key"], ids)

        journal = log.Journal(self.cfg, self.path)
        journal.append("ai", "chat", task=12, meter={"aiidRequest": rid, "tokens": 12})
        journal.append("ai", "chat", task=13, meter={"aiidRequest": "refund-only"})
        batches = []
        def send(batch):
            batches.append(batch)
            return {"ok": True, "billing": True}

        journal.flush(send)
        journal.reconcile(lookup)
        with self.assertRaises(TimeoutError):
            journal.flush(MagicMock(side_effect=TimeoutError()))
        journal.db.close()
        journal = log.Journal(self.cfg, self.path)
        self.addCleanup(journal.db.close)
        self.assertTrue(journal.flush(send))
        self.assertEqual(len(batches[-1]), 2)
        self.assertEqual(batches[-1][1]["result"], "近 24 小时匹配 1/2 笔")
        self.assertEqual(batches[0][0]["id"], batches[-1][0]["id"])
        bill = batches[-1][0]["aiidBill"]
        self.assertEqual(bill, dict(debit=55, refund=5, tokens=12, unit=500000, rate=1, currency="💎"))
        self.assertNotIn("private", json.dumps(batches))
        journal.reconcile(lookup)
        self.assertTrue(journal.flush(send))  # restarted session reports status only
        self.assertEqual([v["kind"] for v in batches[-1]], ["runtime"])
        self.assertFalse(journal.flush(send))
        logs.append(dict(type=6, request_id=rid, quota=50))
        journal.reconcile(lookup)
        journal.flush(lambda batch: {"ok": True})  # older backend
        journal.append("poll", "claim")
        journal.flush(send)
        self.assertTrue(journal.flush(send))
        self.assertEqual(batches[-1][0]["aiidBill"]["refund"], 55)
        logs.pop()
        journal.reconcile(lookup)
        self.assertFalse(journal.flush(send))
        status["quota_per_unit"] = 0
        with self.assertRaises(ValueError):
            journal.reconcile(lookup)
        self.assertTrue(journal.flush(send))
        self.assertEqual(batches[-1][0]["result"], "ValueError")
        self.assertNotIn("private", json.dumps(batches))
