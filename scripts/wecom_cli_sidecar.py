#!/usr/bin/env python3
"""Containerized WeCom CLI Sidecar HTTP Service.

Replaces fragile Windows host-side bash/Python bridges with a clean,
Bearer-authenticated Docker Sidecar wrapping the official `@wecom/cli` binary.

Endpoints:
  GET  /health           Service & CLI readiness probe
  POST /capture          Fetch group chat text + voice (transcribed via intranet ASR)
  POST /meetings/fetch   Fetch WeCom meeting minutes & transcripts as Markdown documents
  POST /wedrive/fetch    Fetch supported WeDrive files (bounded size, isolated temp dir)
  POST /notify/send      Push Markdown notification cards via `wecom-cli message aibot send`
"""
import base64
import datetime as dt
import hmac
import json
import os
import shutil
import subprocess
import tempfile
import urllib.request
import uuid
from pathlib import Path
from typing import Any, Dict, List, Optional

from fastapi import Depends, FastAPI, Header, HTTPException
from pydantic import BaseModel

HOST = os.getenv("WECOM_SIDECAR_HOST", "0.0.0.0")
PORT = int(os.getenv("WECOM_SIDECAR_PORT", "8766"))
WECOM_CLI_BIN = os.getenv("WECOM_CLI_BIN") or shutil.which("wecom-cli") or "wecom-cli"

SIDECAR_TOKEN = (
    os.getenv("WECOM_SIDECAR_TOKEN")
    or os.getenv("WEKNORA_WECOM_SIDECAR_TOKEN")
    or os.getenv("WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN")
    or ""
).strip()
ALLOW_INSECURE = os.getenv("WECOM_SIDECAR_ALLOW_INSECURE", "").strip().lower() in ("1", "true", "yes")

ASR_URL = os.getenv("ASR_URL", "http://asr:9000/v1/audio/transcriptions").strip()
ASR_AUTH_TOKEN = os.getenv("ASR_AUTH_TOKEN", "").strip()
ASR_LANGUAGE = os.getenv("ASR_LANGUAGE", "zh").strip() or "zh"

MAX_WEDRIVE_FILE_BYTES = max(1, int(os.getenv("WECOM_WEDRIVE_MAX_FILE_MB", "32"))) * 1024 * 1024
SUPPORTED_EXTENSIONS = {".md", ".txt", ".pdf", ".docx", ".doc", ".xlsx", ".xlsm", ".csv", ".pptx", ".html", ".htm"}

ALLOWED_CHAT_IDS = {
    x.strip() for x in os.getenv("WECOM_SIDECAR_ALLOWED_CHAT_IDS", "").split(",") if x.strip()
}

app = FastAPI(title="WeCom CLI Containerized Sidecar")


def verify_bearer(authorization: Optional[str] = Header(default=None)):
    """Fail-closed Bearer Token verification."""
    if not SIDECAR_TOKEN:
        if ALLOW_INSECURE:
            return
        raise HTTPException(status_code=503, detail="sidecar_token_not_configured")
    if not authorization or not authorization.startswith("Bearer "):
        raise HTTPException(status_code=401, detail="missing_bearer_token")
    supplied = authorization[len("Bearer "):].strip()
    if not hmac.compare_digest(supplied, SIDECAR_TOKEN):
        raise HTTPException(status_code=403, detail="invalid_bearer_token")


def run_wecom_cli(args: List[str], timeout: int = 120) -> Dict[str, Any]:
    """Execute official `wecom-cli` directly without shell interpolation."""
    cmd = [WECOM_CLI_BIN] + [str(a) for a in args]
    proc = subprocess.run(
        cmd,
        capture_output=True,
        text=True,
        encoding="utf-8",
        timeout=timeout,
        check=False,
    )
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout or "").strip()[-600:]
        raise RuntimeError(f"wecom-cli exit {proc.returncode}: {detail}")
    stdout = (proc.stdout or "").strip()
    if not stdout:
        return {}
    return json.loads(stdout)


