#!/usr/bin/env python3
"""规则目录自进化 CLI 工具：将 MR Review / 事故经验一键沉淀为可执行规则。"""

from __future__ import annotations

import argparse
import datetime as dt
import json
import re
import sys
from pathlib import Path

VALID_AGENTS = ("security", "architecture", "performance", "quality_brand")
VALID_SEVERITIES = ("P0", "P1", "P2")


def _bump_patch(version: str) -> str:
    parts = version.strip().split(".")
    if len(parts) == 3 and all(p.isdigit() for p in parts):
        parts[2] = str(int(parts[2]) + 1)
        return ".".join(parts)
    return "1.0.1"


def evolve_rule(
    rules_path: Path,
    log_path: Path,
    rule_id: str,
    agent: str,
    severity: str,
    title: str,
    pattern: str,
    paths: list[str],
    suggestion: str,
    exclude_paths: list[str] | None = None,
    source: str = "manual-review",
) -> str:
    if agent not in VALID_AGENTS:
        raise ValueError(f"Invalid agent {agent!r}, must be one of {VALID_AGENTS}")
    if severity not in VALID_SEVERITIES:
        raise ValueError(f"Invalid severity {severity!r}, must be one of {VALID_SEVERITIES}")
    re.compile(pattern)  # 提前校验正则合法性

    data = json.loads(rules_path.read_text(encoding="utf-8"))
    if any(r.get("id") == rule_id for r in data.get("rules", [])):
        raise ValueError(f"Rule ID {rule_id!r} already exists in {rules_path}")

    new_version = _bump_patch(str(data.get("version", "1.0.0")))
    today = dt.date.today().isoformat()

    data["version"] = new_version
    data["updated_at"] = today
    data.setdefault("rules", []).append(
        {
            "id": rule_id,
            "agent": agent,
            "severity": severity,
            "title": title,
            "pattern": pattern,
            "paths": paths or ["**/*"],
            "exclude_paths": exclude_paths or [],
            "suggestion": suggestion,
        }
    )
    rules_path.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

    entry = f"| `{new_version}` | `{today}` | `{rule_id}` | {severity} | `{agent}` | {title} | `{source}` |\n"
    if log_path.exists():
        log_text = log_path.read_text(encoding="utf-8")
        if not log_text.endswith("\n"):
            log_text += "\n"
        log_path.write_text(log_text + entry, encoding="utf-8")
    else:
        log_path.write_text(
            "# 规则目录演进日志（Evolution Log）\n\n"
            "| 版本 | 日期 | 规则 ID | 级别 | Agent | 变更说明 | 来源 |\n"
            "| :--- | :--- | :--- | :---: | :--- | :--- | :--- |\n"
            + entry,
            encoding="utf-8",
        )
    return new_version


def main() -> int:
    parser = argparse.ArgumentParser(description="将新代码验收经验沉淀到 .ai-rules/rules.json")
    parser.add_argument("--rules", default=".ai-rules/rules.json")
    parser.add_argument("--log", default=".ai-rules/EVOLUTION_LOG.md")
    parser.add_argument("--id", required=True, help="唯一规则 ID，如 SEC-008")
    parser.add_argument("--agent", required=True, choices=VALID_AGENTS)
    parser.add_argument("--severity", required=True, choices=VALID_SEVERITIES)
    parser.add_argument("--title", required=True, help="问题标题")
    parser.add_argument("--pattern", required=True, help="匹配新增行的正则表达式")
    parser.add_argument("--paths", default="**/*", help="逗号分隔的 glob 路径")
    parser.add_argument("--exclude-paths", default="", help="逗号分隔的排除 glob 路径")
    parser.add_argument("--suggestion", required=True, help="修复建议")
    parser.add_argument("--source", default="manual-review", help="规则来源（如 PR#42 / 事故编号）")
    args = parser.parse_args()

    paths = [p.strip() for p in args.paths.split(",") if p.strip()]
    excludes = [p.strip() for p in args.exclude_paths.split(",") if p.strip()]
    try:
        new_ver = evolve_rule(
            rules_path=Path(args.rules),
            log_path=Path(args.log),
            rule_id=args.id,
            agent=args.agent,
            severity=args.severity,
            title=args.title,
            pattern=args.pattern,
            paths=paths,
            suggestion=args.suggestion,
            exclude_paths=excludes,
            source=args.source,
        )
    except (ValueError, re.error) as exc:
        print(f"[ERR] {exc}", file=sys.stderr)
        return 1

    print(f"[OK] 已沉淀新规则 {args.id} ({args.severity}/{args.agent})，规则库版本已升级至 v{new_ver}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
