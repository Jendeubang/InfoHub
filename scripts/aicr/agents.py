"""多 Agent 协同 AICR 核心评审引擎（静态规则 + 可选 OpenAI 兼容 LLM）。"""

from __future__ import annotations

import concurrent.futures
import fnmatch
import json
import os
import re
import urllib.error
import urllib.request
from dataclasses import asdict, dataclass, field
from pathlib import Path
from typing import Any, Dict, List, Tuple

from diff_parser import FileDiff

AGENT_DISPLAY_NAMES = {
    "security": "SecurityAgent（安全与合规）",
    "architecture": "ArchitectureAgent（架构与可靠性）",
    "performance": "PerformanceAgent（性能与前端工程）",
    "quality_brand": "QualityBrandAgent（测试、质量与品牌）",
}

SEVERITY_RANK = {"P0": 0, "P1": 1, "P2": 2}


@dataclass
class Finding:
    rule_id: str
    agent: str
    severity: str
    title: str
    file: str
    line: int
    snippet: str
    suggestion: str
    source: str = "static"  # static | llm


@dataclass
class AgentScore:
    agent: str
    display_name: str
    score: int
    weight: float
    p0: int
    p1: int
    p2: int
    mode: str  # static | static+llm


@dataclass
class ReviewReport:
    rules_version: str
    llm_enabled: bool
    llm_note: str
    total_score: int
    grade: str
    status: str  # pass | needs-attention | blocked
    labels: List[str]
    agent_scores: List[AgentScore]
    findings: List[Finding]
    changed_files: List[str]
    required_reviewers: List[str] = field(default_factory=list)
    reviewers_by_module: Dict[str, List[str]] = field(default_factory=dict)

    def to_dict(self) -> Dict[str, Any]:
        return {
            "rules_version": self.rules_version,
            "llm_enabled": self.llm_enabled,
            "llm_note": self.llm_note,
            "total_score": self.total_score,
            "grade": self.grade,
            "status": self.status,
            "labels": self.labels,
            "agent_scores": [asdict(s) for s in self.agent_scores],
            "findings": [asdict(f) for f in self.findings],
            "changed_files": self.changed_files,
            "required_reviewers": self.required_reviewers,
            "reviewers_by_module": self.reviewers_by_module,
        }


def _expand_braces(pattern: str) -> List[str]:
    match = re.search(r"\{([^{}]+)\}", pattern)
    if not match:
        return [pattern]
    prefix = pattern[: match.start()]
    suffix = pattern[match.end() :]
    out: List[str] = []
    for option in match.group(1).split(","):
        out.extend(_expand_braces(prefix + option.strip() + suffix))
    return out


def _matches_any_glob(path: str, patterns: List[str]) -> bool:
    norm = path.replace("\\", "/")
    if norm.startswith("./"):
        norm = norm[2:]
    basename = norm.rsplit("/", 1)[-1]
    for raw in patterns:
        for pat in _expand_braces(raw):
            clean = pat[2:] if pat.startswith("./") else pat
            if clean == "**/*" or clean == "*":
                return True
            if fnmatch.fnmatch(norm, clean):
                return True
            # 兼容 **/xxx 与 *.ext 对深层路径的匹配
            if clean.startswith("**/") and fnmatch.fnmatch(norm, clean[3:]):
                return True
            if clean.startswith("**/") and fnmatch.fnmatch(basename, clean[3:]):
                return True
            if "/" not in clean and fnmatch.fnmatch(basename, clean):
                return True
            if clean.endswith("/**") and norm.startswith(clean[:-3].rstrip("/") + "/"):
                return True
            if "/**/" in clean:
                left, right = clean.split("/**/", 1)
                if norm.startswith(left.rstrip("/") + "/") and fnmatch.fnmatch(norm, f"*{right}"):
                    return True
    return False


def load_rules_config(rules_path: Path) -> Dict[str, Any]:
    return json.loads(rules_path.read_text(encoding="utf-8"))


def run_static_rules(files: List[FileDiff], rules_cfg: Dict[str, Any]) -> List[Finding]:
    """执行确定性静态规则扫描（仅检查新增行，精准定位行号）。"""
    findings: List[Finding] = []
    for rule in rules_cfg.get("rules", []):
        pattern_str = rule.get("pattern", "")
        if not pattern_str:
            continue
        regex = re.compile(pattern_str)
        include_paths = rule.get("paths", ["**/*"])
        exclude_paths = rule.get("exclude_paths", [])
        for fdiff in files:
            if not _matches_any_glob(fdiff.path, include_paths):
                continue
            if exclude_paths and _matches_any_glob(fdiff.path, exclude_paths):
                continue
            for added in fdiff.added_lines:
                if regex.search(added.content):
                    snippet = added.content.strip()
                    if len(snippet) > 140:
                        snippet = snippet[:137] + "..."
                    findings.append(
                        Finding(
                            rule_id=rule["id"],
                            agent=rule["agent"],
                            severity=rule["severity"],
                            title=rule["title"],
                            file=fdiff.path,
                            line=added.line_no,
                            snippet=snippet,
                            suggestion=rule.get("suggestion", ""),
                            source="static",
                        )
                    )
    return findings


