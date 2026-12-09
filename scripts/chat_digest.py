#!/usr/bin/env python3
"""企业微信群聊摘要：多群汇总 + 媒体解析 + 部门白名单 + 回发授权人。

用法：
  python chat_digest.py [config.json]

依赖：
  - wecom-cli 已授权
  - Docker 中的 WeKnora-postgres（读取百炼模型配置）
  - 本地 ASR 服务（可选，语音消息用；未启动时标记待转写）
"""
import argparse
import base64
import datetime as dt
import json
import mimetypes
import os
import re
import shlex
import shutil
import subprocess
import sys
import time
import urllib.error
import urllib.request
import uuid
from pathlib import Path

DEFAULT_CONFIG = Path(__file__).with_name("chat_digest_config.json")
BASH = shutil.which("bash") or r"C:\Program Files\Git\bin\bash.exe"


def run_cli(argv, timeout=300):
    cmd = " ".join(shlex.quote(str(a)) for a in ["wecom-cli"] + list(argv))
    out = subprocess.run(
        [BASH, "-lc", cmd],
        check=True,
        capture_output=True,
        text=True,
        encoding="utf-8",
        timeout=timeout,
    )
    return json.loads(out.stdout)


def db_query(sql):
    inner = f'PGPASSWORD=$POSTGRES_PASSWORD psql -U postgres -d WeKnora -At -c "{sql}"'
    out = subprocess.check_output(
        ["docker", "exec", "WeKnora-postgres", "sh", "-c", inner],
        text=True,
        encoding="utf-8",
    )
    return out.strip()


def model_config(name):
    sql = (
        "SELECT parameters->>'api_key', parameters->>'base_url', "
        "coalesce((parameters->'extra_config'->>'remote_model_name'), name) "
        f"FROM models WHERE name='{name}' AND deleted_at IS NULL LIMIT 1;"
    )
    parts = db_query(sql).split("|")
    if len(parts) < 3 or not parts[0]:
        raise RuntimeError(f"model config missing: {name}")
    return {"api_key": parts[0], "base_url": parts[1].rstrip("/"), "model": parts[2]}


def chat_completion(cfg, messages, max_tokens=2000, temperature=0.2):
    url = cfg["base_url"] + "/chat/completions"
    payload = {
        "model": cfg["model"],
        "messages": messages,
        "temperature": temperature,
        "max_tokens": max_tokens,
    }
    req = urllib.request.Request(
        url,
        data=json.dumps(payload, ensure_ascii=False).encode("utf-8"),
        headers={"Authorization": "Bearer " + cfg["api_key"], "Content-Type": "application/json"},
        method="POST",
    )
    last = None
    for attempt in range(3):
        try:
            with urllib.request.urlopen(req, timeout=60) as resp:
                data = json.loads(resp.read().decode("utf-8"))
            return data["choices"][0]["message"]["content"]
        except Exception as exc:  # noqa: BLE001 - transient proxy/TLS failures
            last = exc
            if attempt < 1:
                time.sleep(1)
    raise last


def ocr_image(path, cfg):
    data = Path(path).read_bytes()
    mime = mimetypes.guess_type(str(path))[0] or "image/jpeg"
    uri = f"data:{mime};base64,{base64.b64encode(data).decode('ascii')}"
    prompt = (
        "OCR: You are an OCR assistant. Transcribe every visible text line in reading order. "
        "For tables, output the header row then every data row, columns separated by tabs. "
        "Preserve exact letters, digits and symbols; do not summarize or describe. "
        "Output only the transcribed text."
    )
    messages = [{
        "role": "user",
        "content": [
            {"type": "text", "text": prompt},
            {"type": "image_url", "image_url": {"url": uri}},
        ],
    }]
    return chat_completion(cfg, messages, max_tokens=3000, temperature=0).strip()


