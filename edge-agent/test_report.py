import ssl
import unittest
from unittest.mock import patch, Mock

import workshop as pc


class ReportTests(unittest.TestCase):
    def setUp(self):
        self.enterContext(patch.object(pc.time, "sleep"))
        self.report = Mock()

    def test_eof_on_ai_and_final_report(self):
        eof = ssl.SSLEOFError("unexpected end")
        with patch.object(pc, "plan_work", side_effect=[eof, pc.URLError(eof), eof]) as plan:
            with self.assertRaises(ssl.SSLEOFError):
                pc.plan_with_retry({}, {}, None, None, self.report)
            self.assertEqual(plan.call_count, 3)
            self.assertEqual(self.report.call_count, 2)
        with patch.object(pc, "call", side_effect=[eof, TimeoutError(), eof, {}]) as api:
            pc.post_report("url/", "node", "failed", True)
            self.assertEqual(api.call_count, 4)
            self.assertTrue(api.call_args.args[2]["failed"])

    def test_interrupted_progress_does_not_abort_work(self):
        with patch.object(pc, "call", side_effect=ssl.SSLEOFError()) as api:
            pc.post_report("url/", "node", "next", False)
            self.assertEqual(api.call_count, 2)

    def test_retry_keeps_same_inputs_and_allows_recovery(self):
        with patch.object(pc, "plan_work", side_effect=[TimeoutError(), {"ok":1}]) as plan:
            result = pc.plan_with_retry({}, {}, None, None, self.report)
            self.assertEqual(result, {"ok":1})
            self.assertEqual(plan.call_args_list[0], plan.call_args_list[1])

    def test_cancellation_and_invalid_inputs_stop_retry(self):
        self.report.side_effect = pc.HTTPError("fixture",409,"expired",{},None)
        with patch.object(pc,"plan_work",side_effect=TimeoutError()) as plan:
            with self.assertRaises(pc.HTTPError):
                pc.plan_with_retry({}, {}, None, None, self.report)
            self.assertEqual(plan.call_count,1)
        for error in (pc.HTTPError("url",401,"key",{},None), ValueError("bad plan"),
                      pc.URLError(ssl.SSLCertVerificationError())):
            with patch.object(pc,"plan_work",side_effect=error) as plan:
                with self.assertRaises(type(error)):
                    pc.plan_with_retry({}, {}, None, None, self.report)
                self.assertEqual(plan.call_count,1)
