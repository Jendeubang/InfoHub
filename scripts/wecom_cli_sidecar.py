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
import hashlib
import hmac
import json
import mimetypes
import os
import shutil
import subprocess
import tempfile
import urllib.request
import uuid
from pathlib import Path
from typing import Any, Dict, List, Optional
from zoneinfo import ZoneInfo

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


def _local_tz() -> dt.tzinfo:
    tz_name = os.getenv("TZ", "Asia/Shanghai").strip() or "Asia/Shanghai"
    try:
        return ZoneInfo(tz_name)
    except Exception:
        return dt.timezone(dt.timedelta(hours=8))


def _now_local() -> dt.datetime:
    return dt.datetime.now(tz=_local_tz())


def _normalize_send_time_rfc3339(raw: Any) -> str:
    """将企微返回的时间（Unix 秒/毫秒、YYYY-MM-DD HH:MM:SS 或 ISO）统一转为带时区的 RFC3339。"""
    if raw is None or raw == "":
        return ""
    tz = _local_tz()
    try:
        if isinstance(raw, (int, float)) or (isinstance(raw, str) and raw.strip().isdigit()):
            ts = float(raw)
            if ts > 1e12:
                ts /= 1000.0
            if ts > 0:
                return dt.datetime.fromtimestamp(ts, tz=tz).isoformat()
    except Exception:
        pass
    s = str(raw).strip()
    if not s:
        return ""
    for fmt in ("%Y-%m-%d %H:%M:%S", "%Y-%m-%d %H:%M", "%Y/%m/%d %H:%M:%S"):
        try:
            return dt.datetime.strptime(s, fmt).replace(tzinfo=tz).isoformat()
        except ValueError:
            continue
    try:
        parsed = dt.datetime.fromisoformat(s.replace("Z", "+00:00"))
        if parsed.tzinfo is None:
            parsed = parsed.replace(tzinfo=tz)
        return parsed.isoformat()
    except Exception:
        return ""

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
    if msg_type == "file":
        fobj = msg.get("file") or {}
        mid = str(fobj.get("media_id") or "").strip()
        fname = str(fobj.get("file_name") or "未命名文件").strip()
        if mid:
            return f"[文件] {fname} (media_id:{mid})"
        return f"[文件] {fname}"
    if msg_type == "image":
        iobj = msg.get("image") or {}
        mid = str(iobj.get("media_id") or "").strip()
        if mid:
            return f"[图片] (media_id:{mid})"
        return "[图片]"
    if msg_type == "mixed":
        chunks = []
        for item in (msg.get("mixed") or {}).get("items", []):
            it = item.get("msg_type")
            if it == "text":
                t = str((item.get("text") or {}).get("content", "")).strip()
                if t:
                    chunks.append(t)
            elif it == "image":
                mid = str((item.get("image") or {}).get("media_id") or "").strip()
                if mid:
                    chunks.append(f"[图片] (media_id:{mid})")
            elif it == "file":
                fobj = item.get("file") or {}
                mid = str(fobj.get("media_id") or "").strip()
                fname = str(fobj.get("file_name") or "未命名文件").strip()
                if mid:
                    chunks.append(f"[文件] {fname} (media_id:{mid})")
        return " ".join(chunks)
    return ""


class CaptureRequest(BaseModel):
    chat_id: str
    hours: int = 24


class MediaDownloadRequest(BaseModel):
    media_id: str
    file_name: str = ""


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
    now = _now_local()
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
    per_slot_seq: Dict[str, int] = {}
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

            msg_type = str(msg.get("msg_type") or "").strip()
            send_time_s = str(msg.get("send_time") or "")
            sender_s = str(msg.get("user_name") or msg.get("sender") or "")
            created_at = _normalize_send_time_rfc3339(msg.get("send_time") or msg.get("msgtime") or msg.get("create_time"))
            cand_type = "text"
            stable_mid = str(msg.get("msgid") or "").strip()
            slot_key = f"{chat_id}|{send_time_s}|{sender_s}|{msg_type}"
            slot_idx = per_slot_seq.get(slot_key, 0) + 1
            per_slot_seq[slot_key] = slot_idx
            if is_voice:
                cand_type = "voice"
            elif msg_type == "file":
                cand_type = "file"
                fname = str((msg.get("file") or {}).get("file_name") or "").strip()
                if not stable_mid:
                    h = hashlib.sha256(f"{slot_key}|{fname}|{slot_idx}".encode("utf-8")).hexdigest()[:24]
                    stable_mid = f"file-{h}"
            elif msg_type == "image":
                cand_type = "image"
                if not stable_mid:
                    h = hashlib.sha256(f"{slot_key}|{slot_idx}".encode("utf-8")).hexdigest()[:24]
                    stable_mid = f"img-{h}"
            elif msg_type == "mixed":
                if not stable_mid:
                    h = hashlib.sha256(f"{slot_key}|{slot_idx}".encode("utf-8")).hexdigest()[:24]
                    stable_mid = f"mixed-{h}"
            cand = {
                "msgid": stable_mid or f"{chat_id}-{send_time_s}-{idx}",
                "group_id": chat_id,
                "sender": sender_s,
                "send_time": send_time_s,
                "message_type": cand_type,
                "text": text[:2000],
                "asr_text": asr_text[:2000],
            }
            if created_at:
                cand["created_at"] = created_at
            candidates.append(cand)
    return {"ok": True, "window": f"{begin_s} ~ {end_s}", "messages": candidates}