def _build_diff_excerpt(files: List[FileDiff], max_chars: int = 12000) -> str:
    chunks: List[str] = []
    total = 0
    for fdiff in files:
        block = f"### File: {fdiff.path}\n" + "\n".join(fdiff.hunks_text[:120])
        if total + len(block) > max_chars:
            remaining = max_chars - total
            if remaining > 200:
                chunks.append(block[:remaining] + "\n... [truncated]")
            break
        chunks.append(block)
        total += len(block) + 2
    return "\n\n".join(chunks)


def _call_openai_compatible_agent(
    agent_key: str,
    doc_text: str,
    diff_excerpt: str,
    api_key: str,
    base_url: str,
    model: str,
    timeout: int = 45,
) -> Tuple[List[Finding], str]:
    endpoint = base_url.rstrip("/") + "/chat/completions"
    system_prompt = (
        f"你是 InfoHub 企业知识中台代码验收委员会中的 {AGENT_DISPLAY_NAMES.get(agent_key, agent_key)}。\n"
        "请严格依据以下仓库规范，仅审查 diff 中的真实新增/修改风险（不要吹毛求疵，不要重复明显格式问题）。\n"
        "必须只返回合法 JSON 对象：{\"findings\": [{\"rule_id\": \"LLM-<AGENT>-1\", \"severity\": \"P0|P1|P2\", "
        "\"title\": \"简短问题标题\", \"file\": \"相对路径\", \"line\": 1, \"suggestion\": \"具体修复建议\"}]}。\n"
        "若无明显风险，返回 {\"findings\": []}。\n\n"
        f"=== 规范文档 ===\n{doc_text[:6000]}"
    )
    user_prompt = f"=== 待审查 Git Diff ===\n{diff_excerpt}"

    payload = json.dumps(
        {
            "model": model,
            "temperature": 0.1,
            "messages": [
                {"role": "system", "content": system_prompt},
                {"role": "user", "content": user_prompt},
            ],
        }
    ).encode("utf-8")

    req = urllib.request.Request(
        endpoint,
        data=payload,
        method="POST",
        headers={
            "Content-Type": "application/json",
            "Authorization": f"Bearer {api_key}",
        },
    )
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            body = json.loads(resp.read().decode("utf-8"))
    except (urllib.error.URLError, TimeoutError, json.JSONDecodeError) as exc:
        return [], f"{agent_key} LLM 降级为纯静态（{type(exc).__name__}）"

    content = (
        body.get("choices", [{}])[0]
        .get("message", {})
        .get("content", "")
        .strip()
    )
    # 兼容模型包裹 ```json ... ```
    if content.startswith("```"):
        content = re.sub(r"^```(?:json)?\s*|\s*```$", "", content, flags=re.DOTALL).strip()

    try:
        parsed = json.loads(content)
    except json.JSONDecodeError:
        return [], f"{agent_key} LLM 输出非 JSON，已降级"

    out: List[Finding] = []
    for item in parsed.get("findings", [])[:10]:
        sev = str(item.get("severity", "P2")).upper()
        if sev not in SEVERITY_RANK:
            sev = "P2"
        title = str(item.get("title", "")).strip()
        file_path = str(item.get("file", "")).strip()
        if not title or not file_path:
            continue
        try:
            line_no = int(item.get("line", 1))
        except (TypeError, ValueError):
            line_no = 1
        out.append(
            Finding(
                rule_id=str(item.get("rule_id", f"LLM-{agent_key.upper()}")),
                agent=agent_key,
                severity=sev,
                title=title,
                file=file_path,
                line=max(1, line_no),
                snippet="",
                suggestion=str(item.get("suggestion", "")).strip(),
                source="llm",
            )
        )
    return out, ""


def _dedupe_findings(findings: List[Finding]) -> List[Finding]:
    seen = set()
    unique: List[Finding] = []
    for item in sorted(findings, key=lambda f: (SEVERITY_RANK.get(f.severity, 9), f.file, f.line, f.rule_id)):
        key = (item.file, item.line, item.rule_id, item.title)
        if key in seen:
            continue
        seen.add(key)
        unique.append(item)
    return unique


def _grade_from_score(score: int) -> str:
    if score >= 90:
        return "A"
    if score >= 75:
        return "B"
    if score >= 60:
        return "C"
    return "D"