def transcribe_audio_file(path: Path) -> str:
    """Send voice audio to intranet containerized Whisper ASR."""
    if not ASR_URL:
        return ""
    boundary = "----wecomsidecar" + uuid.uuid4().hex
    file_bytes = path.read_bytes()
    name = path.name or "voice.amr"
    parts = [
        (
            f"--{boundary}\r\n"
            f'Content-Disposition: form-data; name="file"; filename="{name}"\r\n'
            f"Content-Type: application/octet-stream\r\n\r\n"
        ).encode("utf-8"),
        file_bytes,
        b"\r\n",
        f'--{boundary}\r\nContent-Disposition: form-data; name="model"\r\n\r\nwhisper-small\r\n'.encode("utf-8"),
        f'--{boundary}\r\nContent-Disposition: form-data; name="language"\r\n\r\n{ASR_LANGUAGE}\r\n'.encode("utf-8"),
        f"--{boundary}--\r\n".encode("utf-8"),
    ]
    headers = {"Content-Type": f"multipart/form-data; boundary={boundary}"}
    if ASR_AUTH_TOKEN:
        headers["Authorization"] = f"Bearer {ASR_AUTH_TOKEN}"
    req = urllib.request.Request(ASR_URL, data=b"".join(parts), headers=headers, method="POST")
    with urllib.request.urlopen(req, timeout=180) as resp:
        data = json.loads(resp.read().decode("utf-8"))
        return str(data.get("text", "")).strip()


def extract_text_from_msg(msg: Dict[str, Any]) -> str:
    msg_type = msg.get("msg_type", "")
    if msg_type == "text":
        return str((msg.get("text") or {}).get("content", "")).strip()
    if msg_type == "mixed":
        chunks = []
        for item in (msg.get("mixed") or {}).get("items", []):
            if item.get("msg_type") == "text":
                t = str((item.get("text") or {}).get("content", "")).strip()
                if t:
                    chunks.append(t)
        return " ".join(chunks)
    return ""


class CaptureRequest(BaseModel):
    chat_id: str
    hours: int = 24


class MeetingsFetchRequest(BaseModel):
    hours: int = 72


class WeDriveFetchRequest(BaseModel):
    space_id: str = ""
    folder_id: str = ""
    max_files: int = 50


class NotifySendRequest(BaseModel):
    chat_id: str
    content: str
    msg_type: str = "markdown"


@app.get("/health")
def health():
    cli_path = shutil.which(WECOM_CLI_BIN) or (WECOM_CLI_BIN if Path(WECOM_CLI_BIN).exists() else "")
    return {
        "status": "ok",
        "wecom_cli_available": bool(cli_path),
        "auth_configured": bool(SIDECAR_TOKEN),
        "asr_url": ASR_URL,
    }