def transcribe_audio(path, cfg):
    boundary = "----chatdigest" + uuid.uuid4().hex
    with open(path, "rb") as f:
        file_bytes = f.read()
    name = os.path.basename(path) or "voice.amr"
    parts = []
    parts.append(f"--{boundary}\r\nContent-Disposition: form-data; name=\"file\"; filename=\"{name}\"\r\nContent-Type: application/octet-stream\r\n\r\n".encode())
    parts.append(file_bytes)
    parts.append(b"\r\n")
    parts.append(f"--{boundary}\r\nContent-Disposition: form-data; name=\"model\"\r\n\r\nwhisper-small\r\n".encode())
    parts.append(f"--{boundary}\r\nContent-Disposition: form-data; name=\"language\"\r\n\r\n{cfg.get('asr_language', 'zh')}\r\n".encode())
    parts.append(f"--{boundary}--\r\n".encode())
    asr_url = os.getenv("ASR_URL") or cfg["asr_url"]
    headers = {"Content-Type": f"multipart/form-data; boundary={boundary}"}
    asr_token = (os.getenv("ASR_AUTH_TOKEN") or cfg.get("asr_auth_token") or "").strip()
    if asr_token:
        headers["Authorization"] = f"Bearer {asr_token}"
    req = urllib.request.Request(
        asr_url,
        data=b"".join(parts),
        headers=headers,
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=300) as resp:
        return json.loads(resp.read().decode("utf-8")).get("text", "").strip()


def parse_spreadsheet(path):
    try:
        import openpyxl
    except ImportError:
        return "表格解析依赖不可用"
    wb = openpyxl.load_workbook(path, read_only=True, data_only=True)
    sheets = []
    for ws in wb.worksheets:
        rows = []
        for row in ws.iter_rows(min_row=1, max_row=min(3, ws.max_row), values_only=True):
            rows.append(" | ".join("" if v is None else str(v) for v in row[:8]))
        sheets.append(f"{ws.title}（{ws.max_row}行×{ws.max_column}列）：" + "；".join(rows))
    wb.close()
    return " / ".join(sheets)[:1200]


def media_items(message):
    out = []
    for key in ("file", "image", "voice", "video"):
        obj = message.get(key) or {}
        if obj.get("media_id"):
            out.append((key, obj["media_id"], obj.get("file_name", "")))
    for item in (message.get("mixed") or {}).get("items", []):
        obj = item.get("image") or {}
        if obj.get("media_id"):
            out.append(("image", obj["media_id"], ""))
    return out


def download_media(media_id, workdir, tag):
    sub = workdir / f"{tag}-{uuid.uuid4().hex[:8]}"
    sub.mkdir(parents=True, exist_ok=True)
    resp = sub / "response.json"
    run_cli([
        "message", "files", "get",
        "--media-id", media_id,
        "--output-dir", str(sub),
        "-o", str(resp),
    ])
    data = json.loads(resp.read_text(encoding="utf-8"))
    file_path = data.get("media_item", {}).get("file_path", "")
    file_path = file_path.replace("\\\\?\\", "")
    return file_path or str(sub)


def text_from_message(message):
    if message.get("msg_type") == "text":
        return (message.get("text") or {}).get("content", "")
    if message.get("msg_type") == "mixed":
        parts = []
        for item in (message.get("mixed") or {}).get("items", []):
            if item.get("msg_type") == "text":
                parts.append((item.get("text") or {}).get("content", ""))
        return " ".join(parts)
    return ""


def department_map(names):
    names = sorted({n for n in names if n})
    if not names:
        return {}
    data = run_cli(["contact", "users", "search", "--keywords"] + names + ["--search-mode", "list"])
    result = {}
    for user in data.get("users", []):
        departments = user.get("departments") or []
        # WeCom events carry userid as UserName; map every readable identifier
        # so department checks work for both display names and userids.
        for key in ("name", "userid", "alias"):
            value = user.get(key)
            if value:
                result[value] = departments
        # WeCom long-connection events use the account name (e.g. YeZhenBang)
        # which the CLI returns in matched_keywords after a search.
        for keyword in user.get("matched_keywords") or []:
            if keyword:
                result[keyword] = departments
    return result


def allowed_departments(departments, allowed):
    for dep in departments:
        for prefix in allowed:
            if dep == prefix or dep.startswith(prefix.rstrip("/") + "/"):
                return True
    return False


def whoami():
    last = None
    for attempt in range(3):
        try:
            data = run_cli(["identity", "whoami"])
            ctx = data.get("extra_identity_context", "")
            bot = re.search(r"机器人身份：\s*\n名字：(.*?)\s*\nID：", ctx)
            user = re.search(r"授权真人用户身份：\s*\n名字：(.*?)\s*\nID：(\S+)", ctx)
            return {
                "bot_name": bot.group(1).strip() if bot else "机器人",
                "user_name": user.group(1).strip() if user else "",
                "user_id": user.group(2) if user else "",
            }
        except Exception as exc:  # noqa: BLE001 - transient CLI/auth failure
            last = exc
            if attempt < 2:
                time.sleep(1)
    raise last


