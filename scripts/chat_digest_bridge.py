#!/usr/bin/env python3
"""Host-side HTTP bridge for the WeCom group digest command.

The Go service runs inside Docker and cannot reach the host's wecom-cli/Python
environment directly. This bridge runs on the host and exposes one endpoint:

  POST /summarize  {"chat_id": "...", "sender": "...", "hours": 24}

It executes scripts/chat_digest.py and returns the generated Markdown summary.
"""
import json
import subprocess
import tempfile
import time
from pathlib import Path

from fastapi import FastAPI
from pydantic import BaseModel

ROOT = Path(__file__).resolve().parent
PYTHON = Path(r"C:\Users\Administrator\.workbuddy\binaries\python\envs\default\Scripts\python.exe")
SCRIPT = ROOT / "chat_digest.py"
CONFIG = ROOT / "chat_digest_config.json"

app = FastAPI(title="WeCom Chat Digest Bridge")


class SummarizeRequest(BaseModel):
    chat_id: str
    sender: str = ""
    hours: int = 24


@app.get("/health")
def health():
    return {"status": "ok"}


@app.post("/summarize")
def summarize(req: SummarizeRequest):
    hours = max(1, min(int(req.hours or 24), 168))
    with tempfile.TemporaryDirectory(prefix="chat-digest-") as tmp:
        report = Path(tmp) / "summary.md"
        cmd = [
            str(PYTHON), str(SCRIPT), str(CONFIG),
            "--chat-id", req.chat_id,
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
        if "NO_TARGET_GROUPS" in stdout:
            return {"ok": False, "error": "chat_not_visible"}
        if "NO_ALLOWED_MESSAGES" in stdout:
            return {"ok": False, "error": "no_allowed_messages"}
        if proc.returncode != 0 or not report.exists():
            return {
                "ok": False,
                "error": "digest_failed",
                "detail": (proc.stderr or stdout)[-800:],
            }
        return {"ok": True, "summary": report.read_text(encoding="utf-8").strip()}


if __name__ == "__main__":
    import uvicorn

    uvicorn.run(app, host="127.0.0.1", port=8765, log_level="info")