def run_multi_agent_review(
    files: List[FileDiff],
    rules_cfg: Dict[str, Any],
    repo_root: Path,
    enable_llm: bool = True,
    required_reviewers: List[str] | None = None,
    reviewers_by_module: Dict[str, List[str]] | None = None,
) -> ReviewReport:
    """运行 4-Agent 协同评审（静态规则 + 可选 LLM 并发审查）并计算综合评分。"""
    static_findings = run_static_rules(files, rules_cfg)
    llm_findings: List[Finding] = []
    llm_notes: List[str] = []

    api_key = os.environ.get("AICR_API_KEY", "").strip()
    base_url = os.environ.get("AICR_BASE_URL", "https://api.openai.com/v1").strip()
    model = os.environ.get("AICR_MODEL", "gpt-4o-mini").strip()

    llm_active = bool(enable_llm and api_key and files)
    if llm_active:
        diff_excerpt = _build_diff_excerpt(files)
        agent_docs = rules_cfg.get("agent_docs", {})
        with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
            futures = {}
            for agent_key in AGENT_DISPLAY_NAMES:
                doc_rel = agent_docs.get(agent_key, "")
                doc_path = repo_root / doc_rel if doc_rel else None
                doc_text = doc_path.read_text(encoding="utf-8") if (doc_path and doc_path.exists()) else ""
                futures[
                    pool.submit(
                        _call_openai_compatible_agent,
                        agent_key,
                        doc_text,
                        diff_excerpt,
                        api_key,
                        base_url,
                        model,
                    )
                ] = agent_key
            for fut in concurrent.futures.as_completed(futures):
                found, note = fut.result()
                llm_findings.extend(found)
                if note:
                    llm_notes.append(note)
        llm_summary = f"已并发调用 4 个 Agent（模型 `{model}`）" + (
            f"；部分降级：{'; '.join(llm_notes)}" if llm_notes else ""
        )
    else:
        if not enable_llm:
            llm_summary = "纯静态规则模式（已通过 --no-llm 指定）"
        elif not files:
            llm_summary = "无代码变更，跳过大模型评审"
        else:
            llm_summary = "纯静态规则模式（未配置 AICR_API_KEY，自动兜底不阻塞 CI）"

    all_findings = _dedupe_findings(static_findings + llm_findings)
    penalties = rules_cfg.get("scoring", {}).get("penalties", {"P0": 25, "P1": 10, "P2": 3})
    weights = rules_cfg.get("scoring", {}).get(
        "weights",
        {"security": 0.35, "architecture": 0.25, "performance": 0.25, "quality_brand": 0.15},
    )

    agent_scores: List[AgentScore] = []
    weighted_sum = 0.0
    total_weight = 0.0
    has_p0 = any(f.severity == "P0" for f in all_findings)
    has_p1 = any(f.severity == "P1" for f in all_findings)

    for agent_key, display in AGENT_DISPLAY_NAMES.items():
        items = [f for f in all_findings if f.agent == agent_key]
        p0 = sum(1 for f in items if f.severity == "P0")
        p1 = sum(1 for f in items if f.severity == "P1")
        p2 = sum(1 for f in items if f.severity == "P2")
        score = max(0, 100 - p0 * penalties.get("P0", 25) - p1 * penalties.get("P1", 10) - p2 * penalties.get("P2", 3))
        w = float(weights.get(agent_key, 0.25))
        weighted_sum += score * w
        total_weight += w
        agent_scores.append(
            AgentScore(
                agent=agent_key,
                display_name=display,
                score=score,
                weight=w,
                p0=p0,
                p1=p1,
                p2=p2,
                mode="static+llm" if llm_active else "static",
            )
        )

    total_score = int(round(weighted_sum / total_weight)) if total_weight > 0 else 100
    grade = _grade_from_score(total_score)

    if has_p0:
        status = "blocked"
        labels = ["aicr:blocked", f"aicr:score-{grade}"]
    elif has_p1 or total_score < 85:
        status = "needs-attention"
        labels = ["aicr:needs-attention", f"aicr:score-{grade}"]
    else:
        status = "pass"
        labels = ["aicr:pass", f"aicr:score-{grade}"]

    return ReviewReport(
        rules_version=str(rules_cfg.get("version", "1.0.0")),
        llm_enabled=llm_active,
        llm_note=llm_summary,
        total_score=total_score,
        grade=grade,
        status=status,
        labels=labels,
        agent_scores=agent_scores,
        findings=all_findings,
        changed_files=[f.path for f in files],
        required_reviewers=required_reviewers or [],
        reviewers_by_module=reviewers_by_module or {},
    )