@app.post("/capture", dependencies=[Depends(verify_bearer)])
def capture_chat(req: CaptureRequest):
    """Fetch structured text + ASR-transcribed voice candidates for chatcapture.BridgeProvider."""
    chat_id = req.chat_id.strip()
    if not chat_id:
        return {"ok": False, "error": "missing_chat_id"}
    if ALLOWED_CHAT_IDS and chat_id not in ALLOWED_CHAT_IDS:
        return {"ok": False, "error": "group_not_allowed"}

    hours = max(1, min(int(req.hours or 24), 168))
    now = dt.datetime.now()
    begin_s = (now - dt.timedelta(hours=hours)).strftime("%Y-%m-%d %H:%M:%S")
    end_s = now.strftime("%Y-%m-%d %H:%M:%S")

    try:
        data = run_wecom_cli([
            "chat", "messages", "list",
            "--chat-id", chat_id,
            "--begin-time", begin_s,
            "--end-time", end_s,
            "--page-count", "50",
        ])
    except Exception as exc:
        return {"ok": False, "error": "cli_fetch_failed", "detail": str(exc)}

    messages = data.get("messages") or []
    candidates = []
    with tempfile.TemporaryDirectory(prefix="wecom-cap-") as tmp:
        workdir = Path(tmp)
        for idx, msg in enumerate(messages, start=1):
            text = extract_text_from_msg(msg)
            voice_obj = msg.get("voice") or {}
            asr_text = ""
            is_voice = bool(voice_obj.get("media_id")) or msg.get("msg_type") == "voice"
            if voice_obj.get("media_id"):
                try:
                    sub = workdir / f"v-{idx}"
                    sub.mkdir(parents=True, exist_ok=True)
                    resp_file = sub / "resp.json"
                    run_wecom_cli([
                        "message", "files", "get",
                        "--media-id", voice_obj["media_id"],
                        "--output-dir", str(sub),
                        "-o", str(resp_file),
                    ])
                    meta = json.loads(resp_file.read_text(encoding="utf-8"))
                    fp = str((meta.get("media_item") or {}).get("file_path", "")).replace("\\\\?\\", "")
                    if fp and Path(fp).is_file():
                        asr_text = transcribe_audio_file(Path(fp))
                except Exception:
                    asr_text = ""

            candidates.append({
                "msgid": str(msg.get("msgid") or f"{chat_id}-{msg.get('send_time', '')}-{idx}"),
                "group_id": chat_id,
                "sender": str(msg.get("user_name") or msg.get("sender") or ""),
                "send_time": str(msg.get("send_time") or ""),
                "message_type": "voice" if is_voice else "text",
                "text": text[:2000],
                "asr_text": asr_text[:2000],
            })
    return {"ok": True, "window": f"{begin_s} ~ {end_s}", "messages": candidates}


@app.post("/meetings/fetch", dependencies=[Depends(verify_bearer)])
def fetch_meetings(req: MeetingsFetchRequest):
    """Fetch recent WeCom meetings, minutes & transcripts as Markdown documents."""
    hours = max(1, min(int(req.hours or 72), 720))
    now = dt.datetime.now()
    begin_s = (now - dt.timedelta(hours=hours)).strftime("%Y-%m-%d %H:%M:%S")
    end_s = now.strftime("%Y-%m-%d %H:%M:%S")

    try:
        listing = run_wecom_cli([
            "meeting", "list",
            "--begin-time", begin_s,
            "--end-time", end_s,
        ])
    except Exception as exc:
        return {"ok": False, "error": "meeting_list_failed", "detail": str(exc)}

    meetings = listing.get("meetings") or listing.get("meeting_list") or []
    documents = []
    for mtg in meetings:
        meeting_id = str(mtg.get("meeting_id") or mtg.get("id") or "").strip()
        if not meeting_id:
            continue
        title = str(mtg.get("title") or mtg.get("topic") or f"会议-{meeting_id}").strip()
        minutes_text = ""
        transcript_text = ""
        try:
            detail = run_wecom_cli(["meeting", "get", "--meeting-id", meeting_id])
            minutes_text = str(detail.get("summary") or detail.get("minutes") or "").strip()
            transcript_text = str(detail.get("transcript") or detail.get("record_text") or "").strip()
        except Exception:
            minutes_text = str(mtg.get("summary") or "").strip()

        if not minutes_text and not transcript_text:
            continue

        lines = [
            f"# {title}",
            "",
            f"- 会议 ID：{meeting_id}",
            f"- 时间：{mtg.get('start_time', '')} ~ {mtg.get('end_time', '')}",
            f"- 主持人：{mtg.get('host_name') or mtg.get('creator') or '未记录'}",
            "",
        ]
        if minutes_text:
            lines.extend(["## 会议纪要", "", minutes_text, ""])
        if transcript_text:
            lines.extend(["## 语音转写原文", "", transcript_text, ""])

        documents.append({
            "external_id": meeting_id,
            "source_type": "meeting",
            "title": title,
            "file_name": f"{title}.md",
            "text": "\n".join(lines),
            "updated_at": str(mtg.get("end_time") or mtg.get("start_time") or ""),
            "metadata": {
                "meeting_id": meeting_id,
                "source_system": "wecom_meeting",
            },
        })
    return {"ok": True, "documents": documents}


