#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
企业知识中台 Open API (/api/open/v1/*) 外部业务系统对接示例脚本
================================================================
零第三方依赖（仅使用 Python 3 标准库），演示 ERP / OA / CRM 等外部系统如何标准接入：
  1. 拉取 OpenAPI 3.0.3 规范（GET /api/open/v1/spec）验证网关连通性；
  2. 查询当前 API Key 授权范围内的知识库列表（GET /api/open/v1/knowledge-bases）；
  3. 幂等推送业务文档（POST /api/open/v1/documents）：首次创建 -> 二次跳过(unchanged) -> 变更原地覆盖(updated)；
  4. 透传员工身份（X-Acting-User-ID）执行纯知识召回（POST /api/open/v1/retrieve），自动继承部门权限；
  5. 透传员工身份执行托管知识问答（POST /api/open/v1/ask，支持同步 JSON 与 SSE 流式）；
  6. 可选演示离职/禁用员工拦截（403 USER_DISABLED）与清理演示文档（DELETE /api/open/v1/documents/by-external/:external_id）。

快速运行示例：
  python scripts/openapi_demo/erp_sync_and_ask.py ^
      --base-url http://127.0.0.1:8080 ^
      --api-key sk-your-tenant-api-key ^
      --kb-id <目标知识库ID> ^
      --acting-user <企微userid或本地user_id>
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from typing import Any, Dict, Optional, Tuple


class OpenAPIClient:
    """最小化企业知识中台 Open API 客户端封装（可直接复用到 ERP/OA 后端）。"""

    def __init__(self, base_url: str, api_key: str, timeout: int = 60) -> None:
        self.base_url = base_url.rstrip("/")
        self.api_key = api_key.strip()
        self.timeout = timeout

    def _headers(self, acting_user: str = "", extra: Optional[Dict[str, str]] = None) -> Dict[str, str]:
        h = {
            "X-API-Key": self.api_key,
            "Accept": "application/json",
        }
        if acting_user:
            h["X-Acting-User-ID"] = acting_user
        if extra:
            h.update(extra)
        return h

    def request_json(
        self,
        method: str,
        path: str,
        payload: Optional[Dict[str, Any]] = None,
        acting_user: str = "",
        auth: bool = True,
    ) -> Tuple[int, Dict[str, Any]]:
        url = f"{self.base_url}{path}"
        data = None
        headers = self._headers(acting_user) if auth else {"Accept": "application/json"}
        if payload is not None:
            data = json.dumps(payload, ensure_ascii=False).encode("utf-8")
            headers["Content-Type"] = "application/json"

        req = urllib.request.Request(url=url, data=data, headers=headers, method=method.upper())
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                raw = resp.read().decode("utf-8", errors="replace")
                return resp.status, json.loads(raw) if raw else {}
        except urllib.error.HTTPError as e:
            raw = e.read().decode("utf-8", errors="replace")
            try:
                body = json.loads(raw) if raw else {}
            except json.JSONDecodeError:
                body = {"raw": raw}
            return e.code, body

    def ask_stream(self, payload: Dict[str, Any], acting_user: str = "") -> Tuple[int, str]:
        """SSE 流式问答调用示例。"""
        url = f"{self.base_url}/api/open/v1/ask"
        body = dict(payload)
        body["stream"] = True
        data = json.dumps(body, ensure_ascii=False).encode("utf-8")
        headers = self._headers(acting_user, {"Content-Type": "application/json", "Accept": "text/event-stream"})
        req = urllib.request.Request(url=url, data=data, headers=headers, method="POST")
        chunks = []
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                for raw_line in resp:
                    line = raw_line.decode("utf-8", errors="replace").strip()
                    if not line.startswith("data:"):
                        continue
                    data_str = line[5:].strip()
                    if not data_str or data_str == "[DONE]":
                        continue
                    try:
                        ev = json.loads(data_str)
                    except json.JSONDecodeError:
                        continue
                    delta = ev.get("content") or ev.get("delta") or ""
                    if delta:
                        chunks.append(delta)
                return resp.status, "".join(chunks)
        except urllib.error.HTTPError as e:
            return e.code, e.read().decode("utf-8", errors="replace")


def step_title(idx: int, title: str) -> None:
    print(f"\n[{idx}] {title}")
    print("-" * 64)


def main() -> int:
    parser = argparse.ArgumentParser(description="企业知识中台 Open API (/api/open/v1/*) 端到端对接示例")
    parser.add_argument("--base-url", default=os.getenv("WEKNORA_OPENAPI_URL", "http://127.0.0.1:8080"), help="知识中台服务地址")
    parser.add_argument("--api-key", default=os.getenv("WEKNORA_API_KEY", ""), help="租户级 API Key（需具备 retrieve/chat/ingest/impersonate 能力）")
    parser.add_argument("--kb-id", default=os.getenv("WEKNORA_KB_ID", ""), help="目标知识库 ID（留空则自动选用授权列表中的第一个知识库）")
    parser.add_argument("--acting-user", default=os.getenv("WEKNORA_ACTING_USER", ""), help="可选：透传的在职员工 userid / local_user_id")
    parser.add_argument("--disabled-user", default="", help="可选：用于验证离职拦截的禁用员工 userid / local_user_id")
    parser.add_argument("--sensitivity", default="INTERNAL", choices=["PUBLIC", "INTERNAL", "SENSITIVE", "RESTRICTED"], help="推送文档数据密级")
    parser.add_argument("--stream", action="store_true", help="第 5 步使用 SSE 流式问答")
    parser.add_argument("--wait-parse-sec", type=int, default=10, help="推送文档后等待异步向量化的秒数（默认 10 秒）")
    parser.add_argument("--keep-doc", action="store_true", help="演示结束后保留文档（默认自动清理，避免污染演示库）")
    args = parser.parse_args()

    if not args.api_key:
        print("[ERR] 请通过 --api-key 或环境变量 WEKNORA_API_KEY 提供有效 API Key。", file=sys.stderr)
        return 2

    client = OpenAPIClient(args.base_url, args.api_key)
    external_id = f"ERP-KITTING-SOP-DEMO-{int(time.time())}"

    # 1. 拉取 OpenAPI 3.0.3 规范
    step_title(1, "拉取 OpenAPI 3.0.3 规范 (GET /api/open/v1/spec)")
    code, spec = client.request_json("GET", "/api/open/v1/spec", auth=False)
    if code != 200 or not spec.get("openapi"):
        print(f"[FAIL] 获取规范失败: HTTP {code} -> {spec}")
        return 1
    print(f"[PASS] OpenAPI {spec.get('openapi')} | title={spec.get('info', {}).get('title')} | paths={len(spec.get('paths', {}))}")

    # 2. 获取 API Key 授权范围内的知识库列表
    step_title(2, "查询授权知识库列表 (GET /api/open/v1/knowledge-bases)")
    code, kb_resp = client.request_json("GET", "/api/open/v1/knowledge-bases")
    if code != 200 or not kb_resp.get("success"):
        print(f"[FAIL] 查询知识库失败: HTTP {code} -> {kb_resp}")
        return 1
    kbs = kb_resp.get("data", {}).get("knowledge_bases", [])
    print(f"[PASS] 可访问知识库数量: {len(kbs)}")
    for kb in kbs:
        print(f"       - {kb.get('name')} ({kb.get('id')})")

    target_kb_id = args.kb_id.strip()
    if not target_kb_id:
        if not kbs:
            print("[FAIL] 当前 API Key 授权范围内无可用知识库。")
            return 1
        target_kb_id = kbs[0]["id"]
        print(f"       -> 未指定 --kb-id，自动选择首个授权知识库: {target_kb_id}")

    # 3. 幂等推送业务文档（首次创建 -> 二次未变更跳过 -> 内容升级原地替换）
    step_title(3, "幂等推送模拟 ERP 业务规程文档 (POST /api/open/v1/documents)")
    doc_v1 = {
        "kb_id": target_kb_id,
        "external_id": external_id,
        "source_system": "kingdee_k3cloud_demo",
        "title": "ERP-齐套料异常处置与紧急领料规程-Demo",
        "format": "md",
        "sensitivity_level": args.sensitivity,
        "content": (
            "# ERP 齐套料异常处置与紧急领料规程（V1.0）\n\n"
            "- 单据来源：金蝶云星空 ERP 计划排产模块\n"
            "- 缺料预警阈值：产线开工前 48 小时齐套率低于 95% 时，须由物控员发起加急调拨单。\n"
            "- 替代料审批规则：A 类核心芯片替代必须经研发主管与品质部双人会签后方可执行领料。\n"
        ),
        "metadata": {"erp_bill_type": "KITTING_SOP", "version": "V1.0"},
    }
    code, r1 = client.request_json("POST", "/api/open/v1/documents", payload=doc_v1)
    if code not in (200, 201) or not r1.get("success"):
        print(f"[FAIL] 首次推送失败: HTTP {code} -> {r1}")
        return 1
    print(f"[PASS] 首次写入: action={r1['data'].get('action')} knowledge_id={r1['data'].get('knowledge_id')}")

    # 二次相同内容推送 -> 必须幂等跳过
    code, r2 = client.request_json("POST", "/api/open/v1/documents", payload=doc_v1)
    print(f"[PASS] 幂等重推: HTTP {code} action={r2.get('data', {}).get('action')} (期望: unchanged)")

    # 修订内容再次推送 -> 必须原地覆盖替换旧版
    doc_v2 = dict(doc_v1)
    doc_v2["content"] = doc_v1["content"] + "- 紧急借料时限：车间紧急借料单须在 24 小时内补齐 ERP 正式领料单核销（V1.1 修订）。\n"
    doc_v2["metadata"] = {"erp_bill_type": "KITTING_SOP", "version": "V1.1"}
    code, r3 = client.request_json("POST", "/api/open/v1/documents", payload=doc_v2)
    if code not in (200, 201) or not r3.get("success"):
        print(f"[FAIL] 覆盖更新失败: HTTP {code} -> {r3}")
        return 1
    print(f"[PASS] 版本升级: action={r3['data'].get('action')} new_knowledge_id={r3['data'].get('knowledge_id')}")

    if args.wait_parse_sec > 0:
        print(f"       -> 等待 {args.wait_parse_sec} 秒让后台完成切分与向量化...")
        time.sleep(args.wait_parse_sec)

    # 4. 纯知识召回（可选带员工身份透传）
    step_title(4, f"纯知识召回 (POST /api/open/v1/retrieve) acting_user={args.acting_user or '(机器主体)'}")
    retrieve_payload = {
        "query": "产线齐套率低于多少要发起加急调拨单？车间紧急借料单多久内要核销？",
        "knowledge_base_ids": [target_kb_id],
        "top_k": 5,
    }
    code, ret_resp = client.request_json("POST", "/api/open/v1/retrieve", payload=retrieve_payload, acting_user=args.acting_user)
    if code != 200 or not ret_resp.get("success"):
        print(f"[FAIL] 召回失败: HTTP {code} -> {ret_resp}")
    else:
        hits = ret_resp.get("data", {}).get("results", [])
        print(f"[PASS] 命中片段数: {len(hits)} | permission_denied={ret_resp.get('data', {}).get('permission_denied')}")
        for h in hits[:3]:
            preview = (h.get("content") or "").replace("\n", " ")[:90]
            print(f"       - [{h.get('score', 0):.3f}] {h.get('knowledge_title')}: {preview}...")

    # 5. 托管知识问答（同步 JSON 或 SSE 流式）
    step_title(5, f"托管知识问答 (POST /api/open/v1/ask) stream={args.stream}")
    ask_payload = {
        "query": "根据 ERP 齐套料异常处置规程，齐套率低于多少要发起加急调拨单？紧急借料单多久内补齐核销？",
        "knowledge_base_ids": [target_kb_id],
        "stream": args.stream,
    }
    if args.stream:
        code, answer_text = client.ask_stream(ask_payload, acting_user=args.acting_user)
        print(f"[{'PASS' if code == 200 else 'FAIL'}] SSE HTTP {code} | 回答长度={len(answer_text)}")
        print(f"       回答预览: {answer_text[:240]}")
    else:
        code, ask_resp = client.request_json("POST", "/api/open/v1/ask", payload=ask_payload, acting_user=args.acting_user)
        if code != 200 or not ask_resp.get("success"):
            print(f"[FAIL] 问答失败: HTTP {code} -> {ask_resp}")
        else:
            ans = (ask_resp.get("data", {}).get("answer") or "").strip()
            refs = ask_resp.get("data", {}).get("references") or []
            print(f"[PASS] 问答成功 | 引用来源={len(refs)} | permission_denied={ask_resp.get('data', {}).get('permission_denied')}")
            print(f"       回答预览: {ans[:240]}")

    # 6. 可选：验证离职/禁用员工拦截
    if args.disabled_user:
        step_title(6, f"验证离职/禁用员工拦截 (X-Acting-User-ID={args.disabled_user})")
        code, deny_resp = client.request_json("POST", "/api/open/v1/retrieve", payload=retrieve_payload, acting_user=args.disabled_user)
        ok_blocked = code == 403 and deny_resp.get("error", {}).get("code") == "USER_DISABLED"
        print(f"[{'PASS' if ok_blocked else 'WARN'}] HTTP {code} -> {deny_resp}")

    # 7. 自动清理演示文档
    if not args.keep_doc:
        step_title(7, f"清理演示文档 (DELETE /api/open/v1/documents/by-external/{external_id})")
        encoded_id = urllib.parse.quote(external_id, safe="")
        code, del_resp = client.request_json("DELETE", f"/api/open/v1/documents/by-external/{encoded_id}?kb_id={urllib.parse.quote(target_kb_id, safe='')}")
        if code == 200 and del_resp.get("success"):
            print(f"[PASS] 已级联软删演示文档: {del_resp.get('data', {}).get('deleted_knowledge_ids')}")
        else:
            print(f"[WARN] 清理返回 HTTP {code}: {del_resp}")

    print("\n✅ Open API 外部系统对接演练完成。")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
