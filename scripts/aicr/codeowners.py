"""CODEOWNERS 解析与模块负责人映射（零外部依赖）。"""

from __future__ import annotations

import fnmatch
import re
from dataclasses import dataclass
from pathlib import Path
from typing import Dict, List, Tuple


@dataclass
class CodeOwnerRule:
    pattern: str
    owners: List[str]
    module: str


def _pattern_to_regex(pattern: str) -> re.Pattern[str]:
    """将 GitHub CODEOWNERS 路径模式编译为正则（支持前导 /、目录结尾 /、**）。"""
    anchored = pattern.startswith("/")
    clean = pattern.lstrip("/")
    dir_only = clean.endswith("/")
    if dir_only:
        clean = clean.rstrip("/")

    # 把 glob 转为正则
    regex = fnmatch.translate(clean)
    # fnmatch.translate 返回 (?s:...)\\Z，去掉尾部以便拼接目录语义
    body = regex
    if body.endswith(r"\Z"):
        body = body[:-2]
    # fnmatch 里 .* 不需要特殊改动，把 ** 当作任意层级
    body = body.replace(r"\*\*", ".*")

    if pattern == "*":
        return re.compile(r"^.*$")
    if anchored:
        prefix = "^"
    else:
        prefix = r"(?:^|.*/)"
    if dir_only:
        return re.compile(f"{prefix}{body}(?:/.*)?$")
    return re.compile(f"{prefix}{body}(?:/.*)?$")


def parse_codeowners(codeowners_path: Path) -> List[CodeOwnerRule]:
    if not codeowners_path.exists():
        return []
    rules: List[CodeOwnerRule] = []
    pending_module = ""
    for raw in codeowners_path.read_text(encoding="utf-8").splitlines():
        line = raw.strip()
        if not line:
            continue
        if line.startswith("#"):
            # 支持 "# [模块名称]" 注释标记
            if "[" in line and "]" in line:
                start = line.find("[") + 1
                end = line.find("]", start)
                pending_module = line[start:end].strip()
            continue
        parts = line.split()
        if len(parts) < 2:
            continue
        pattern = parts[0]
        owners = [p for p in parts[1:] if p.startswith("@")]
        if owners:
            rules.append(CodeOwnerRule(pattern=pattern, owners=owners, module=pending_module or pattern))
    return rules


def resolve_required_reviewers(
    changed_paths: List[str],
    rules: List[CodeOwnerRule],
) -> Tuple[List[str], Dict[str, List[str]]]:
    """按 CODEOWNERS 后匹配优先规则返回 (去重负责人列表, 模块->负责人映射)。"""
    all_owners: List[str] = []
    seen_owners = set()
    by_module: Dict[str, List[str]] = {}

    compiled = [(rule, _pattern_to_regex(rule.pattern)) for rule in rules]

    for rel_path in changed_paths:
        norm = rel_path.replace("\\", "/")
        if norm.startswith("./"):
            norm = norm[2:]
        matched: CodeOwnerRule | None = None
        for rule, rx in compiled:
            if rx.match(norm):
                matched = rule
        if matched is None:
            continue
        mod_list = by_module.setdefault(matched.module, [])
        for owner in matched.owners:
            if owner not in mod_list:
                mod_list.append(owner)
            if owner not in seen_owners:
                seen_owners.add(owner)
                all_owners.append(owner)

    return all_owners, by_module