@app.post("/media/download", dependencies=[Depends(verify_bearer)])
def download_media(req: MediaDownloadRequest):
    """Download a WeCom chat file or image by media_id (bounded size, isolated temp dir)."""
    media_id = req.media_id.strip()
    if not media_id:
        return {"ok": False, "error": "missing_media_id"}
    max_bytes = max(1, int(os.getenv("WECOM_CHAT_MEDIA_MAX_MB", "25"))) * 1024 * 1024
    try:
        with tempfile.TemporaryDirectory(prefix="wecom-media-") as tmp:
            workdir = Path(tmp)
            resp_file = workdir / "resp.json"
            run_wecom_cli([
                "message", "files", "get",
                "--media-id", media_id,
                "--output-dir", str(workdir),
                "-o", str(resp_file),
            ], timeout=120)
            if not resp_file.exists():
                return {"ok": False, "error": "media_resp_missing"}
            meta = json.loads(resp_file.read_text(encoding="utf-8"))
            media_item = meta.get("media_item") or {}
            fp_raw = str(media_item.get("file_path") or "").replace("\\\\?\\", "").strip()
            fp = Path(fp_raw) if fp_raw else None
            if not fp or not fp.is_file():
                # Fallback 1: pick the single downloaded non-resp file in workdir
                others = [p for p in workdir.iterdir() if p.is_file() and p.name != "resp.json"]
                fp = others[0] if others else None

            raw_bytes: Optional[bytes] = None
            resolved_name = (req.file_name or "").strip() or str(media_item.get("file_name") or "").strip()
            if fp and fp.is_file():
                size = fp.stat().st_size
                if size > max_bytes:
                    return {"ok": False, "error": "file_too_large", "size": size, "max_bytes": max_bytes}
                raw_bytes = fp.read_bytes()
                if not resolved_name:
                    resolved_name = fp.name
            else:
                # Fallback 2: small text/Markdown files are returned inline by `wecom-cli` under media_item.content
                inline = media_item.get("content")
                inline_text = ""
                if isinstance(inline, dict):
                    inline_text = str(inline.get("content") or inline.get("text") or inline.get("data") or "")
                elif isinstance(inline, str):
                    inline_text = inline
                if inline_text:
                    raw_bytes = inline_text.encode("utf-8")
                    if len(raw_bytes) > max_bytes:
                        return {"ok": False, "error": "file_too_large", "size": len(raw_bytes), "max_bytes": max_bytes}

            if raw_bytes is None:
                return {"ok": False, "error": "downloaded_file_not_found"}
            file_name = resolved_name or "attachment.txt"
            mime_type, _ = mimetypes.guess_type(file_name)
            if not mime_type and fp:
                mime_type, _ = mimetypes.guess_type(fp.name)
            if not mime_type:
                mime_type = "text/plain; charset=utf-8" if not fp else "application/octet-stream"
            return {
                "ok": True,
                "file_name": file_name,
                "mime_type": mime_type,
                "size": len(raw_bytes),
                "content_base64": base64.b64encode(raw_bytes).decode("ascii"),
            }
    except Exception as exc:
        return {"ok": False, "error": "media_download_failed", "detail": str(exc)}