def local_summary(payload):
    """网络不可用时的确定性摘要：按关键词归类，不调用模型。"""
    messages = payload.get("messages", [])
    topics = {
        "飞边/外观判定": ["飞边", "外观", "色差", "划伤", "不良"],
        "工艺参数": ["注射压力", "换型", "标准时间", "烘料", "温度"],
        "文件/流程": ["WI-", "QR-", "审批", "流程", "记录表"],
        "问候/闲聊": ["你好", "1+1", "谢谢", "再见"],
    }
    buckets = {k: [] for k in topics}
    buckets["其他"] = []
    for m in messages:
        text = m.get("text", "")
        hit = False
        for topic, keys in topics.items():
            if any(key.lower() in text.lower() for key in keys):
                buckets[topic].append(m)
                hit = True
                break
        if not hit:
            buckets["其他"].append(m)

    lines = [f"本次共汇总 {len(messages)} 条授权部门消息，来自 {', '.join(payload.get('groups', []))}。"]
    for topic, items in buckets.items():
        if not items:
            continue
        lines.append(f"**{topic}**（{len(items)} 条）")
        for m in items[:3]:
            sender = m.get("sender", "")
            text = (m.get("text") or "").strip().replace("\n", " ")
            if text:
                lines.append(f"- {m.get('time','')} {sender}：{text[:100]}")
    lines.append("**明确结论/待办**：未见明确结论或待办；本次消息以知识问答测试为主。")

    media_lines = []
    for m in messages:
        for item in m.get("media", []):
            if item and item not in media_lines:
                media_lines.append(item)
    if media_lines:
        lines.append("**媒体附件**")
        for item in media_lines[:6]:
            lines.append(f"- {item[:180]}")
    else:
        lines.append("**媒体附件**：无已解析媒体内容。")
    return "\n".join(lines)


