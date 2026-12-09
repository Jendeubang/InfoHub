#!/usr/bin/env python3
"""Host-side HTTP bridge for the WeCom group digest command.

The Go service runs inside Docker and cannot reach the host's wecom-cli/Python
environment directly. This bridge runs on the host and exposes one endpoint:

  POST /summarize  {"chat_id": "...", "group_name": "...", "sender": "...", "hours": 24}
  POST /capture    {"chat_id": "...", "hours": 24}

/summarize returns the generated Markdown summary. /capture runs the same
authorized collector in --emit-json mode and returns structured candidates.
"""
import json
import socket
import subprocess
import tempfile
from pathlib import Path

from fastapi import FastAPI
from pydantic import BaseModel

ROOT = Path(__file__).resolve().parent
PYTHON = Path(r"C:\Users\Administrator\.workbuddy\binaries\python\envs\default\Scripts\python.exe")
SCRIPT = ROOT / "chat_digest.py"
CONFIG = ROOT / "chat_digest_config.json"

app = FastAPI(title="WeCom Chat Digest Bridge")


class SummarizeRequest(BaseModel):
    chat_id: str = ""
    group_name: str = ""
    sender: str = ""
    hours: int = 24


class CaptureRequest(BaseModel):
    chat_id: str
    hours: int = 24


@app.get("/health")
def health():
    return {"status": "ok"}


@app.post("/summarize")
def summarize(req: SummarizeRequest):
    hours = max(1, min(int(req.hours or 24), 168))
    print(
        f"[digest] sender={req.sender!r} hours={hours} "
        f"chat_id_len={len(req.chat_id)} group_name={req.group_name!r}",
        flush=True,
    )
    if not req.chat_id and not req.group_name:
        return {"ok": False, "error": "missing_target"}
    target_args = []
    if req.chat_id:
        target_args = ["--chat-id", req.chat_id]
    else:
        target_args = ["--group-name", req.group_name]
    with tempfile.TemporaryDirectory(prefix="chat-digest-") as tmp:
        report = Path(tmp) / "summary.md"
        cmd = [
            str(PYTHON), str(SCRIPT), str(CONFIG),
            *target_args,
            "--sender", req.sender,
            "--hours", str(hours),
            "--no-send",
            "--report", str(report),
        ]
        proc = subprocess.run(
            cmd, capture_output=True, text=True, encoding="utf-8", timeout=600
        )
        stdout = proc.stdout.strip()
        if "SENDER_NOT_ALLOWED" in stdout:
            return {"ok": False, "error": "sender_not_allowed"}
        if "GROUP_NOT_ALLOWED" in stdout:
            return {"ok": False, "error": "group_not_allowed"}
        if "NO_TARGET_GROUPS" in stdout:
            error = "group_not_found" if req.group_name else "chat_not_visible"
            return {"ok": False, "error": error}
        if "NO_ALLOWED_MESSAGES" in stdout:
            return {"ok": False, "error": "no_allowed_messages"}
        if proc.returncode != 0 or not report.exists():
            return {
                "ok": False,
                "error": "digest_failed",
                "detail": (proc.stderr or stdout)[-800:],
            }
        return {"ok": True, "summary": report.read_text(encoding="utf-8").strip()}


@app.post("/capture")
def capture(req: CaptureRequest):
    """Return structured, department-filtered chat candidates (no LLM summary)."""
    hours = max(1, min(int(req.hours or 24), 168))
    chat_id = req.chat_id.strip()
    if not chat_id:
        return {"ok": False, "error": "missing_chat_id"}
    cmd = [
        str(PYTHON), str(SCRIPT), str(CONFIG),
        "--chat-id", chat_id,
        "--hours", str(hours),
        "--no-send",
        "--emit-json",
    ]
    proc = subprocess.run(
        cmd, capture_output=True, text=True, encoding="utf-8", timeout=600
    )
    stdout = proc.stdout.strip()
    if "GROUP_NOT_ALLOWED" in stdout or "NO_TARGET_GROUPS" in stdout:
        return {"ok": False, "error": "group_not_allowed"}
    if proc.returncode != 0:
        return {"ok": False, "error": "capture_failed", "detail": (proc.stderr or stdout)[-800:]}
    try:
        payload = json.loads(stdout)
    except json.JSONDecodeError:
        return {"ok": False, "error": "invalid_capture_json", "detail": stdout[-800:]}
    return {"ok": True, **payload}


if __name__ == "__main__":
    import uvicorn

    # Logon autostart and manual start may race. Keep only one bridge per port.
    probe = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    probe.settimeout(0.3)
    in_use = probe.connect_ex(("127.0.0.1", 8765)) == 0
    probe.close()
    if in_use:
        print("[digest] bridge already listening on 127.0.0.1:8765, exit", flush=True)
        raise SystemExit(0)

    uvicorn.run(app, host="127.0.0.1", port=8765, log_level="info")