@app.post("/meetings/fetch", dependencies=[Depends(verify_bearer)])
def fetch_meetings(req: MeetingsFetchRequest):
    """Fetch recent WeCom meetings, details & original transcripts via official `@wecom/cli`."""
    hours = max(1, min(int(req.hours or 72), 720))
    now = _now_local()
    begin_s = (now - dt.timedelta(hours=hours)).strftime("%Y-%m-%d %H:%M:%S")
    end_s = now.strftime("%Y-%m-%d %H:%M:%S")

    try:
        listing = run_wecom_cli([
            "meeting", "list",
            "--begin-time", begin_s,
            "--end-time", end_s,
            "--limit", "50",
        ])
    except Exception as exc:
        return {"ok": False, "error": "meeting_list_failed", "detail": str(exc)}

    # 真实 @wecom/cli meeting list 返回 created_meetings 与 attended_meetings，合并去重
    meetings_raw: List[Any] = []
    for k in ("created_meetings", "attended_meetings", "meetings", "meeting_list", "data"):
        arr = listing.get(k)
        if isinstance(arr, list):
            meetings_raw.extend(arr)
    seen_ids = set()
    meetings = []
    for mtg in meetings_raw:
        if not isinstance(mtg, dict):
            continue
        mid = str(mtg.get("meeting_id") or mtg.get("id") or "").strip()
        if not mid or mid in seen_ids:
            continue
        seen_ids.add(mid)
        meetings.append(mtg)

    documents = []
    for mtg in meetings:
        meeting_id = str(mtg.get("meeting_id") or mtg.get("id") or "").strip()
        sub_meeting_id = str(mtg.get("sub_meeting_id") or "").strip()
        title = str(mtg.get("subject") or mtg.get("title") or mtg.get("topic") or f"会议-{meeting_id}").strip()
        detail_obj: Dict[str, Any] = {}
        try:
            id_item: Dict[str, Any] = {"meeting_id": meeting_id}
            if sub_meeting_id:
                id_item["sub_meeting_id"] = sub_meeting_id
            detail = run_wecom_cli(["meeting", "get", "--meeting-ids", json.dumps([id_item])])
            items = detail.get("meetings") or detail.get("meeting_info_list") or []
            if isinstance(items, list) and items and isinstance(items[0], dict):
                detail_obj = items[0]
            elif isinstance(detail, dict):
                detail_obj = detail
        except Exception:
            detail_obj = {}

        transcript_chunks: List[str] = []
        try:
            orig_args = ["meeting", "original", "get", "--meeting-id", meeting_id, "--limit", "500"]
            if sub_meeting_id:
                orig_args.extend(["--sub-meeting-id", sub_meeting_id])
            orig = run_wecom_cli(orig_args)
            if isinstance(orig, dict):
                orig_data = str(orig.get("original_data") or "").strip()
                if orig_data:
                    transcript_chunks.append(orig_data)
                for key in ("paragraphs", "segments", "records", "transcripts", "items"):
                    arr = orig.get(key)
                    if isinstance(arr, list):
                        for seg in arr:
                            if isinstance(seg, dict):
                                spk = str(seg.get("speaker") or seg.get("user_name") or "").strip()
                                txt = str(seg.get("text") or seg.get("content") or "").strip()
                                if txt:
                                    transcript_chunks.append(f"- **{spk}**：{txt}" if spk else f"- {txt}")
                            elif isinstance(seg, str) and seg.strip():
                                transcript_chunks.append(seg.strip())
                raw_text = str(orig.get("text") or orig.get("transcript") or orig.get("content") or "").strip()
                if raw_text and not transcript_chunks:
                    transcript_chunks.append(raw_text)
        except Exception:
            pass

        note_parts: List[str] = []
        todo_parts: List[str] = []
        for n in detail_obj.get("notes") or []:
            if isinstance(n, dict):
                nc = str(n.get("note_content") or "").strip()
                tc = str(n.get("todo_content") or "").strip()
                if nc:
                    note_parts.append(nc)
                if tc:
                    todo_parts.append(tc)
        minutes_text = "\n\n".join(note_parts).strip() or str(
            detail_obj.get("summary")
            or detail_obj.get("minutes")
            or detail_obj.get("description")
            or detail_obj.get("remark")
            or mtg.get("summary")
            or ""
        ).strip()
        todo_text = "\n\n".join(todo_parts).strip()
        summary_url = str(detail_obj.get("note_url") or detail_obj.get("summary_url") or detail_obj.get("minutes_url") or "").strip()
        transcript_text = "\n".join(transcript_chunks).strip()

        if not minutes_text and not todo_text and not transcript_text and not summary_url:
            continue

        begin_t = detail_obj.get("begin_time") or mtg.get("begin_time") or detail_obj.get("start_time") or mtg.get("start_time", "")
        end_t = detail_obj.get("end_time") or mtg.get("end_time") or ""
        room_loc = detail_obj.get("meeting_room") or detail_obj.get("location") or mtg.get("meeting_room") or mtg.get("location") or "线上会议"
        lines = [
            f"# {title}",
            "",
            f"- 会议 ID：{meeting_id}",
            f"- 时间：{begin_t} ~ {end_t}",
            f"- 地点/会议室：{room_loc}",
            "",
        ]
        if summary_url:
            lines.append(f"- 智能纪要链接：{summary_url}")
            lines.append("")
        if minutes_text:
            lines.extend(["## 会议纪要 / 备注", "", minutes_text, ""])
        if todo_text:
            lines.extend(["## 会议待办事项", "", todo_text, ""])
        if transcript_text:
            lines.extend(["## 语音转写原文", "", transcript_text, ""])

        documents.append({
            "external_id": meeting_id,
            "source_type": "meeting",
            "title": title,
            "file_name": f"{title}.md",
            "text": "\n".join(lines),
            "updated_at": str(end_t or begin_t or ""),
            "metadata": {
                "meeting_id": meeting_id,
                "source_system": "wecom_meeting",
            },
        })
    return {"ok": True, "documents": documents}


