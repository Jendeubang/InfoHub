"""多 Agent AICR 引擎与规则目录单元测试。"""

from __future__ import annotations

import json
import re
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT_DIR = Path(__file__).resolve().parent
REPO_ROOT = SCRIPT_DIR.parent.parent
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

from agents import AGENT_DISPLAY_NAMES, load_rules_config, run_multi_agent_review
from codeowners import parse_codeowners, resolve_required_reviewers
from diff_parser import parse_unified_diff
from evolve_rule import evolve_rule


class AICRWorkflowTest(unittest.TestCase):
    def test_rules_json_validity(self) -> None:
        rules_path = REPO_ROOT / ".ai-rules" / "rules.json"
        cfg = load_rules_config(rules_path)
        self.assertIn("version", cfg)
        seen_ids = set()
        for rule in cfg["rules"]:
            rid = rule["id"]
            self.assertNotIn(rid, seen_ids, f"Duplicate rule ID: {rid}")
            seen_ids.add(rid)
            self.assertIn(rule["agent"], AGENT_DISPLAY_NAMES)
            self.assertIn(rule["severity"], ("P0", "P1", "P2"))
            re.compile(rule["pattern"])
        for rel in cfg.get("agent_docs", {}).values():
            self.assertTrue((REPO_ROOT / rel).exists(), f"Missing agent doc: {rel}")

    def test_diff_parser_and_multi_agent_scoring(self) -> None:
        fake_diff = "\n".join([
            "diff --git a/frontend/src/views/Bad.vue b/frontend/src/views/Bad.vue",
            "--- a/frontend/src/views/Bad.vue",
            "+++ b/frontend/src/views/Bad.vue",
            "@@ -1,2 +1,4 @@",
            " const a = 1",
            "+localStorage.setItem('infohub_token', 'abc')",
            "+const k = 'WeKnora_settings'",
            " const b = 2",
            "diff --git a/frontend/nginx.conf b/frontend/nginx.conf",
            "--- a/frontend/nginx.conf",
            "+++ b/frontend/nginx.conf",
            "@@ -10,1 +10,2 @@",
            " location / {",
            "+add_header X-XSS-Protection \"1; mode=block\";",
        ])
        files = parse_unified_diff(fake_diff)
        self.assertEqual(len(files), 2)
        self.assertEqual(files[0].added_lines[0].line_no, 2)

        cfg = load_rules_config(REPO_ROOT / ".ai-rules" / "rules.json")
        report = run_multi_agent_review(files, cfg, REPO_ROOT, enable_llm=False)
        rule_ids = {f.rule_id for f in report.findings}
        self.assertIn("SEC-001", rule_ids)
        self.assertIn("BRAND-001", rule_ids)
        self.assertIn("SEC-003", rule_ids)
        self.assertEqual(report.status, "blocked")
        self.assertIn("aicr:blocked", report.labels)
        self.assertLess(report.total_score, 100)

    def test_codeowners_mapping(self) -> None:
        co_path = REPO_ROOT / ".github" / "CODEOWNERS"
        if not co_path.exists():
            self.skipTest("CODEOWNERS not created yet")
        rules = parse_codeowners(co_path)
        owners, by_mod = resolve_required_reviewers(
            ["internal/extension/wecom/handler.go", "frontend/src/App.vue", ".github/workflows/ci.yml"],
            rules,
        )
        self.assertTrue(len(owners) >= 1)
        self.assertIn("CI/CD 流水线与云端部署脚本", by_mod)
        self.assertIn("前端业务与状态管理", by_mod)
        self.assertIn("企微集成、MCP 与知识治理扩展", by_mod)

    def test_evolve_rule_updates_json_and_log(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            rules_file = Path(td) / "rules.json"
            log_file = Path(td) / "EVOLUTION_LOG.md"
            rules_file.write_text(json.dumps({"version": "1.0.0", "rules": []}), encoding="utf-8")
            new_ver = evolve_rule(
                rules_path=rules_file,
                log_path=log_file,
                rule_id="SEC-999",
                agent="security",
                severity="P0",
                title="禁止 eval",
                pattern=r"\beval\(",
                paths=["frontend/src/**"],
                suggestion="改用安全解析器",
                source="PR#42",
            )
            self.assertEqual(new_ver, "1.0.1")
            updated = json.loads(rules_file.read_text(encoding="utf-8"))
            self.assertEqual(updated["version"], "1.0.1")
            self.assertEqual(len(updated["rules"]), 1)
            self.assertIn("SEC-999", log_file.read_text(encoding="utf-8"))


if __name__ == "__main__":
    unittest.main()