@app.post("/wedrive/fetch", dependencies=[Depends(verify_bearer)])
def fetch_wedrive(req: WeDriveFetchRequest):
    """Fetch supported files from a WeCom WeDrive space/folder."""
    max_files = max(1, min(int(req.max_files or 50), 100))
    cli_args = ["wedrive", "files", "list"]
    if req.space_id.strip():
        cli_args.extend(["--space-id", req.space_id.strip()])
    if req.folder_id.strip():
        cli_args.extend(["--father-id", req.folder_id.strip()])

    try:
        listing = run_wecom_cli(cli_args)
    except Exception as exc:
        return {"ok": False, "error": "wedrive_list_failed", "detail": str(exc)}

    files = listing.get("files") or listing.get("file_list") or []
    documents = []
    with tempfile.TemporaryDirectory(prefix="wecom-wd-") as tmp:
        workdir = Path(tmp)
        for item in files[:max_files]:
            file_id = str(item.get("fileid") or item.get("file_id") or item.get("id") or "").strip()
            file_name = str(item.get("file_name") or item.get("name") or "").strip()
            if not file_id or not file_name:
                continue
            ext = Path(file_name).suffix.lower()
            if ext not in SUPPORTED_EXTENSIONS:
                continue
            try:
                sub = workdir / file_id
                sub.mkdir(parents=True, exist_ok=True)
                out_file = sub / file_name
                run_wecom_cli([
                    "wedrive", "files", "download",
                    "--file-id", file_id,
                    "--output", str(out_file),
                ])
                if not out_file.is_file():
                    continue
                size = out_file.stat().st_size
                if size == 0 or size > MAX_WEDRIVE_FILE_BYTES:
                    continue
                raw = out_file.read_bytes()
                documents.append({
                    "external_id": file_id,
                    "source_type": "wedrive",
                    "title": Path(file_name).stem,
                    "file_name": file_name,
                    "content_base64": base64.b64encode(raw).decode("ascii"),
                    "updated_at": str(item.get("mtime") or item.get("updated_at") or ""),
                    "metadata": {
                        "wedrive_file_id": file_id,
                        "space_id": req.space_id.strip(),
                        "folder_id": req.folder_id.strip(),
                        "source_system": "wecom_wedrive",
                    },
                })
            except Exception:
                continue
    return {"ok": True, "documents": documents}


@app.post("/notify/send", dependencies=[Depends(verify_bearer)])
def send_notification(req: NotifySendRequest):
    """Push active Markdown/text notification via WeCom intelligent bot CLI."""
    chat_id = req.chat_id.strip()
    content = req.content.strip()
    if not chat_id or not content:
        return {"ok": False, "error": "chat_id and content are required"}

    # WeCom markdown limit safety cap (~4096 bytes for standard cards, 20KB for aibot)
    encoded = content.encode("utf-8")
    if len(encoded) > 18000:
        content = content[:5500] + "\n\n（内容过长已截断，请登录企业知识中台查看详情）"

    msg_type = "text" if req.msg_type == "text" else "markdown"
    payload: Dict[str, Any] = {
        "chat_id": chat_id,
        "msg_type": msg_type,
        msg_type: {"content": content},
    }
    try:
        res = run_wecom_cli(["message", "aibot", "send", "--json", json.dumps(payload, ensure_ascii=False)], timeout=30)
        if res and res.get("success") is False:
            return {"ok": False, "error": str(res.get("error") or "send_failed")}
        return {"ok": True, "result": res}
    except Exception as exc:
        return {"ok": False, "error": "notify_send_failed", "detail": str(exc)}


if __name__ == "__main__":
    import uvicorn

    if not SIDECAR_TOKEN and not ALLOW_INSECURE:
        print(
            "[wecom-sidecar] WARNING: WECOM_SIDECAR_TOKEN is not set; protected endpoints will return 503.",
            flush=True,
        )
    uvicorn.run(app, host=HOST, port=PORT, log_level="info")
