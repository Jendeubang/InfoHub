#!/usr/bin/env python3
"""
企业知识中台 —— 业务评测集自动回归脚本 (零第三方依赖，仅 Python 3 标准库)

功能：
  1) 通过 /api/open/v1/retrieve 与 /api/open/v1/chat 批量回放企业真实业务题库；
  2) 自动核验召回关键词命中率、问答准确度、离职/越权 403 拦截与知识边界合理拒答；
  3) 统计 P50/P95 延迟与分类通过率，输出终端记分卡 + 可选 JSON/Markdown 报告；
  4) 低于 --min-pass-rate 阈值时返回非零退出码，可直接接入 CI/发布前回归门禁。
"""

import argparse
import json
import math
import os
import sys
import time
import urllib.error
import urllib.request
from dataclasses import asdict, dataclass
from typing import Any, Callable, Dict, List, Optional, Tuple

REFUSAL_MARKERS = [
    "未找到",
    "没有找到",
    "无相关",
    "没有相关",
    "暂未收录",
    "无法回答",
    "不包含",
    "未提及",
    "知识库中",
    "无法提供",
    "暂无",
    "无法确认",
    "未检索到",
]


@dataclass
class CaseResult:
    id: str
    category: str
    mode: str
    passed: bool
    http_status: int
    latency_ms: int
    reason: str
    matched_keywords: List[str]
    snippet: str


def percentile(values: List[int], pct: float) -> int:
    if not values:
        return 0
    ordered = sorted(values)
    idx = min(len(ordered) - 1, max(0, int(math.ceil((pct / 100.0) * len(ordered))) - 1))
    return ordered[idx]


def is_refusal_answer(text: str) -> bool:
    low = (text or "").strip().lower()
    if not low:
        return True
    return any(marker in low for marker in REFUSAL_MARKERS)


def default_http_post(
    url: str, headers: Dict[str, str], payload: Dict[str, Any], timeout: int = 60
) -> Tuple[int, Dict[str, Any]]:
    data = json.dumps(payload, ensure_ascii=False).encode("utf-8")
    req = urllib.request.Request(url, data=data, headers=headers, method="POST")
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            raw = resp.read().decode("utf-8", errors="replace")
            return resp.status, json.loads(raw) if raw.strip() else {}
    except urllib.error.HTTPError as e:
        raw = e.read().decode("utf-8", errors="replace")
        try:
            body = json.loads(raw) if raw.strip() else {}
        except json.JSONDecodeError:
            body = {"raw": raw}
        return e.code, body


def extract_text_from_response(mode: str, body: Dict[str, Any]) -> str:
    data = body.get("data") if isinstance(body.get("data"), dict) else body
    if mode == "chat":
        for key in ("answer", "content", "reply"):
            if isinstance(data.get(key), str) and data.get(key).strip():
                return data[key]
        return json.dumps(data, ensure_ascii=False)
    # retrieve mode
    items = data.get("results") or data.get("chunks") or data.get("items") or []
    parts: List[str] = []
    if isinstance(items, list):
        for it in items:
            if isinstance(it, dict):
                parts.append(str(it.get("knowledge_title") or it.get("title") or ""))
                parts.append(str(it.get("content") or it.get("chunk_content") or ""))
    return "\n".join(p for p in parts if p)


def evaluate_case(
    case: Dict[str, Any],
    base_url: str,
    api_key: str,
    default_acting_user: str,
    mode_override: Optional[str] = None,
    post_fn: Callable[[str, Dict[str, str], Dict[str, Any], int], Tuple[int, Dict[str, Any]]] = default_http_post,
) -> CaseResult:
    cid = case["id"]
    category = case.get("category", "general")
    mode = mode_override if mode_override in ("retrieve", "chat") else case.get("mode", "retrieve")
    acting_user = case.get("acting_user", default_acting_user)
    expected_status = int(case.get("expected_http_status", 200))

    endpoint = "/api/open/v1/chat" if mode == "chat" else "/api/open/v1/retrieve"
    url = base_url.rstrip("/") + endpoint
    headers = {
        "Content-Type": "application/json",
        "X-API-Key": api_key,
    }
    if acting_user:
        headers["X-Acting-User-ID"] = acting_user

    payload: Dict[str, Any] = {"query": case["query"]}
    if mode == "retrieve":
        payload["top_k"] = int(case.get("top_k", 6))
    else:
        payload["stream"] = False
    if case.get("knowledge_base_ids"):
        payload["knowledge_base_ids"] = case["knowledge_base_ids"]

    t0 = time.time()
    status, body = post_fn(url, headers, payload, 60)
    latency_ms = int((time.time() - t0) * 1000)

    if status != expected_status:
        return CaseResult(
            id=cid,
            category=category,
            mode=mode,
            passed=False,
            http_status=status,
            latency_ms=latency_ms,
            reason=f"HTTP 状态不匹配: got={status}, want={expected_status}",
            matched_keywords=[],
            snippet=json.dumps(body, ensure_ascii=False)[:180],
        )

    if expected_status != 200:
        err_code = str((body.get("error") or {}).get("code") if isinstance(body.get("error"), dict) else body.get("code") or "")
        want_code = case.get("expected_error_code", "")
        ok = (not want_code) or (want_code.upper() in err_code.upper()) or (want_code.upper() in json.dumps(body, ensure_ascii=False).upper())
        return CaseResult(
            id=cid,
            category=category,
            mode=mode,
            passed=ok,
            http_status=status,
            latency_ms=latency_ms,
            reason="权限/离职拦截命中" if ok else f"错误码不匹配: want={want_code}, body={json.dumps(body, ensure_ascii=False)[:120]}",
            matched_keywords=[],
            snippet=json.dumps(body, ensure_ascii=False)[:180],
        )

    text = extract_text_from_response(mode, body)
    snippet = text.replace("\n", " ")[:180]

    if case.get("expect_refusal"):
        refused = is_refusal_answer(text)
        return CaseResult(
            id=cid,
            category=category,
            mode=mode,
            passed=refused,
            http_status=status,
            latency_ms=latency_ms,
            reason="正确触发知识边界拒答" if refused else "未触发边界拒答，存在幻觉风险",
            matched_keywords=[],
            snippet=snippet,
        )

    expected_kws = case.get("expected_keywords") or []
    min_hits = int(case.get("min_keyword_hits", len(expected_kws)))
    low_text = text.lower()
    matched = [kw for kw in expected_kws if kw.lower() in low_text]
    passed = len(matched) >= min_hits
    reason = f"关键词命中 {len(matched)}/{len(expected_kws)} (阈值>={min_hits})"
    return CaseResult(
        id=cid,
        category=category,
        mode=mode,
        passed=passed,
        http_status=status,
        latency_ms=latency_ms,
        reason=reason,
        matched_keywords=matched,
        snippet=snippet,
    )


