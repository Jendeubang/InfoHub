#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""RAG 参数实验框架（同一问题集对比多组参数，输出 Markdown 报告）。

============================ 使用说明 / README ============================

0. 依赖：仅 Python 3.8+ 标准库（urllib/json/argparse 等），无需 requests，
   无需 .workbuddy，不依赖任何上游代码改动。

1. 准备 token：
     export WEKNORA_TOKEN="<你的 Bearer access token>"
   # 也可以用 --token 显式传入。会话/聊天接口需要 chat 能力（或 full-access）；
   # 若使用 --apply-config 改检索配置，还需要空间管理员权限。

2. 准备问题集（--questions-file）：JSON 数组，每题至少含 question：
     [{"id": "q001", "question": "...", "keywords": ["关键词A", "关键词B"]}]
   参考 scripts/rag_experiment_questions.example.json。

3. 准备变体（--variants-file）：JSON 数组，每项含 name，可选
   rerank_threshold / top_k / vector_threshold / keyword_threshold / chunking：
     [{"name": "baseline"},
      {"name": "low_threshold", "vector_threshold": 0.2, "rerank_threshold": 0.1}]
   参考 scripts/rag_experiment_variants.example.json。

4. 运行（默认只跑问题集，不修改服务端配置）：
     python scripts/rag_experiment.py \
       --kb-id kb-xxxx \
       --questions-file scripts/rag_experiment_questions.example.json \
       --variants-file scripts/rag_experiment_variants.example.json \
       --output scripts/rag_experiment_report.md \
       --limit 5

   先用 --limit 5 做冒烟测试；确认无误后再跑全量。

5. 【可选】真正把参数应用到服务端再评测：加 --apply-config。
   注意：这会调用 PUT /api/v1/tenants/kv/retrieval-config，修改的是**整个空间**
   的检索配置，会影响其他用户/会话，需要 Admin 权限。脚本会在每个变体运行前
   打补丁、运行后尽力恢复原配置。默认不加此开关时，变体参数只写入报告，
   不调用任何配置修改接口。

======================== 与现有 124 题评测集衔接 =========================

本框架刻意与评测集格式解耦：只要把 124 题导出成上面的 questions JSON，
所有变体共用同一份文件，即可公平对比。建议做法：

  a) 124 题若在表格/评测平台中：导出列 question 与期望关键词，生成
     [{"id": "001", "question": "...", "keywords": [...]}, ...] 的 JSON 数组。
  b) 若来源是仓库自带的 dataset/qa_dataset.py 的 Parquet 采样文件：
     queries.parquet 的 (id, text) 映射到 (id, question)，从 answers.parquet /
     qrels.parquet 抽取要点作为 keywords；该工具面向 MS MARCO 类数据集，
     与“124 题评测集”不是同一份数据，不要直接混用。
  c) 也可以用内置评估接口 POST /api/v1/evaluation 跑 Precision/Recall 等指标
     （需要 Admin + Parquet 数据集），本框架补充的是“生成答案关键词命中 +
     引用数量 + 耗时”的轻量对比视角，两者可交叉验证。
  d) 关键词建议 2~5 个、使用答案中稳定出现的专有名词/数字；命中判定默认为
     “任一关键词出现”（--match-mode all 可改为“全部出现”）。

============================== 已知限制 ===============================

  * knowledge-chat 请求体不支持逐请求覆盖检索参数（见
    internal/handler/session/types.go 的 CreateKnowledgeQARequest）。因此
    --apply-config 走空间级 retrieval-config，是全局变更；默认不启用。
  * top_k 默认映射到 rerank_top_k；若想精确控制，请在 variant 中直接写
    rerank_top_k 或 embedding_top_k。
  * chunking 属于知识库/智能体配置，retrieval-config 无对应字段；代码中留了
    TODO，当前只会记录在报告中，不会应用（即使 --apply-config）。
  * SSE 中 references 事件可能多次推送；引用数按 chunk id 去重统计。
  * 每题新建独立会话，避免历史对话污染答案；失败题仍计入报告。
