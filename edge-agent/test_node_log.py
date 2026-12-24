import json
from pathlib import Path
import tempfile
import time
import unittest
from unittest.mock import patch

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