def _collect_disk_children(folder_id_or_url: str, max_files: int, depth: int = 0) -> List[Dict[str, Any]]:
    args = ["disk", "files", "list", "--scope", "folder_children", "--limit", str(max_files)]
    if folder_id_or_url.startswith("http://") or folder_id_or_url.startswith("https://"):
        args.extend(["--url", folder_id_or_url])
    else:
        args.extend(["--folder-id", folder_id_or_url])
    listing = run_wecom_cli(args)
    items = listing.get("files") or listing.get("file_list") or listing.get("items") or []
    results: List[Dict[str, Any]] = []
    for item in items:
        if not isinstance(item, dict):
            continue
        itype = str(item.get("type") or "").lower()
        if itype == "folder" and depth < 2 and len(results) < max_files:
            fid = str(item.get("id") or "").strip()
            if fid:
                try:
                    results.extend(_collect_disk_children(fid, max_files - len(results), depth + 1))
                except Exception:
                    pass
        else:
            results.append(item)
        if len(results) >= max_files:
            break
    return results


@app.post("/wedrive/fetch", dependencies=[Depends(verify_bearer)])
def fetch_wedrive(req: WeDriveFetchRequest):
    """Fetch supported files from WeCom Disk (微盘) via official `wecom-cli disk files`."""
    max_files = max(1, min(int(req.max_files or 50), 100))
    folder_id = req.folder_id.strip()
    space_id = req.space_id.strip()

    files: List[Dict[str, Any]] = []
    try:
        if folder_id:
            files = _collect_disk_children(folder_id, max_files)
        elif space_id:
            if space_id.startswith(("sp", "fi", "http://", "https://")):
                files = _collect_disk_children(space_id, max_files)
            else:
                # 按空间名称先在可见空间中精确/模糊匹配，再拉取该空间下文件
                sp_list = run_wecom_cli(["disk", "files", "list", "--scope", "visible_spaces", "--limit", "50"])
                matched_spaces = [
                    x for x in (sp_list.get("files") or [])
                    if isinstance(x, dict) and space_id in str(x.get("file_name") or "")
                ]
                if matched_spaces:
                    for sp in matched_spaces:
                        sid = str(sp.get("id") or sp.get("space_id") or "").strip()
                        if sid and len(files) < max_files:
                            files.extend(_collect_disk_children(sid, max_files - len(files)))
                else:
                    listing = run_wecom_cli(["disk", "files", "search", "--space-keywords", space_id, "--limit", str(max_files)])
                    files = listing.get("files") or listing.get("file_list") or listing.get("items") or []
        else:
            seen_fids = set()
            recent = run_wecom_cli(["disk", "files", "list", "--scope", "recent_files", "--limit", str(max_files)])
            for x in recent.get("files") or []:
                fid = str(x.get("id") or "")
                if fid and fid not in seen_fids:
                    seen_fids.add(fid)
                    files.append(x)
            if len(files) < max_files:
                sp_list = run_wecom_cli(["disk", "files", "list", "--scope", "visible_spaces", "--limit", "20"])
                for sp in sp_list.get("files") or []:
                    sid = str(sp.get("id") or sp.get("space_id") or "").strip()
                    if not sid or len(files) >= max_files:
                        continue
                    try:
                        for x in _collect_disk_children(sid, max_files - len(files)):
                            fid = str(x.get("id") or "")
                            if fid and fid not in seen_fids:
                                seen_fids.add(fid)
                                files.append(x)
                    except Exception:
                        continue
    except Exception as exc:
        return {"ok": False, "error": "wedrive_list_failed", "detail": str(exc)}

    documents = []
    with tempfile.TemporaryDirectory(prefix="wecom-wd-") as tmp:
        workdir = Path(tmp)
        for item in files[:max_files]:
            if not isinstance(item, dict):
                continue
            file_id = str(item.get("fileid") or item.get("file_id") or item.get("id") or "").strip()
            file_url = str(item.get("url") or "").strip()
            file_name = str(item.get("file_name") or item.get("name") or "").strip()
            if (not file_id and not file_url) or not file_name:
                continue
            ext = Path(file_name).suffix.lower()
            if ext not in SUPPORTED_EXTENSIONS:
                continue
            try:
                sub = workdir / (file_id or uuid.uuid4().hex[:10])
                sub.mkdir(parents=True, exist_ok=True)
                resp_file = sub / "download.json"
                dl_args = ["disk", "files", "download", "--output-dir", str(sub), "-o", str(resp_file)]
                if file_id:
                    dl_args.extend(["--file-id", file_id])
                else:
                    dl_args.extend(["--url", file_url])
                run_wecom_cli(dl_args, timeout=180)

                out_file: Optional[Path] = None
                inline_content: Optional[bytes] = None
                if resp_file.is_file():
                    meta = json.loads(resp_file.read_text(encoding="utf-8"))
                    candidate_path = str(
                        meta.get("file_path")
                        or (meta.get("data") or {}).get("file_path")
                        or ""
                    ).replace("\\\\?\\", "")
                    if candidate_path and Path(candidate_path).is_file():
                        out_file = Path(candidate_path)
                    elif meta.get("file_content"):
                        inline_content = str(meta["file_content"]).encode("utf-8")
                if out_file is None and inline_content is None:
                    for p in sub.iterdir():
                        if p.is_file() and p.name != "download.json":
                            out_file = p
                            break
                if out_file is not None and out_file.is_file():
                    size = out_file.stat().st_size
                    if size == 0 or size > MAX_WEDRIVE_FILE_BYTES:
                        continue
                    raw = out_file.read_bytes()
                elif inline_content:
                    if len(inline_content) > MAX_WEDRIVE_FILE_BYTES:
                        continue
                    raw = inline_content
                else:
                    continue
                documents.append({
                    "external_id": file_id or file_url,
                    "source_type": "wedrive",
                    "title": Path(file_name).stem,
                    "file_name": file_name,
                    "content_base64": base64.b64encode(raw).decode("ascii"),
                    "updated_at": str(item.get("mtime") or item.get("update_time") or item.get("updated_at") or ""),
                    "metadata": {
                        "wedrive_file_id": file_id,
                        "space_id": space_id,
                        "folder_id": folder_id,
                        "source_system": "wecom_wedrive",
                    },
                })
            except Exception:
                continue
    return {"ok": True, "documents": documents}


@app.get("/groups/sessions", dependencies=[Depends(verify_bearer)])
def list_active_group_sessions():
    """Return WeCom groups the intelligent bot belongs to, ordered by last_msg_time desc."""
    try:
        res = run_wecom_cli(["message", "aibot", "sessions", "list"], timeout=15)
        raw_sessions = res.get("sessions") or []
        groups = []
        for s in raw_sessions:
            if not isinstance(s, dict):
                continue
            if str(s.get("chat_type") or "").strip().lower() != "group":
                continue
            cid = str(s.get("chat_id") or "").strip()
            if not cid:
                continue
            groups.append({
                "chat_id": cid,
                "group_name": str(s.get("chat_name") or "").strip(),
                "last_msg_time": str(s.get("last_msg_time") or "").strip(),
            })
        return {"ok": True, "groups": groups}
    except Exception as exc:
        return {"ok": False, "error": "sessions_list_failed", "detail": str(exc)}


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