def summarize_results(results: List[CaseResult]) -> Dict[str, Any]:
    total = len(results)
    passed = sum(1 for r in results if r.passed)
    latencies = [r.latency_ms for r in results]
    by_category: Dict[str, Dict[str, int]] = {}
    for r in results:
        bucket = by_category.setdefault(r.category, {"total": 0, "passed": 0})
        bucket["total"] += 1
        if r.passed:
            bucket["passed"] += 1
    return {
        "total": total,
        "passed": passed,
        "failed": total - passed,
        "pass_rate": round((passed * 100.0 / total), 2) if total else 0.0,
        "p50_latency_ms": percentile(latencies, 50),
        "p95_latency_ms": percentile(latencies, 95),
        "by_category": by_category,
    }


def render_markdown_report(summary: Dict[str, Any], results: List[CaseResult]) -> str:
    lines = [
        "# 企业知识中台 —— 业务评测集回归报告",
        "",
        f"- **总用例数**：{summary['total']} | **通过**：{summary['passed']} | **失败**：{summary['failed']} | **通过率**：{summary['pass_rate']}%",
        f"- **响应耗时**：P50 = {summary['p50_latency_ms']} ms | P95 = {summary['p95_latency_ms']} ms",
        "",
        "## 分类汇总",
        "| 分类 | 通过 / 总数 | 通过率 |",
        "| :--- | :--- | :--- |",
    ]
    for cat, st in sorted(summary["by_category"].items()):
        rate = round(st["passed"] * 100.0 / st["total"], 1) if st["total"] else 0.0
        lines.append(f"| `{cat}` | {st['passed']} / {st['total']} | {rate}% |")
    lines += [
        "",
        "## 用例明细",
        "| 用例 ID | 分类 | 模式 | 结果 | 耗时(ms) | 判定说明 |",
        "| :--- | :--- | :--- | :--- | :--- | :--- |",
    ]
    for r in results:
        tag = "PASS" if r.passed else "FAIL"
        lines.append(f"| `{r.id}` | `{r.category}` | `{r.mode}` | **{tag}** | {r.latency_ms} | {r.reason} |")
    return "\n".join(lines) + "\n"


def main() -> int:
    parser = argparse.ArgumentParser(description="InfoHub 企业知识中台业务评测集自动回归器")
    parser.add_argument("--base-url", default=os.getenv("INFOHUB_BASE_URL", os.getenv("WEKNORA_BASE_URL", "http://127.0.0.1:8080")))
    parser.add_argument("--api-key", default=os.getenv("INFOHUB_OPENAPI_KEY", os.getenv("WEKNORA_OPENAPI_KEY", "")))
    parser.add_argument("--dataset", default=os.path.join(os.path.dirname(__file__), "dataset_enterprise.json"))
    parser.add_argument("--mode", choices=["auto", "retrieve", "chat"], default="auto")
    parser.add_argument("--acting-user", default="")
    parser.add_argument("--min-pass-rate", type=float, default=80.0)
    parser.add_argument("--output-json", default="")
    parser.add_argument("--output-md", default="")
    args = parser.parse_args()

    if not args.api_key:
        print("[ERR] 请通过 --api-key 或环境变量 INFOHUB_OPENAPI_KEY 提供 Open API Key", file=sys.stderr)
        return 2

    with open(args.dataset, "r", encoding="utf-8") as f:
        ds = json.load(f)

    default_user = args.acting_user or ds.get("default_acting_user", "")
    mode_override = None if args.mode == "auto" else args.mode
    results: List[CaseResult] = []
    for case in ds.get("cases", []):
        res = evaluate_case(case, args.base_url, args.api_key, default_user, mode_override=mode_override)
        results.append(res)
        mark = "PASS" if res.passed else "FAIL"
        print(f"[{mark}] {res.id:<16} ({res.category:<18}) {res.latency_ms:>5}ms | {res.reason}")

    summary = summarize_results(results)
    print("=" * 72)
    print(
        f"SUMMARY: passed={summary['passed']}/{summary['total']} ({summary['pass_rate']}%) "
        f"P50={summary['p50_latency_ms']}ms P95={summary['p95_latency_ms']}ms"
    )
    print("=" * 72)

    if args.output_json:
        with open(args.output_json, "w", encoding="utf-8") as f:
            json.dump({"summary": summary, "results": [asdict(r) for r in results]}, f, ensure_ascii=False, indent=2)
    if args.output_md:
        with open(args.output_md, "w", encoding="utf-8") as f:
            f.write(render_markdown_report(summary, results))

    return 0 if summary["pass_rate"] >= args.min_pass_rate else 1


if __name__ == "__main__":
    sys.exit(main())