"""

import argparse
import json
import os
import sys
import time
import urllib.error
import urllib.request
from datetime import datetime, timezone

DEFAULT_BASE_URL = "http://localhost:8080/api/v1"
DEFAULT_OUTPUT = "rag_experiment_report.md"
DEFAULT_TIMEOUT = 120.0

# 变体字段 -> 空间检索配置字段。
# TODO: 字段名依据 frontend/src/api/retrieval.ts 的 RetrievalConfig 与
#       internal/types/retrieval_config.go 推断；部署版本不同请核对后再启用
#       --apply-config。
RETRIEVAL_FIELD_MAP = {
    "vector_threshold": "vector_threshold",
    "keyword_threshold": "keyword_threshold",
    "rerank_threshold": "rerank_threshold",
    "rerank_top_k": "rerank_top_k",
    "embedding_top_k": "embedding_top_k",
    "top_k": "rerank_top_k",  # 通用别名；精确控制请用 rerank_top_k / embedding_top_k
}

VARIANT_OPTIONAL_FIELDS = (
    "rerank_threshold",
    "top_k",
    "rerank_top_k",
    "embedding_top_k",
    "vector_threshold",
    "keyword_threshold",
    "chunking",
)


class ExperimentError(Exception):
    """实验框架自身或服务端返回的可读错误。"""


class ApiError(ExperimentError):
    def __init__(self, message, status=None, body=None):
        super().__init__(message)
        self.status = status
        self.body = body


class WeknoraClient:
    """极简 HTTP 客户端：仅用标准库，支持 JSON 与 SSE。"""

    def __init__(self, base_url, token, timeout=DEFAULT_TIMEOUT):
        self.base_url = base_url.rstrip("/")
        self.token = token
        self.timeout = timeout

    def _url(self, path):
        return self.base_url + "/" + path.lstrip("/")

    def _headers(self, accept="application/json"):
        return {
            "Authorization": "Bearer " + self.token,
            "Accept": accept,
            "Content-Type": "application/json",
        }

    def request_json(self, method, path, payload=None):
        data = None
        if payload is not None:
            data = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        request = urllib.request.Request(
            self._url(path),
            data=data,
            headers=self._headers(),
            method=method,
        )
        try:
            with urllib.request.urlopen(request, timeout=self.timeout) as response:
                raw = response.read()
        except urllib.error.HTTPError as exc:
            body = exc.read().decode("utf-8", "replace")
            raise ApiError(
                "HTTP %s %s -> %s: %s"
                % (method, path, exc.code, body[:500]),
                status=exc.code,
                body=body,
            )
        except urllib.error.URLError as exc:
            raise ApiError("网络错误 %s %s: %s" % (method, path, exc.reason))
        if not raw:
            return {}
        try:
            return json.loads(raw.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            raise ApiError("%s %s 返回非 JSON: %s" % (method, path, exc))

    def create_session(self, title):
        response = self.request_json("POST", "/sessions", {"title": title})
        data = response.get("data") if isinstance(response, dict) else None
        session_id = data.get("id") if isinstance(data, dict) else None
        if not session_id:
            raise ApiError("创建会话失败，响应缺少 data.id: %s" % str(response)[:300])
        return str(session_id)

    def knowledge_chat(self, session_id, payload):
        """调用 SSE 聊天接口，返回解析后的事件列表。"""
        request = urllib.request.Request(
            self._url("/knowledge-chat/" + session_id),
            data=json.dumps(payload, ensure_ascii=False).encode("utf-8"),
            headers=self._headers("text/event-stream"),
            method="POST",
        )
        events = []
        event_type = ""
        data_lines = []

        def flush():
            if not data_lines:
                return None
            text = "\n".join(data_lines)
            try:
                parsed = json.loads(text)
            except json.JSONDecodeError:
                parsed = {"response_type": event_type, "content": text}
            return parsed if isinstance(parsed, dict) else None

        try:
            with urllib.request.urlopen(request, timeout=self.timeout) as response:
                for raw_line in response:
                    line = raw_line.decode("utf-8", "replace").rstrip("\r\n")
                    if line == "":
                        parsed = flush()
                        if parsed is not None:
                            events.append(parsed)
                            if parsed.get("response_type") == "complete":
                                break
                        data_lines = []
                        event_type = ""
                        continue
                    if line.startswith("event:"):
                        event_type = line[len("event:"):].strip()
                    elif line.startswith("data:"):
                        data_lines.append(line[len("data:"):].lstrip(" "))
                else:
                    parsed = flush()
                    if parsed is not None:
                        events.append(parsed)
        except urllib.error.HTTPError as exc:
            body = exc.read().decode("utf-8", "replace")
            raise ApiError("knowledge-chat HTTP %s: %s" % (exc.code, body[:500]), status=exc.code, body=body)
        except urllib.error.URLError as exc:
            raise ApiError("knowledge-chat 网络错误: %s" % exc.reason)
        return events


def load_json_list(path, label):
    try:
        with open(path, "r", encoding="utf-8") as handle:
            data = json.load(handle)
    except OSError as exc:
        raise ExperimentError("无法读取%s %s: %s" % (label, path, exc))
    except json.JSONDecodeError as exc:
        raise ExperimentError("%s %s 不是合法 JSON: %s" % (label, path, exc))
    if not isinstance(data, list):
        raise ExperimentError("%s %s 必须是 JSON 数组" % (label, path))
    return data


def load_questions(path):
    raw = load_json_list(path, "问题集")
    questions = []
    for index, item in enumerate(raw, 1):
        if not isinstance(item, dict):
            raise ExperimentError("问题集第 %d 项必须是对象" % index)
        question = str(item.get("question") or "").strip()
        if not question:
            raise ExperimentError("问题集第 %d 项缺少 question" % index)
        keywords = item.get("keywords") or []
        if not isinstance(keywords, list):
            raise ExperimentError("问题集第 %d 项的 keywords 必须是数组" % index)
        questions.append(
            {
                "id": str(item.get("id") or "q%03d" % index),
                "question": question,
                "keywords": [str(word).strip() for word in keywords if str(word).strip()],
            }
        )
    if not questions:
        raise ExperimentError("问题集为空: %s" % path)
    return questions


def load_variants(path):
    raw = load_json_list(path, "变体集")
    variants = []
    for index, item in enumerate(raw, 1):
        if not isinstance(item, dict):
            raise ExperimentError("变体集第 %d 项必须是对象" % index)
        name = str(item.get("name") or "").strip()
        if not name:
            raise ExperimentError("变体集第 %d 项缺少 name" % index)
        variant = {"name": name, "params": {}}
        for field in VARIANT_OPTIONAL_FIELDS:
            if field in item:
                value = item[field]
                if field != "chunking" and value is not None:
                    if not isinstance(value, (int, float)) or isinstance(value, bool):
                        raise ExperimentError("变体 %s 的 %s 必须是数字" % (name, field))
                variant["params"][field] = value
        variants.append(variant)
    if not variants:
        raise ExperimentError("变体集为空: %s" % path)
    return variants


def get_retrieval_config(client):
    response = client.request_json("GET", "/tenants/kv/retrieval-config")
    data = response.get("data") if isinstance(response, dict) else None
    if isinstance(data, dict) and isinstance(data.get("config"), dict):
        data = data["config"]
    if not isinstance(data, dict):
        raise ApiError("读取 retrieval-config 失败，响应缺少 data: %s" % str(response)[:300])
    return data


def apply_variant_config(client, variant):
    """仅在 --apply-config 时调用；返回恢复所需的原配置快照。

    TODO(chunking): 分块参数属于知识库/智能体配置，retrieval-config 无对应字段。
      若要做分块实验，需要在此处额外调用 KB/Agent 更新接口，并用独立知识库，
      避免污染基准 KB；当前版本只在报告中记录 chunking 声明。
    """
    patch = {}
    for field, value in variant["params"].items():
        config_key = RETRIEVAL_FIELD_MAP.get(field)
        if config_key and value is not None:
            patch[config_key] = value
    if not patch:
        return None
    previous = get_retrieval_config(client)
    updated = dict(previous)
    updated.update(patch)
    client.request_json("PUT", "/tenants/kv/retrieval-config", updated)
    return previous


def restore_retrieval_config(client, previous):
    if previous is None:
        return None
    try:
        client.request_json("PUT", "/tenants/kv/retrieval-config", previous)
    except ExperimentError as exc:
        return "恢复 retrieval-config 失败: %s" % exc
    return None


def dedupe_references(references):
    seen = set()
    unique = []
    for ref in references:
        if not isinstance(ref, dict):
            continue
        key = ref.get("id")
        if not key:
            key = json.dumps(ref, sort_keys=True, ensure_ascii=False)
        key = str(key)
        if key in seen:
            continue
        seen.add(key)
        unique.append(ref)
    return unique


def keyword_result(answer, keywords, match_mode):
    lowered = answer.lower()
    hits = [word for word in keywords if word.lower() in lowered]
    if not keywords:
        matched = False
    elif match_mode == "all":
        matched = len(hits) == len(keywords)
    else:
        matched = bool(hits)
    return matched, hits


def run_question(client, kb_id, question, match_mode):
    result = {
        "id": question["id"],
        "question": question["question"],
        "matched": False,
        "hit_keywords": [],
        "elapsed": 0.0,
        "references": 0,
        "answer_chars": 0,
        "error": None,
        "session_id": None,
    }
    try:
        session_id = client.create_session(
            "rag-experiment-%s-%s" % (question["id"], int(time.time() * 1000))
        )
        result["session_id"] = session_id
        # TODO: knowledge-chat 不支持逐请求 retrieval override；如需按变体改参数，
        #       只能通过 --apply-config 修改空间级 retrieval-config。
        payload = {
            "query": question["question"],
            "knowledge_base_ids": [kb_id],
            "disable_title": True,
            "channel": "api",
        }
        started = time.monotonic()
        events = client.knowledge_chat(session_id, payload)
        result["elapsed"] = time.monotonic() - started

        answer_parts = []
        references = []
        for event in events:
            response_type = event.get("response_type")
            if response_type == "answer":
                answer_parts.append(str(event.get("content") or ""))
            elif response_type == "references":
                refs = event.get("knowledge_references")
                if isinstance(refs, list):
                    references.extend(refs)
            elif response_type == "error":
                result["error"] = str(event.get("content") or "SSE error 事件")
        answer = "".join(answer_parts)
        result["answer_chars"] = len(answer)
        result["references"] = len(dedupe_references(references))
        if not answer and not result["error"]:
            result["error"] = "空回答（未收到 answer 事件）"
        if not result["error"]:
            matched, hits = keyword_result(answer, question["keywords"], match_mode)
            result["matched"] = matched
            result["hit_keywords"] = hits
    except ExperimentError as exc:
        result["error"] = str(exc)
    except Exception as exc:  # 保证单题失败不中断整轮实验
        result["error"] = "未预期错误: %s: %s" % (type(exc).__name__, exc)
    return result


def run_variant(client, variant, questions, kb_id, match_mode, apply_config, limit):
    selected = questions[:limit] if limit else questions
    snapshot = None
    config_error = None
    if apply_config:
        try:
            snapshot = apply_variant_config(client, variant)
        except ExperimentError as exc:
            config_error = "应用参数失败: %s" % exc
    records = []
    try:
        total = len(selected)
        for position, question in enumerate(selected, 1):
            print(
                "[%s] (%d/%d) %s" % (variant["name"], position, total, question["id"]),
                file=sys.stderr,
            )
            records.append(run_question(client, kb_id, question, match_mode))
    finally:
        if apply_config and snapshot is not None:
            restore_error = restore_retrieval_config(client, snapshot)
            if restore_error:
                config_error = (config_error + "; " if config_error else "") + restore_error

    answered = [r for r in records if not r["error"]]
    summary = {
        "variant": variant["name"],
        "params": variant["params"],
        "config_applied": bool(apply_config and snapshot is not None and not config_error),
        "config_skipped": bool(apply_config and snapshot is None and not config_error),
        "config_error": config_error,
        "questions": len(records),
        "hits": sum(1 for r in answered if r["matched"]),
        "avg_elapsed": (sum(r["elapsed"] for r in answered) / len(answered)) if answered else 0.0,
        "avg_references": (sum(r["references"] for r in answered) / len(answered)) if answered else 0.0,
        "failures": [r for r in records if r["error"]],
        "records": records,
    }
    return summary


def md_escape(value):
    return str(value).replace("|", "\\|").replace("\n", "<br>")


def render_report(summaries, args, questions_count):
    generated = datetime.now(timezone.utc).astimezone().strftime("%Y-%m-%d %H:%M:%S %z")
    lines = [
        "# RAG 参数实验报告",
        "",
        "- 生成时间：%s" % generated,
        "- 服务地址：`%s`" % args.base_url,
        "- 知识库 ID：`%s`" % args.kb_id,
        "- 问题集：`%s`（共 %d 题）" % (args.questions_file, questions_count),
        "- 变体集：`%s`" % args.variants_file,
        "- 关键词匹配：`%s`" % ("全部出现" if args.match_mode == "all" else "任一出现"),
        "- 参数应用：`%s`" % (
            "是（--apply-config，空间级 retrieval-config；运行后已尽力恢复）"
            if args.apply_config
            else "否（默认仅跑问题集，未修改服务端配置）"
        ),
        "",
        "> 说明：每题新建独立会话；关键词命中基于 answer 事件拼接文本；引用数按 chunk id 去重。",
        "",
        "## 汇总",
        "",
        "| variant | 问题数 | 命中数 | 命中率 | 平均耗时(s) | 平均引用数 | 失败数 | 参数状态 |",
        "| --- | ---: | ---: | ---: | ---: | ---: | ---: | --- |",
    ]
    for summary in summaries:
        total = summary["questions"]
        hit_rate = ("%.1f%%" % (100.0 * summary["hits"] / total)) if total else "0.0%"
        if not args.apply_config:
            status = "声明未应用"
        elif summary["config_error"]:
            status = "应用失败"
        elif summary["config_skipped"]:
            status = "无参数可应用"
        else:
            status = "已应用并恢复"
        lines.append(
            "| %s | %d | %d | %s | %.2f | %.2f | %d | %s |"
            % (
                md_escape(summary["variant"]),
                total,
                summary["hits"],
                hit_rate,
                summary["avg_elapsed"],
                summary["avg_references"],
                len(summary["failures"]),
                status,
            )
        )
    lines.extend(["", "## 变体明细", ""])
    for summary in summaries:
        params = json.dumps(summary["params"], ensure_ascii=False, sort_keys=True)
        lines.extend(
            [
                "### %s" % md_escape(summary["variant"]),
                "",
                "- 声明参数：`%s`" % md_escape(params),
                "- 配置应用：%s" % (
                    "是" if summary["config_applied"] else "否（默认不修改服务端配置，参数仅记录）"
                ),
            ]
        )
        if summary["config_error"]:
            lines.append("- 配置问题：%s" % md_escape(summary["config_error"]))
        lines.extend(
            [
                "",
                "| 问题ID | 命中 | 命中关键词 | 耗时(s) | 引用数 | 回答字数 | 错误 |",
                "| --- | --- | --- | ---: | ---: | ---: | --- |",
            ]
        )
        for record in summary["records"]:
            lines.append(
                "| %s | %s | %s | %.2f | %d | %d | %s |"
                % (
                    md_escape(record["id"]),
                    "Y" if record["matched"] else ("N" if not record["error"] else "-"),
                    md_escape("、".join(record["hit_keywords"]) or "-"),
                    record["elapsed"],
                    record["references"],
                    record["answer_chars"],
                    md_escape(record["error"] or "-"),
                )
            )
        lines.append("")

    lines.extend(["## 失败清单", ""])
    failures = [
        (summary["variant"], record) for summary in summaries for record in summary["failures"]
    ]
    if not failures:
        lines.append("无失败项。")
    else:
        lines.extend(
            [
                "| variant | 问题ID | 问题 | 错误 |",
                "| --- | --- | --- | --- |",
            ]
        )
        for variant_name, record in failures:
            lines.append(
                "| %s | %s | %s | %s |"
                % (
                    md_escape(variant_name),
                    md_escape(record["id"]),
                    md_escape(record["question"]),
                    md_escape(record["error"]),
                )
            )
    lines.extend(
        [
            "",
            "## 已知限制",
            "",
            "- knowledge-chat 不支持逐请求检索参数；`--apply-config` 修改的是空间级配置，需 Admin 且会影响其他用户。",
            "- `top_k` 默认映射到 `rerank_top_k`；`chunking` 暂时只记录不应用（见脚本 TODO）。",
            "- 命中率是关键词启发式指标，不等同于语义正确性；建议结合人工抽检与内置 evaluation 指标。",
            "",
        ]
    )
    return "\n".join(lines)


def parse_args(argv=None):
    parser = argparse.ArgumentParser(
        description="RAG 参数实验：同一问题集对比多组参数，输出 Markdown 报告",
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog="详见脚本头部注释或 scripts/rag_experiment.md。",
    )
    parser.add_argument("--base-url", default=DEFAULT_BASE_URL, help="API 根地址，默认 %(default)s")
    parser.add_argument("--token", default=os.environ.get("WEKNORA_TOKEN"), help="Bearer token；默认读环境变量 WEKNORA_TOKEN")
    parser.add_argument("--kb-id", required=True, help="用于问答的知识库 ID")
    parser.add_argument("--questions-file", required=True, help="问题集 JSON 数组文件")
    parser.add_argument("--variants-file", required=True, help="参数变体 JSON 数组文件")
    parser.add_argument("--output", default=DEFAULT_OUTPUT, help="Markdown 报告输出路径，默认 %(default)s")
    parser.add_argument("--limit", type=int, default=None, help="每个变体只跑前 N 题（冒烟测试用）")
    parser.add_argument("--match-mode", choices=("any", "all"), default="any", help="关键词命中判定，默认 any")
    parser.add_argument("--timeout", type=float, default=DEFAULT_TIMEOUT, help="单次请求超时秒数，默认 %(default)s")
    parser.add_argument(
        "--apply-config",
        action="store_true",
        help="在每个变体前应用空间级 retrieval-config 并在结束后恢复；默认不修改服务端配置",
    )
    args = parser.parse_args(argv)
    if not args.token:
        parser.error("必须提供 --token 或设置环境变量 WEKNORA_TOKEN")
    if args.limit is not None and args.limit < 1:
        parser.error("--limit 必须是正整数")
    if args.timeout <= 0:
        parser.error("--timeout 必须大于 0")
    return args


def main(argv=None):
    args = parse_args(argv)
    try:
        questions = load_questions(args.questions_file)
        variants = load_variants(args.variants_file)
        client = WeknoraClient(args.base_url, args.token, args.timeout)
        summaries = []
        for variant in variants:
            summaries.append(
                run_variant(
                    client,
                    variant,
                    questions,
                    args.kb_id,
                    args.match_mode,
                    args.apply_config,
                    args.limit,
                )
            )
        report = render_report(summaries, args, len(questions))
        output_dir = os.path.dirname(os.path.abspath(args.output))
        if output_dir and not os.path.isdir(output_dir):
            os.makedirs(output_dir, exist_ok=True)
        with open(args.output, "w", encoding="utf-8") as handle:
            handle.write(report)
        total_failures = sum(len(item["failures"]) for item in summaries)
        print("报告已写入: %s" % args.output)
        print("变体数: %d；失败题数: %d" % (len(summaries), total_failures))
        return 1 if total_failures else 0
    except ExperimentError as exc:
        print("错误: %s" % exc, file=sys.stderr)
        return 2


if __name__ == "__main__":
    sys.exit(main())
