import unittest
import json
import workshop
from unittest.mock import patch
import numpy as np
import ai_meter
import portrait
from test_portrait import model
from surface import Review


def plan(move):
    return dict(
        decision="edit",
        reason="修鼻尖",
        strokes=[
            dict(crop=1, feature="nose", x=500, y=500, radius=4, move=[0, 0, move])
        ],
    )


class TestRounds(unittest.TestCase):
    def run_rounds(self, replies, limit=10):
        mesh = model()
        found = dict(
            decision="edit",
            reason="需要微调",
            faces=[dict(view=0, x=500, y=500, span=800)],
        )
        task = dict(instruction="修鼻尖", people=1, step="refine", roundLimit=limit)
        self.requests = []
        self.previews = {}
        def preview(section, title, images):
            self.previews[section] = (title, images)
        with patch.object(portrait, "record") as log, ai_meter.scope(task):
            answers = iter([found] + replies)

            def ask(messages):
                self.requests.append(messages[1]["content"])
                v = next(answers)
                if isinstance(v, Exception):
                    raise v
                return v

            result = portrait.repair(mesh, task, [], ask, lambda _: None, preview)
        return mesh, result, log

    def test_reject_then_improve_then_stop(self):
        mesh, result, log = self.run_rounds(
            [
                plan(0.4),
                dict(decision="retry", reason="过高"),
                plan(0.2),
                dict(decision="improve", reason="还可抬高"),
                plan(0.1),
                dict(decision="accept", reason="通过"),
            ]
        )
        self.assertAlmostEqual(-mesh.bounds[0, 1], 18.3, delta=0.01)
        self.assertIn("采用第 3 轮", result)
        self.assertEqual(log.call_args.kwargs["result"]["best"], 3)

    def test_keeps_verified_best_at_limit_or_before_unverified_update(self):
        base = [plan(0.25), dict(decision="improve", reason="可继续")]
        for tail in (
            [plan(-0.2), dict(decision="retry", reason="变差")],
            [plan(0.3), ai_meter.BudgetStop("限额")],
            [plan(0.25)],
        ):
            mesh, result, _ = self.run_rounds(base + tail, 2)
            self.assertAlmostEqual(-mesh.bounds[0, 1], 18.25, delta=0.01)
            self.assertIn("采用第 1 轮", result)
        with self.assertRaises(Review):
            self.run_rounds([plan(0.3), dict(decision="retry", reason="不足")], 1)

    def test_cumulative_geometry_limit(self):
        mesh, _, _ = self.run_rounds(
            [plan(0.7), dict(decision="improve", reason="继续"), plan(0.6)], 2
        )
        self.assertLessEqual(
            np.linalg.norm(mesh.vertices - model().vertices, axis=1).max(), 0.71
        )

    def test_occlusion_replans_with_oblique_depth_evidence_and_records_every_round(self):
        original = portrait.sculpt
        def attempt(mesh, strokes):
            if strokes[0][2][1] < -0.3:
                raise Review("第 1 处选区跨越多个表面")
            return original(mesh, strokes)
        with patch.object(portrait, "sculpt", attempt):
            mesh, result, log = self.run_rounds([
                plan(0.4), dict(decision="review", reason="遮挡，需要侧面"),
                plan(0.15), dict(decision="accept", reason="改善"),
            ], 3)
        decisions = [c.kwargs["result"]["decision"] for c in log.call_args_list[:-1]]
        self.assertEqual(decisions, ["geometry", "review", "accept"])
        for i, angle in ((2, 28), (3, 48)):
            labels = [p.get("text", "") for p in self.requests[i]]
            self.assertTrue(any(f"yaw offsets -{angle}" in text for text in labels))
        self.assertIn("采用第 3 轮", result)
        self.assertAlmostEqual(-mesh.bounds[0, 1], 18.15, delta=0.01)
        self.assertEqual(len(self.previews["verified"][1]), 2)
        self.assertEqual(self.previews["evidence"][1][0][1].size, (1152, 384))

    def test_uncertain_verdict_triggers_paired_side_view_review(self):
        mesh, result, _ = self.run_rounds([
            plan(0.25), dict(decision="review", reason="遮挡"),
            dict(decision="accept", reason="角度复核通过"),
        ], 1)
        labels = [p.get("text", "") for p in self.requests[-1]]
        for tag in ("Before Evidence 1", "After Evidence 1"):
            self.assertTrue(any(text.startswith(tag) for text in labels))
        self.assertAlmostEqual(-mesh.bounds[0, 1], 18.25, delta=0.01)
        self.assertIn("采用第 1 轮", result)

    def test_unconfirmed_candidate_never_replaces_verified_best(self):
        unsure = dict(decision="review", reason="请补充掩膜")
        mesh, result, _ = self.run_rounds([
            plan(0.2), dict(decision="improve", reason="有改善"),
            plan(0.1), unsure, unsure,
        ], 2)
        self.assertAlmostEqual(-mesh.bounds[0, 1], 18.2, delta=0.01)
        self.assertIn("采用第 1 轮", result)
        self.assertIn("已撤销", self.previews["candidate"][0])
        with self.assertRaisesRegex(Review, "未生成新精修件") as failure:
            self.run_rounds([unsure, unsure, unsure], 10)
        self.assertNotIn("掩膜", str(failure.exception))
        self.assertEqual(len(self.requests), 4)

    def test_cache_meter_preserves_only_counts(self):
        usage = {
            "input_tokens": 200,
            "output_tokens": 80,
            "cache_read_input_tokens": 100,
            "cache_creation_input_tokens": 20,
            "note": "private",
        }
        m = ai_meter.usage({"usage": usage}, {})
        self.assertEqual(m["tokens"], 400)
        self.assertEqual(m["counts"]["cache_creation_input_tokens"], 20)
        self.assertNotIn("private", str(m))

    def test_limit_is_sent_on_the_wire_and_stops_next_call(self):
        url = "https://example.org/v1/chat/completions"
        task = {"step": "refine", "tokenLimit": 300}
        with (
            ai_meter.scope(task),
            patch.object(workshop, "build_opener") as client,
            patch.object(workshop, "record") as journal,
        ):
            request = client.return_value.open
            reply = request.return_value.__enter__.return_value
            reply.status = 200
            reply.headers = {}
            reply.read.return_value = b'{"usage":{"total_tokens":310}}'
            workshop.call(url, "fixture", {"messages": []})
            self.assertEqual(
                json.loads(request.call_args.args[0].data)["max_tokens"], 300
            )
            self.assertEqual(journal.call_args.kwargs["meter"]["tokens"], 310)
            with self.assertRaises(ai_meter.BudgetStop):
                workshop.call(url, "fixture", {"messages": []})
            self.assertEqual(request.call_count, 1)

    def test_budget_includes_usage_and_fails_closed_when_unknown(self):
        b = ai_meter.Budget(600)
        m = ai_meter.usage(
            {"usage": {"input_tokens": 300, "output_tokens": 125}},
            {"X-LiteLLM-Response-Cost": "0.018"},
        )
        b.charge(m)
        self.assertEqual(m["amount"], 0.018)
        self.assertEqual(b.before({})["max_tokens"], 175)
        b.charge({"tokens": 180})
        with self.assertRaises(ai_meter.BudgetStop):
            b.before({})
        b = ai_meter.Budget(900)
        b.charge({})
        with self.assertRaises(ai_meter.BudgetStop):
            b.before({})
        self.assertEqual(ai_meter.Budget(0).before({}), {})
