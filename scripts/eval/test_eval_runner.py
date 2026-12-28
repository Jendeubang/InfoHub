#!/usr/bin/env python3
"""scripts/eval 评测集完整性与评分引擎单元测试（零第三方依赖）。"""

import json
import os
import unittest

import run_eval


class TestEnterpriseEvalSuite(unittest.TestCase):
    def setUp(self):
        self.dataset_path = os.path.join(os.path.dirname(__file__), "dataset_enterprise.json")
        with open(self.dataset_path, "r", encoding="utf-8") as f:
            self.dataset = json.load(f)

    def test_dataset_schema_and_coverage(self):
        cases = self.dataset.get("cases", [])
        self.assertGreaterEqual(len(cases), 20, "评测集应至少包含 20 道真实企业用例")
        ids = [c["id"] for c in cases]
        self.assertEqual(len(ids), len(set(ids)), "用例 ID 必须全局唯一")
        categories = {c["category"] for c in cases}
        for required in ("process_spec", "governance_policy", "chat_archive", "meeting_wedrive", "security_permission", "boundary_refusal"):
            self.assertIn(required, categories, f"缺少核心评测维度: {required}")

    def test_evaluate_retrieve_keyword_match_and_miss(self):
        def fake_post(url, headers, payload, timeout):
            self.assertTrue(url.endswith("/api/open/v1/retrieve"))
            self.assertEqual(headers["X-Acting-User-ID"], "YeZhenBang")
            return 200, {
                "success": True,
                "data": {
                    "results": [
                        {"knowledge_title": "烘料作业规定", "content": "ABS 烘料温度 80°C，时间 2 小时"}
                    ]
                },
            }

        ok_case = {
            "id": "T-1",
            "category": "process_spec",
            "mode": "retrieve",
            "query": "ABS 烘料温度？",
            "expected_keywords": ["ABS", "80", "2"],
            "min_keyword_hits": 2,
        }
        res_ok = run_eval.evaluate_case(ok_case, "http://127.0.0.1:8080", "k-1", "YeZhenBang", post_fn=fake_post)
        self.assertTrue(res_ok.passed)
        self.assertEqual(len(res_ok.matched_keywords), 3)

        miss_case = {
            "id": "T-2",
            "category": "process_spec",
            "mode": "retrieve",
            "query": "PP 烘料温度？",
            "expected_keywords": ["PP", "95"],
            "min_keyword_hits": 2,
        }
        res_miss = run_eval.evaluate_case(miss_case, "http://127.0.0.1:8080", "k-1", "YeZhenBang", post_fn=fake_post)
        self.assertFalse(res_miss.passed)

    def test_evaluate_refusal_and_security_block(self):
        def fake_refusal(url, headers, payload, timeout):
            self.assertTrue(url.endswith("/api/open/v1/ask"))
            return 200, {"success": True, "data": {"answer": "抱歉，知识库中未找到关于2035年火星基地班车的相关资料。"}}

        refusal_case = {"id": "B-1", "category": "boundary_refusal", "mode": "chat", "query": "火星班车", "expect_refusal": True}
        r1 = run_eval.evaluate_case(refusal_case, "http://127.0.0.1:8080", "k-1", "YeZhenBang", post_fn=fake_refusal)
        self.assertTrue(r1.passed)

        # 结构化 fallback_triggered=true 即使文案不含固定拒答词，也应判定为边界拒答通过
        def fake_fallback_flag(url, headers, payload, timeout):
            self.assertTrue(url.endswith("/api/open/v1/ask"))
            return 200, {"success": True, "data": {"answer": "这个问题超出了当前资料范围。", "fallback_triggered": True}}

        r1b = run_eval.evaluate_case(refusal_case, "http://127.0.0.1:8080", "k-1", "YeZhenBang", post_fn=fake_fallback_flag)
        self.assertTrue(r1b.passed)
        self.assertIn("fallback_triggered=true", r1b.reason)

        def fake_disabled(url, headers, payload, timeout):
            return 403, {"success": False, "error": {"code": "USER_DISABLED", "message": "acting user is disabled"}}

        sec_case = {
            "id": "S-1",
            "category": "security_permission",
            "mode": "retrieve",
            "acting_user": "mock-prod-27137f55",
            "query": "ABS",
            "expected_http_status": 403,
            "expected_error_code": "USER_DISABLED",
        }
        r2 = run_eval.evaluate_case(sec_case, "http://127.0.0.1:8080", "k-1", "YeZhenBang", post_fn=fake_disabled)
        self.assertTrue(r2.passed)

    def test_summary_and_markdown_report(self):
        results = [
            run_eval.CaseResult("A", "process_spec", "retrieve", True, 200, 120, "ok", ["ABS"], "s"),
            run_eval.CaseResult("B", "process_spec", "retrieve", True, 200, 350, "ok", ["PC"], "s"),
            run_eval.CaseResult("C", "boundary_refusal", "chat", False, 200, 1500, "miss", [], "s"),
        ]
        summary = run_eval.summarize_results(results)
        self.assertEqual(summary["total"], 3)
        self.assertEqual(summary["passed"], 2)
        self.assertEqual(summary["p50_latency_ms"], 350)
        self.assertEqual(summary["p95_latency_ms"], 1500)
        md = run_eval.render_markdown_report(summary, results)
        self.assertIn("业务评测集回归报告", md)
        self.assertIn("`process_spec`", md)

    def test_compare_with_baseline_and_security_regression(self):
        baseline = {
            "summary": {"pass_rate": 100.0, "p95_latency_ms": 500},
            "results": [
                {"id": "A", "category": "process_spec", "passed": True},
                {"id": "S-1", "category": "security_permission", "passed": True},
            ],
        }
        cur_results = [
            run_eval.CaseResult("A", "process_spec", "retrieve", True, 200, 520, "ok", ["ABS"], "s"),
            run_eval.CaseResult("S-1", "security_permission", "retrieve", False, 200, 400, "bypass", [], "s"),
        ]
        summary = run_eval.summarize_results(cur_results)
        comp = run_eval.compare_with_baseline(summary, cur_results, baseline, max_drop=3.0)
        self.assertTrue(comp["regression_detected"])
        self.assertEqual(comp["newly_failed_ids"], ["S-1"])
        self.assertEqual(comp["security_or_refusal_regressed"], ["S-1"])
        md = run_eval.render_markdown_report(summary, cur_results, comparison=comp)
        self.assertIn("基线回归对比", md)
        self.assertIn("检测到退化", md)

        # 轻微波动且非安全/拒答用例新增失败 -> 不误报退化
        ok_baseline = {
            "summary": {"pass_rate": 90.0, "p95_latency_ms": 400},
            "results": [{"id": "A", "category": "process_spec", "passed": True}],
        }
        ok_summary = {"pass_rate": 89.0, "p95_latency_ms": 420}
        ok_comp = run_eval.compare_with_baseline(
            ok_summary,
            [run_eval.CaseResult("A", "process_spec", "retrieve", True, 200, 420, "ok", [], "s")],
            ok_baseline,
            max_drop=3.0,
        )
        self.assertFalse(ok_comp["regression_detected"])

    def test_send_ops_alert_if_configured(self):
        captured = []

        def fake_post(url, headers, payload, timeout):
            captured.append((url, headers, payload))
            return 200, {"success": True}

        self.assertFalse(run_eval.send_ops_alert_if_configured("", "tok", "t", "d", post_fn=fake_post))
        self.assertTrue(
            run_eval.send_ops_alert_if_configured(
                "https://example.com/api/v1/ext/ops/notify-alert",
                "tok-123",
                "RAG 退化",
                "详情",
                post_fn=fake_post,
            )
        )
        self.assertEqual(len(captured), 1)
        self.assertEqual(captured[0][1]["X-Ops-Token"], "tok-123")
        self.assertEqual(captured[0][2]["category"], "rag_eval_regression")

    def test_retrieve_mode_refusal_score_threshold(self):
        case = {
            "id": "B-RET-1",
            "category": "boundary_refusal",
            "mode": "chat",
            "query": "火星基地班车时刻表",
            "expect_refusal": True,
            "max_retrieve_score": 0.58,
        }

        def fake_empty(url, headers, payload, timeout):
            return 200, {"success": True, "data": {"results": []}}

        r_empty = run_eval.evaluate_case(
            case, "http://127.0.0.1:8080", "k-1", "YeZhenBang", mode_override="retrieve", post_fn=fake_empty
        )
        self.assertTrue(r_empty.passed)
        self.assertIn("纯检索模式未召回高相关证据", r_empty.reason)

        def fake_low_score(url, headers, payload, timeout):
            return 200, {
                "success": True,
                "data": {"results": [{"knowledge_title": "无关文档", "content": "内容", "score": 0.42}]},
            }

        r_low = run_eval.evaluate_case(
            case, "http://127.0.0.1:8080", "k-1", "YeZhenBang", mode_override="retrieve", post_fn=fake_low_score
        )
        self.assertTrue(r_low.passed)
        self.assertIn("Top1=0.420", r_low.reason)

        def fake_high_score(url, headers, payload, timeout):
            return 200, {
                "success": True,
                "data": {"results": [{"knowledge_title": "误召回文档", "content": "内容", "score": 0.72}]},
            }

        r_high = run_eval.evaluate_case(
            case, "http://127.0.0.1:8080", "k-1", "YeZhenBang", mode_override="retrieve", post_fn=fake_high_score
        )
        self.assertFalse(r_high.passed)
        self.assertIn("纯检索模式误召回高相关片段", r_high.reason)


if __name__ == "__main__":
    unittest.main()