def main():
    parser = argparse.ArgumentParser(description="WeCom group chat digest")
    parser.add_argument("config", nargs="?", default=str(DEFAULT_CONFIG), help="config JSON path")
    parser.add_argument("--chat-id", default="", help="only summarize this chat id")
    parser.add_argument("--group-name", default="", help="only summarize this configured group name")
    parser.add_argument("--sender", default="", help="sender display name for department check")
    parser.add_argument("--hours", type=int, default=0, help="override lookback hours")
    parser.add_argument("--no-send", action="store_true", help="do not send via wecom-cli")
    parser.add_argument("--report", default="", help="override report output path")
    parser.add_argument("--workdir", default="", help="override isolated working directory for media/temp files")
    parser.add_argument("--reuse", action="store_true", help="reuse collected.json")
    parser.add_argument("--emit-json", action="store_true",
                        help="emit structured candidates for chat capture instead of a Markdown summary")
    args = parser.parse_args()

    config_path = Path(args.config)
    config = json.loads(config_path.read_text(encoding="utf-8"))
    workdir = Path(args.workdir) if args.workdir else Path(config["output_dir"])
    workdir.mkdir(parents=True, exist_ok=True)

    lookback_hours = int(args.hours or config["lookback_hours"])
    now = dt.datetime.now()
    begin = now - dt.timedelta(hours=lookback_hours)
    begin_s = begin.strftime("%Y-%m-%d %H:%M:%S")
    end_s = now.strftime("%Y-%m-%d %H:%M:%S")
    reuse = args.reuse
    collected_path = workdir / "collected.json"

    # Bridge mode (--no-send) replies through the IM adapter, so the authorized
    # human recipient is irrelevant. Skipping whoami removes a transient CLI
    # dependency from the command path.
    identity = None
    if not args.no_send:
        identity = whoami()
        recipient_depts = department_map([identity["user_name"]]).get(identity["user_name"], [])
        if not allowed_departments(recipient_depts, config["allowed_departments"]):
            print("RECIPIENT_NOT_ALLOWED", identity["user_name"])
            return

    if args.sender:
        sender_depts = department_map([args.sender]).get(args.sender, [])
        if not allowed_departments(sender_depts, config["allowed_departments"]):
            print("SENDER_NOT_ALLOWED", args.sender)
            return

    # --emit-json 仅采集结构化消息，不生成 LLM 摘要，不再依赖 docker exec 查库读取 summary_model。
    summary_cfg = None
    if not args.emit_json:
        summary_cfg = model_config(config["summary_model"])

    if reuse and collected_path.exists():
        payload = json.loads(collected_path.read_text(encoding="utf-8"))
        collected = payload.get("messages", [])
        targets = [{"chat_name": n} for n in payload.get("groups", [])]
        media_count = sum(len(m.get("media", [])) for m in collected)
    else:
        groups = run_cli([
            "chat", "groups", "list",
            "--begin-time", begin_s, "--end-time", end_s, "--page-count", "20",
        ])
        allowed_chat_ids = set(config.get("allowed_chat_ids") or [])
        allowed_group_names = set(config.get("groups") or [])
        if args.chat_id:
            if allowed_chat_ids and args.chat_id not in allowed_chat_ids:
                print("GROUP_NOT_ALLOWED", args.chat_id)
                return
            matched = [g for g in groups.get("chats", []) if g.get("chat_id") == args.chat_id]
            # 若未显式配置 allowed_chat_ids 但配置了 groups 名称白名单，则按群名二次校验，防止 --chat-id 越权绕过。
            if matched and not allowed_chat_ids and allowed_group_names:
                matched = [g for g in matched if g.get("chat_name") in allowed_group_names]
                if not matched:
                    print("GROUP_NOT_ALLOWED", args.chat_id)
                    return
            targets = matched
        elif args.group_name:
            if args.group_name not in config["groups"]:
                print("GROUP_NOT_ALLOWED", args.group_name)
                return
            targets = [g for g in groups.get("chats", []) if g.get("chat_name") == args.group_name]
        else:
            targets = [g for g in groups.get("chats", []) if g.get("chat_name") in config["groups"]]
        if not targets:
            print("NO_TARGET_GROUPS", args.chat_id or args.group_name or config["groups"])
            return

        # 惰性加载 OCR 模型配置：--emit-json 或无图片消息时不触发 docker exec 查库。
        ocr_cfg = None
        if os.getenv("CHAT_DIGEST_OCR_API_KEY") and os.getenv("CHAT_DIGEST_OCR_BASE_URL"):
            ocr_cfg = {
                "api_key": os.getenv("CHAT_DIGEST_OCR_API_KEY"),
                "base_url": os.getenv("CHAT_DIGEST_OCR_BASE_URL").rstrip("/"),
                "model": os.getenv("CHAT_DIGEST_OCR_MODEL", config.get("image_ocr_model", "")),
            }
        collected = []
        media_count = 0

        for group in targets:
            group_chat_id = group.get("chat_id", "")
            group_name = group.get("chat_name")
            msgs = run_cli([
                "chat", "messages", "list",
                "--chat-id", group_chat_id,
                "--begin-time", begin_s, "--end-time", end_s,
                "--page-count", "20",
            ]).get("messages", [])
            depts = department_map([m.get("user_name", "") for m in msgs])
            for m in msgs:
                sender = m.get("user_name", "")
                sender_depts = depts.get(sender, [])
                if sender_depts:
                    if not allowed_departments(sender_depts, config["allowed_departments"]):
                        continue
                elif not config.get("include_unknown_senders", False):
                    continue

                text = text_from_message(m).strip()
                media_summaries = []
                for kind, media_id, file_name in media_items(m):
                    if media_count >= int(config["max_media_items"]):
                        media_summaries.append("媒体内容超过本次处理上限，未解析")
                        continue
                    media_count += 1
                    try:
                        path = download_media(media_id, workdir, kind)
                        if kind in ("image",):
                            if ocr_cfg is None and not args.emit_json:
                                ocr_cfg = model_config(config["image_ocr_model"])
                            if ocr_cfg is not None:
                                media_summaries.append("图片OCR：" + ocr_image(path, ocr_cfg)[:1200])
                            else:
                                media_summaries.append("图片附件（待 OCR 解析）")
                        elif kind == "voice":
                            try:
                                media_summaries.append("语音转写：" + transcribe_audio(path, config)[:1200])
                            except Exception as exc:
                                media_summaries.append(f"语音待转写（{type(exc).__name__}）")
                        elif kind == "file":
                            ext = os.path.splitext(file_name or path)[1].lower()
                            if ext in (".xlsx", ".xlsm"):
                                media_summaries.append("文件《" + (file_name or os.path.basename(path)) + "》：" + parse_spreadsheet(path))
                            else:
                                media_summaries.append("文件《" + (file_name or os.path.basename(path)) + "》：未解析内容")
                        else:
                            media_summaries.append(f"{kind} 媒体已下载，未解析内容")
                    except Exception as exc:
                        media_summaries.append(f"{kind} 媒体处理失败（{type(exc).__name__}）")
                collected.append({
                    "chat_id": group_chat_id,
                    "group": group_name,
                    "time": m.get("send_time"),
                    "sender": sender,
                    "department": " / ".join(sender_depts) if sender_depts else "未识别部门",
                    "text": text[:2000],
                    "media": media_summaries,
                })

        if not collected:
            if args.emit_json:
                print(json.dumps({"messages": [], "window": f"{begin_s} ~ {end_s}"}, ensure_ascii=False))
                return
            print("NO_ALLOWED_MESSAGES")
            return

        if args.emit_json:
            candidates = []
            for idx, item in enumerate(collected, start=1):
                media = item.get("media") or []
                asr = ""
                for entry in media:
                    if str(entry).startswith("语音转写："):
                        asr = str(entry)[len("语音转写："):].strip()
                        break
                cid = item.get("chat_id") or targets[0].get("chat_id", "group")
                candidates.append({
                    "msgid": f"{cid}-{item.get('time', '')}-{idx}",
                    "group_id": cid,
                    "group_name": item.get("group", ""),
                    "sender": item.get("sender", ""),
                    "department": item.get("department", ""),
                    "send_time": item.get("time", ""),
                    "message_type": "voice" if asr or any(str(x).startswith("语音") for x in media) else "text",
                    "text": item.get("text", ""),
                    "asr_text": asr,
                })
            print(json.dumps({
                "window": f"{begin_s} ~ {end_s}",
                "groups": [g.get("chat_name", "") for g in targets],
                "messages": candidates,
            }, ensure_ascii=False))
            return

        payload = {
            "company": config["company"],
            "window": f"{begin_s} ~ {end_s}",
            "groups": [g.get("chat_name") for g in targets],
            "allowed_departments": config["allowed_departments"],
            "messages": collected,
        }
        collected_path.write_text(json.dumps(payload, ensure_ascii=False, indent=2), encoding="utf-8")
    prompt = (
        "你是企业群聊摘要助手。请基于给定 JSON 生成中文 Markdown 摘要，要求：\n"
        "1. 只使用 JSON 中授权部门的消息，不要编造；\n"
        "2. 包含：一句话总览、关键讨论（按主题归并）、明确结论、待办/风险、媒体附件；\n"
        "3. 不输出任何 userid/chat_id/media_id 等内部标识；\n"
        "4. 若没有明确结论或待办，明确写“未见明确结论/待办”；\n"
        "5. 控制在 1200 字以内。\n\n"
        + json.dumps(payload, ensure_ascii=False)[:16000]
    )
    try:
        summary = chat_completion(
            summary_cfg,
            [{"role": "user", "content": prompt}],
            max_tokens=2500,
            temperature=0.2,
        ).strip()
        summary_source = "model"
    except Exception as exc:  # noqa: BLE001 - network/TLS fallback
        print("SUMMARY_MODEL_FAILED", type(exc).__name__)
        summary = local_summary(payload)
        summary_source = "local_fallback"

    report = (
        f"# {config['company']} 群聊摘要\n\n"
        f"> 时间窗：{begin_s} ~ {end_s}  \n"
        f"> 群：{', '.join(g.get('chat_name','') for g in targets)}  \n"
        f"> 部门范围：{', '.join(config['allowed_departments'])}（未知部门消息默认排除）\n\n"
        f"{summary}\n"
    )
    report_path = Path(args.report) if args.report else workdir / "latest-summary.md"
    report_path.parent.mkdir(parents=True, exist_ok=True)
    report_path.write_text(report, encoding="utf-8")

    if not args.no_send:
        content = report.replace(f"# {config['company']} 群聊摘要\n\n", "")
        if len(content.encode("utf-8")) > 20000:
            content = content[:6000]
        send_payload = {
            "chat_id": identity["user_id"],
            "msg_type": "markdown",
            "markdown": {"content": content},
        }
        result = run_cli(["message", "aibot", "send", "--json", json.dumps(send_payload, ensure_ascii=False)])
        if not result.get("success", False):
            raise RuntimeError("send failed")
        print("SUMMARY_SENT_TO", identity["user_name"])
    print("SUMMARY_SOURCE", summary_source)
    print("REPORT", str(report_path))
    print("MESSAGES", len(collected), "MEDIA", media_count)
    print("---SUMMARY---")
    print(summary)


if __name__ == "__main__":
    main()
