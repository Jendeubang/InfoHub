"""
本地语音识别服务 — 包装 faster-whisper 为 OpenAI 兼容的 /audio/transcriptions 接口。

用途：让 WeKnora 的 ASR 模型（protocol.go → openaitranscriptions）及群聊语音采集能直接调用本地 whisper。
数据边界：音频只在本地/内网容器处理，不出内网。

安全与并发加固（Stage 3A）：
- 支持可选 Bearer Token 鉴权（环境变量 ASR_AUTH_TOKEN，未设置时仅建议绑定 127.0.0.1 或内网 Docker 网络）。
- 限制单次音频上传大小（ASR_MAX_UPLOAD_MB，默认 50MB），超限返回 HTTP 413。
- 将耗时的 ffmpeg 转码与 Whisper CPU/GPU 推理卸载到后台线程池（asyncio.to_thread），避免阻塞 FastAPI 事件循环。

接口（与 OpenAI 一致）：
    POST /v1/audio/transcriptions 或 POST /audio/transcriptions
    Content-Type: multipart/form-data
      - model: whisper-small（兼容字段）
      - file: 音频文件
      - language: zh（可选）
    Response: {"text": "转写文本"}
"""
import asyncio
from contextlib import asynccontextmanager
import hmac
import os
import subprocess
import tempfile
import threading
import wave
from typing import Optional

import imageio_ffmpeg
import numpy as np
import uvicorn
from fastapi import Depends, FastAPI, File, Form, Header, HTTPException, UploadFile
from faster_whisper import WhisperModel

# faster-whisper 1.2.1 与 av 19 不兼容（av.open 不再接受 metadata_errors）。
# 绕过方案：先用 imageio-ffmpeg 自带的 ffmpeg 把任意音频转 16kHz 单声道 WAV，
# 再用 wave 模块读成 float32 numpy 数组，直接传给 whisper.transcribe。
FFMPEG = imageio_ffmpeg.get_ffmpeg_exe()

MODEL_NAME = os.getenv("WHISPER_MODEL", "small")
DEVICE = os.getenv("WHISPER_DEVICE", "cpu")
COMPUTE_TYPE = os.getenv("WHISPER_COMPUTE", "int8")
HOST = os.getenv("ASR_HOST", "127.0.0.1")
PORT = int(os.getenv("ASR_PORT", "9000"))
ASR_AUTH_TOKEN = os.getenv("ASR_AUTH_TOKEN", "").strip()
MAX_UPLOAD_MB = max(1, int(os.getenv("ASR_MAX_UPLOAD_MB", "50")))
MAX_UPLOAD_BYTES = MAX_UPLOAD_MB * 1024 * 1024
PRELOAD_MODEL = os.getenv("ASR_PRELOAD_MODEL", "true").strip().lower() not in ("0", "false", "no")

# 后台预热 + 懒加载兜底，避免容器重启后首条群聊语音遭遇 45s 冷加载等待
_model = None
_model_lock = threading.Lock()


def _preload_model_bg():
    try:
        get_model()
    except Exception as exc:
        print(f"[ASR] background preload failed (will retry on first request): {exc}", flush=True)


@asynccontextmanager
async def lifespan(_app: FastAPI):
    if PRELOAD_MODEL:
        threading.Thread(target=_preload_model_bg, name="asr-preload", daemon=True).start()
    yield


app = FastAPI(title="Local Whisper ASR (OpenAI compatible)", lifespan=lifespan)


def verify_auth(authorization: Optional[str] = Header(default=None)):
    if not ASR_AUTH_TOKEN:
        return
    if not authorization or not authorization.startswith("Bearer "):
        raise HTTPException(status_code=401, detail="missing_bearer_token")
    supplied = authorization[len("Bearer "):].strip()
    if not hmac.compare_digest(supplied, ASR_AUTH_TOKEN):
        raise HTTPException(status_code=403, detail="invalid_bearer_token")


def get_model() -> WhisperModel:
    global _model
    if _model is None:
        with _model_lock:
            if _model is None:
                print(
                    f"[ASR] loading faster-whisper model={MODEL_NAME} device={DEVICE} compute={COMPUTE_TYPE}",
                    flush=True,
                )
                _model = WhisperModel(MODEL_NAME, device=DEVICE, compute_type=COMPUTE_TYPE)
                print("[ASR] model loaded", flush=True)
    return _model


def decode_audio_to_numpy(path: str) -> np.ndarray:
    """转成 16kHz 单声道 float32 波形，绕过 faster-whisper 的 av 解码路径。"""
    with tempfile.NamedTemporaryFile(suffix=".wav", delete=False) as tmp:
        wav_path = tmp.name
    try:
        subprocess.run(
            [FFMPEG, "-y", "-i", path, "-ar", "16000", "-ac", "1", "-c:a", "pcm_s16le", wav_path],
            check=True,
            capture_output=True,
            timeout=120,
        )
        with wave.open(wav_path, "rb") as wf:
            raw = wf.readframes(wf.getnframes())
        return np.frombuffer(raw, dtype=np.int16).astype(np.float32) / 32768.0
    finally:
        if os.path.exists(wav_path):
            os.unlink(wav_path)


def _run_transcribe_sync(tmp_path: str, language: Optional[str]) -> str:
    audio = decode_audio_to_numpy(tmp_path)
    segments, _info = get_model().transcribe(
        audio,
        language=language if language else None,
        vad_filter=True,
        condition_on_previous_text=False,
    )
    return "".join(seg.text for seg in segments).strip()


@app.get("/health")
def health():
    return {
        "status": "ok",
        "model": MODEL_NAME,
        "device": DEVICE,
        "loaded": _model is not None,
        "auth_enabled": bool(ASR_AUTH_TOKEN),
        "max_upload_mb": MAX_UPLOAD_MB,
    }


@app.post("/v1/audio/transcriptions", dependencies=[Depends(verify_auth)])
@app.post("/audio/transcriptions", dependencies=[Depends(verify_auth)])
async def transcribe(
    file: UploadFile = File(...),
    model: str = Form("whisper-small"),
    language: str = Form("zh"),
):
    del model  # 兼容 OpenAI 请求字段；实际模型由服务端环境变量决定
    chunks = []
    total = 0
    chunk_size = 1024 * 1024
    while True:
        chunk = await file.read(chunk_size)
        if not chunk:
            break
        total += len(chunk)
        if total > MAX_UPLOAD_BYTES:
            raise HTTPException(
                status_code=413,
                detail=f"audio file exceeds {MAX_UPLOAD_MB}MB limit",
            )
        chunks.append(chunk)
    if total == 0:
        raise HTTPException(status_code=400, detail="empty audio file")

    suffix = os.path.splitext(file.filename or "audio.wav")[1] or ".wav"
    with tempfile.NamedTemporaryFile(suffix=suffix, delete=False) as tmp:
        for c in chunks:
            tmp.write(c)
        tmp_path = tmp.name
    try:
        text = await asyncio.to_thread(_run_transcribe_sync, tmp_path, language)
        return {"text": text}
    except subprocess.CalledProcessError as exc:
        raise HTTPException(status_code=422, detail=f"audio decode failed: {exc.returncode}") from exc
    finally:
        if os.path.exists(tmp_path):
            os.unlink(tmp_path)


if __name__ == "__main__":
    uvicorn.run(app, host=HOST, port=PORT, log_level="info")
