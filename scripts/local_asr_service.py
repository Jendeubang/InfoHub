"""
本地语音识别服务 — 包装 faster-whisper 为 OpenAI 兼容的 /audio/transcriptions 接口。

用途：让 WeKnora 的 ASR 模型（protocol.go → openaitranscriptions）能直接调用本地 whisper。
数据边界：音频只在本地处理，不出本机。

启动：
    python .workbuddy/asr_service.py

接口（与 OpenAI 一致）：
    POST /audio/transcriptions
    Content-Type: multipart/form-data
      - model: whisper-small（忽略，固定用本地模型）
      - file: 音频文件
    Response: {"text": "转写文本"}
"""
import os
import subprocess
import tempfile
import threading

import uvicorn
from fastapi import FastAPI, File, Form, UploadFile
from faster_whisper import WhisperModel
import imageio_ffmpeg
import numpy as np
import wave

# faster-whisper 1.2.1 与 av 19 不兼容（av.open 不再接受 metadata_errors）。
# 绕过方案：先用 imageio-ffmpeg 自带的 ffmpeg 把任意音频转 16kHz 单声道 WAV，
# 再用 wave 模块读成 float32 numpy 数组，直接传给 whisper.transcribe。
FFMPEG = imageio_ffmpeg.get_ffmpeg_exe()


def decode_audio_to_numpy(path: str) -> np.ndarray:
    """转成 16kHz 单声道 float32 波形，绕过 faster-whisper 的 av 解码路径。"""
    with tempfile.NamedTemporaryFile(suffix=".wav", delete=False) as tmp:
        wav_path = tmp.name
    try:
        subprocess.run(
            [FFMPEG, "-y", "-i", path, "-ar", "16000", "-ac", "1", "-c:a", "pcm_s16le", wav_path],
            check=True, capture_output=True,
        )
        with wave.open(wav_path, "rb") as wf:
            raw = wf.readframes(wf.getnframes())
        return np.frombuffer(raw, dtype=np.int16).astype(np.float32) / 32768.0
    finally:
        os.unlink(wav_path)

# 模型名：Systran/faster-whisper-small（int8 量化，CPU 友好）
MODEL_NAME = os.getenv("WHISPER_MODEL", "small")
DEVICE = os.getenv("WHISPER_DEVICE", "cpu")
COMPUTE_TYPE = os.getenv("WHISPER_COMPUTE", "int8")
PORT = int(os.getenv("ASR_PORT", "9000"))

app = FastAPI(title="Local Whisper ASR (OpenAI compatible)")

# 懒加载模型（首次请求时才加载，避免启动慢）
_model = None
_model_lock = threading.Lock()


def get_model():
    global _model
    if _model is None:
        with _model_lock:
            if _model is None:
                print(f"[ASR] loading faster-whisper model={MODEL_NAME} device={DEVICE} compute={COMPUTE_TYPE}", flush=True)
                _model = WhisperModel(MODEL_NAME, device=DEVICE, compute_type=COMPUTE_TYPE)
                print("[ASR] model loaded", flush=True)
    return _model


@app.get("/health")
def health():
    return {"status": "ok", "model": MODEL_NAME, "loaded": _model is not None}


@app.post("/v1/audio/transcriptions")
@app.post("/audio/transcriptions")
async def transcribe(
    file: UploadFile = File(...),
    model: str = Form("whisper-small"),
    language: str = Form("zh"),
):
    data = await file.read()
    with tempfile.NamedTemporaryFile(suffix=os.path.splitext(file.filename or "audio.wav")[1] or ".wav", delete=False) as tmp:
        tmp.write(data)
        tmp_path = tmp.name
    try:
        audio = decode_audio_to_numpy(tmp_path)
        segments, info = get_model().transcribe(audio, language=language if language else None)
        text = "".join(seg.text for seg in segments).strip()
        return {"text": text}
    finally:
        os.unlink(tmp_path)


if __name__ == "__main__":
    uvicorn.run(app, host="127.0.0.1", port=PORT, log_level="info")
