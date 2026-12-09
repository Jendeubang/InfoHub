#!/usr/bin/env python3
"""Host-side HTTP bridge for the WeCom group digest & capture collector.

The Go service runs inside Docker and cannot reach the host's wecom-cli/Python
environment directly. This bridge runs on the host and exposes two authenticated
endpoints:

  POST /summarize  {"chat_id": "...", "group_name": "...", "sender": "...", "hours": 24}
  POST /capture    {"chat_id": "...", "hours": 24}

Security & stability hardening (Stage 3A):
- Mandatory Bearer token authentication via WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN
  (or CHAT_CAPTURE_BRIDGE_TOKEN). Fails closed unless CHAT_CAPTURE_BRIDGE_ALLOW_INSECURE=true.
- No hardcoded machine-specific Python path: reads CHAT_CAPTURE_PYTHON or falls back to sys.executable.
- Per-request isolated temporary working directory (--workdir), ensuring concurrent
  requests never collide and downloaded media files are automatically wiped on exit.
- Enforces group allowlist on chat_id against chat_digest_config.json before spawning collector.
"""
import hmac
import json
import os
import socket
import subprocess
import sys
import tempfile
from pathlib import Path
from typing import Optional

from fastapi import Depends, FastAPI, Header, HTTPException
from pydantic import BaseModel

ROOT = Path(__file__).resolve().parent
PYTHON = Path(os.getenv("CHAT_CAPTURE_PYTHON") or sys.executable)
SCRIPT = ROOT / "chat_digest.py"
CONFIG = Path(os.getenv("CHAT_CAPTURE_CONFIG") or (ROOT / "chat_digest_config.json"))
HOST = os.getenv("CHAT_CAPTURE_BRIDGE_HOST", "127.0.0.1")
PORT = int(os.getenv("CHAT_CAPTURE_BRIDGE_PORT", "8765"))

BRIDGE_TOKEN = (
    os.getenv("WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN")
    or os.getenv("CHAT_CAPTURE_BRIDGE_TOKEN")
    or ""
).strip()
ALLOW_INSECURE = os.getenv("CHAT_CAPTURE_BRIDGE_ALLOW_INSECURE", "").strip().lower() in ("1", "true", "yes")

app = FastAPI(title="WeCom Chat Digest Bridge")


def verify_bearer(authorization: Optional[str] = Header(default=None)):
    """Fail-closed Bearer Token 校验，防止宿主机采集桥被本地未授权进程滥用。"""
    if not BRIDGE_TOKEN:
        if ALLOW_INSECURE:
            return
        raise HTTPException(
            status_code=503,
            detail="bridge_token_not_configured",
        )
    if not authorization or not authorization.startswith("Bearer "):
        raise HTTPException(status_code=401, detail="missing_bearer_token")
    supplied = authorization[len("Bearer "):].strip()
    if not hmac.compare_digest(supplied, BRIDGE_TOKEN):
        raise HTTPException(status_code=403, detail="invalid_bearer_token")


def _load_bridge_config() -> dict:
    try:
        return json.loads(CONFIG.read_text(encoding="utf-8"))
    except Exception:
        return {}


def _is_chat_id_allowed(chat_id: str) -> bool:
    """如配置了 allowed_chat_ids，则在启动子进程前即拦截未授权群 ID。"""
    cfg = _load_bridge_config()
    allowed_ids = [str(x).strip() for x in (cfg.get("allowed_chat_ids") or []) if str(x).strip()]
    if allowed_ids and chat_id not in allowed_ids:
        return False
    return True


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
    return {
        "status": "ok",
        "auth_configured": bool(BRIDGE_TOKEN),
        "python": str(PYTHON),
    }


@app.post("/summarize", dependencies=[Depends(verify_bearer)])
def summarize(req: SummarizeRequest):
    hours = max(1, min(int(req.hours or 24), 168))
    chat_id = req.chat_id.strip()
    group_name = req.group_name.strip()
    print(
        f"[digest] sender={req.sender!r} hours={hours} "
        f"chat_id_len={len(chat_id)} group_name={group_name!r}",
        flush=True,
    )
    if not chat_id and not group_name:
        return {"ok": False, "error": "missing_target"}
    if chat_id and not _is_chat_id_allowed(chat_id):
        return {"ok": False, "error": "group_not_allowed"}
    target_args = ["--chat-id", chat_id] if chat_id else ["--group-name", group_name]
    with tempfile.TemporaryDirectory(prefix="chat-digest-") as tmp:
        report = Path(tmp) / "summary.md"
        workdir = Path(tmp) / "work"
        cmd = [
            str(PYTHON), str(SCRIPT), str(CONFIG),
            *target_args,
            "--sender", req.sender,
            "--hours", str(hours),
            "--workdir", str(workdir),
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
            error = "group_not_found" if group_name else "chat_not_visible"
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


@app.post("/capture", dependencies=[Depends(verify_bearer)])
def capture(req: CaptureRequest):
    """Return structured, department-filtered chat candidates (no LLM summary)."""
    hours = max(1, min(int(req.hours or 24), 168))
    chat_id = req.chat_id.strip()
    if not chat_id:
        return {"ok": False, "error": "missing_chat_id"}
    if not _is_chat_id_allowed(chat_id):
        return {"ok": False, "error": "group_not_allowed"}
    with tempfile.TemporaryDirectory(prefix="chat-capture-") as tmp:
        cmd = [
            str(PYTHON), str(SCRIPT), str(CONFIG),
            "--chat-id", chat_id,
            "--hours", str(hours),
            "--workdir", str(Path(tmp) / "work"),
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

    if not BRIDGE_TOKEN and not ALLOW_INSECURE:
        print(
            "[digest] WARNING: WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN is not set; "
            "protected endpoints will return 503 until configured.",
            flush=True,
        )

    # Logon autostart and manual start may race. Keep only one bridge per port.
    probe = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    probe.settimeout(0.3)
    in_use = probe.connect_ex((HOST, PORT)) == 0
    probe.close()
    if in_use:
        print(f"[digest] bridge already listening on {HOST}:{PORT}, exit", flush=True)
        raise SystemExit(0)

    uvicorn.run(app, host=HOST, port=PORT, log_level="info")
