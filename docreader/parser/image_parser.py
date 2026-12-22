import base64
import io
import logging
import os
import threading
from typing import Optional

from docreader.models.document import Document
from docreader.parser.base_parser import BaseParser

logger = logging.getLogger(__name__)

_ocr_lock = threading.Lock()
_ocr_engine = None
_MAX_OCR_SIDE = 1600


def _get_rapid_ocr():
    global _ocr_engine
    if _ocr_engine is not None:
        return _ocr_engine
    with _ocr_lock:
        if _ocr_engine is not None:
            return _ocr_engine
        from rapidocr import RapidOCR
        _ocr_engine = RapidOCR()
        return _ocr_engine


def _downscale_for_ocr(content: bytes) -> bytes:
    """Downscale oversized images/rendered PDF pages (>1600px) so CPU OCR is 2-3x faster without losing legibility."""
    try:
        from PIL import Image
        with Image.open(io.BytesIO(content)) as img:
            w, h = img.size
            if max(w, h) <= _MAX_OCR_SIDE:
                return content
            scale = _MAX_OCR_SIDE / float(max(w, h))
            new_size = (max(1, int(w * scale)), max(1, int(h * scale)))
            resized = img.convert("RGB").resize(new_size, Image.LANCZOS)
            buf = io.BytesIO()
            resized.save(buf, format="JPEG", quality=90)
            return buf.getvalue()
    except Exception:
        return content


class ImageParser(BaseParser):
    """Parser for standalone image files.

    Returns the image as a markdown reference with the raw image data
    in Document.images so that the Go-side ImageResolver (or main.py's
    _resolve_images) can handle storage upload.
    When `image_ocr="true"` is passed via parser_engine_overrides (e.g.
    WeCom group chat attachment reading or scanned PDF page OCR), runs
    built-in offline RapidOCR to extract readable text directly.
    """

    def __init__(self, file_name: str = "", file_type: Optional[str] = None, **kwargs):
        super().__init__(file_name=file_name, file_type=file_type, **kwargs)
        flag = str(kwargs.get("image_ocr", "")).strip().lower()
        self.enable_ocr = flag in ("1", "true", "yes", "on")

    def parse_into_text(self, content: bytes) -> Document:
        logger.info("Parsing image file=%s, size=%d bytes, ocr=%s", self.file_name, len(content), self.enable_ocr)

        ref_path = f"images/{self.file_name}"
        images = {ref_path: base64.b64encode(content).decode()}

        if self.enable_ocr:
            try:
                engine = _get_rapid_ocr()
                res = engine(_downscale_for_ocr(content))
                txts = getattr(res, "txts", None) or []
                lines = [str(t).strip() for t in txts if str(t).strip()]
                if lines:
                    return Document(content="\n".join(lines), images=images)
            except Exception as exc:
                logger.warning("RapidOCR failed for %s: %s", self.file_name, exc)

        text = f"![{self.file_name}]({ref_path})"
        return Document(content=text, images=images)
