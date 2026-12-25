#!/usr/bin/env python3
"""InfoHub 多 Agent 协同 AICR 统一命令行入口。"""

from __future__ import annotations

import argparse
import json
import subprocess
import sys
from pathlib import Path

# 确保作为脚本直接运行时可导入同目录模块
SCRIPT_DIR = Path(__file__).resolve().parent
if str(SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPT_DIR))

from agents import ReviewReport, load_rules_config, run_multi_agent_review
from codeowners import parse_codeowners, resolve_required_reviewers
from diff_parser import parse_unified_diff


def _collect_diff(args: argparse.Namespace) -> str:
    if args.diff_file:
        return Path(args.diff_file).read_text(encoding="utf-8", errors="replace")
    cmd = ["git", "diff", "--unified=3"]
    if args.staged:
        cmd.append("--cached")
    else:
        cmd.append(f"{args.base}...HEAD")
    res = subprocess.run(cmd, capture_output=True, text=True, encoding="utf-8", errors="replace")
    if res.returncode != 0:
        # 回退为直接 diff（例如单分支本地仓库无远程基线时）
        fallback = subprocess.run(
            ["git", "diff", "--unified=3", args.base],
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
        )
        return fallback.stdout
    return res.stdout


def render_markdown(report: ReviewReport) -> str:
    badge_map = {
        "pass": "✅ 通过（Pass）",
        "needs-attention": "⚠️ 需关注（Needs Attention）",
        "blocked": "🚫 阻断合并（Blocked）",
    }
    lines = [
        "<!-- infohub-aicr-report -->",
        "## 🤖 InfoHub 多 Agent AICR 代码评审报告",
        "",
        f"- **综合结论**：{badge_map.get(report.status, report.status)}",
        f"- **综合得分**：**`{report.total_score} / 100`**（等级 **`{report.grade}`**）",
        f"- **自动标注**：{' '.join(f'`{lbl}`' for lbl in report.labels)}",
        f"- **规则版本**：`v{report.rules_version}` ｜ **评审模式**：{report.llm_note}",
        f"- **扫描文件数**：`{len(report.changed_files)}` 个",
        "",
        "### 📊 4-Agent 分项评分",
        "",
        "| 评审 Agent | 权重 | 得分 | P0 | P1 | P2 | 模式 |",
        "| :--- | :---: | :---: | :---: | :---: | :---: | :---: |",
    ]
    for s in report.agent_scores:
        lines.append(
            f"| {s.display_name} | {int(s.weight * 100)}% | **{s.score}** | {s.p0} | {s.p1} | {s.p2} | `{s.mode}` |"
        )

    lines.extend(["", "### 🔍 风险与改进建议"])
    if not report.findings:
        lines.append("")
        lines.append("🎉 本次变更未命中任何规则风险项，请按流程等待模块负责人人工审批 MR。")
    else:
        lines.append("")
        lines.append("| 级别 | 规则 ID | Agent | 位置 | 问题描述 | 修复建议 |")
        lines.append("| :---: | :--- | :--- | :--- | :--- | :--- |")
        for f in report.findings[:50]:
            loc = f"`{f.file}:{f.line}`"
            title = f.title.replace("|", "\\|")
            sug = f.suggestion.replace("|", "\\|")
            lines.append(f"| **`{f.severity}`** | `{f.rule_id}` | `{f.agent}` | {loc} | {title} | {sug} |")

    lines.extend(["", "### 👥 待人工审批的模块负责人（源自 `.github/CODEOWNERS`）"])
    if not report.required_reviewers:
        lines.append("")
        lines.append("- 未命中特定模块规则，按默认流程审批。")
    else:
        lines.append("")
        lines.append(f"- **必需 Approve**：{'、'.join(report.required_reviewers)}")
        for mod, owners in report.reviewers_by_module.items():
            lines.append(f"  - `{mod}`：{'、'.join(owners)}")

    lines.extend([
        "",
        "> 提示：若在人工评审中发现新模式风险，请运行 `python scripts/aicr/evolve_rule.py` 沉淀至 `.ai-rules/` 实现规则自进化。",
    ])
    return "\n".join(lines) + "\n"


def main() -> int:
    parser = argparse.ArgumentParser(description="InfoHub Multi-Agent AICR 评审工具")
    parser.add_argument("--base", default="origin/master", help="Git 对比基准分支或提交")
    parser.add_argument("--staged", action="store_true", help="扫描暂存区改动 (git diff --cached)")
    parser.add_argument("--diff-file", default="", help="从指定 unified diff 文件读取变更")
    parser.add_argument("--rules", default=".ai-rules/rules.json", help="规则库 JSON 路径")
    parser.add_argument("--codeowners", default=".github/CODEOWNERS", help="CODEOWNERS 路径")
    parser.add_argument("--output-md", default="", help="输出 Markdown 报告路径")
    parser.add_argument("--output-json", default="", help="输出 JSON 报告路径")
    parser.add_argument("--no-llm", action="store_true", help="强制仅运行确定性静态规则")
    parser.add_argument("--fail-on-p0", action="store_true", help="存在 P0 阻断项时返回非零退出码")
    args = parser.parse_args()

    repo_root = Path.cwd()
    rules_cfg = load_rules_config(repo_root / args.rules)
    diff_text = _collect_diff(args)
    files = parse_unified_diff(diff_text)

    owner_rules = parse_codeowners(repo_root / args.codeowners)
    reviewers, by_module = resolve_required_reviewers([f.path for f in files], owner_rules)

    report = run_multi_agent_review(
        files=files,
        rules_cfg=rules_cfg,
        repo_root=repo_root,
        enable_llm=not args.no_llm,
        required_reviewers=reviewers,
        reviewers_by_module=by_module,
    )

    md = render_markdown(report)
    if args.output_md:
        Path(args.output_md).write_text(md, encoding="utf-8")
    if args.output_json:
        Path(args.output_json).write_text(
            json.dumps(report.to_dict(), ensure_ascii=False, indent=2),
            encoding="utf-8",
        )
    if not args.output_md:
        print(md)
    else:
        print(
            f"[AICR] score={report.total_score}/100 grade={report.grade} "
            f"status={report.status} findings={len(report.findings)} files={len(report.changed_files)}"
        )

    if args.fail_on_p0 and report.status == "blocked":
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
