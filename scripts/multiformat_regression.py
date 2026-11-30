#!/usr/bin/env python3
"""Mult-format import regression for WeKnora.

Generates small fictional files (txt, md, docx, pdf, png, xlsx), uploads them
to one knowledge base, waits for parsing, publishes drafts, then asks a QA
question for each file and verifies the unique content token is recalled.

Usage:
  WEKNORA_TOKEN=... python scripts/multiformat_regression.py \
      --kb-id <kb-id> --output reports/multiformat.md

The script uses only the standard library except Pillow for PNG generation.
"""
from __future__ import annotations

import argparse
import concurrent.futures
import datetime as dt
import json
import os
import subprocess
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
import zipfile
from pathlib import Path

SUPPORTED = ["txt", "md", "docx", "pdf", "png", "xlsx"]
TERMINAL_PARSE = {"completed", "failed", "cancelled"}


class APIError(RuntimeError):
    pass


class Client:
    def __init__(self, base_url: str, token: str, timeout: int = 120):
        self.base = base_url.rstrip("/")
        if self.base.endswith("/api/v1"):
            self.base = self.base[: -len("/api/v1")]
        self.token = token
        self.timeout = timeout

    def _headers(self, extra: dict | None = None) -> dict:
        headers = {"Authorization": "Bearer " + self.token}
        if extra:
            headers.update(extra)
        return headers

    def request(self, method: str, path: str, *, body=None, params=None, headers=None):
        url = self.base + path
        if params:
            url += "?" + urllib.parse.urlencode(params)
        data = None
        all_headers = self._headers(headers)
        if body is not None:
            data = json.dumps(body, ensure_ascii=False).encode("utf-8")
            all_headers["Content-Type"] = "application/json"
        req = urllib.request.Request(url, data=data, headers=all_headers, method=method)
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                raw = resp.read().decode("utf-8", "replace")
        except urllib.error.HTTPError as exc:
            detail = exc.read().decode("utf-8", "replace")
            raise APIError(f"{method} {path}: HTTP {exc.code}: {detail[:400]}") from exc
        if not raw.strip():
            return {}
        try:
            return json.loads(raw)
        except json.JSONDecodeError as exc:
            raise APIError(f"{method} {path}: invalid JSON: {raw[:200]}") from exc

    def get(self, path, params=None):
        return self.request("GET", path, params=params)

    def post(self, path, body=None, params=None):
        return self.request("POST", path, body=body or {}, params=params)

    def upload(self, kb_id: str, file_path: Path) -> dict:
        boundary = "----WeKnoraRegression" + uuid.uuid4().hex
        name = file_path.name
        mime = {
            ".txt": "text/plain", ".md": "text/markdown",
            ".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
            ".pdf": "application/pdf", ".png": "image/png",
            ".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
        }.get(file_path.suffix.lower(), "application/octet-stream")
        chunks = []
        chunks.append(f"--{boundary}\r\n".encode())
        chunks.append(f'Content-Disposition: form-data; name="file"; filename="{name}"\r\n'.encode("utf-8"))
        chunks.append(f"Content-Type: {mime}\r\n\r\n".encode())
        chunks.append(file_path.read_bytes())
        chunks.append(f"\r\n--{boundary}--\r\n".encode())
        body = b"".join(chunks)
        headers = {"Content-Type": f"multipart/form-data; boundary={boundary}"}
        req = urllib.request.Request(
            self.base + f"/api/v1/knowledge-bases/{kb_id}/knowledge/file",
            data=body,
            headers=self._headers(headers),
            method="POST",
        )
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                raw = resp.read().decode("utf-8", "replace")
        except urllib.error.HTTPError as exc:
            detail = exc.read().decode("utf-8", "replace")
            raise APIError(f"upload {name}: HTTP {exc.code}: {detail[:400]}") from exc
        return json.loads(raw)

    def find_knowledge(self, kb_id: str, keyword: str) -> dict | None:
        data = self.get(
            f"/api/v1/knowledge-bases/{kb_id}/knowledge",
            params={"keyword": keyword, "page_size": 20},
        )
        for item in data.get("data", []):
            if keyword in item.get("title", "") or keyword in item.get("file_name", ""):
                return item
        return None

    def chunks_ready(self, knowledge_id: str) -> bool:
        data = self.get(f"/api/v1/chunks/{knowledge_id}", params={"page_size": 50})
        for chunk in data.get("data", []):
            if chunk.get("index_status") in ("ready", "completed") and chunk.get("is_enabled", True):
                return True
        return False

    def wait_knowledge(self, kb_id: str, keyword: str, timeout: int) -> dict:
        deadline = time.time() + timeout
        while time.time() < deadline:
            item = self.find_knowledge(kb_id, keyword)
            if item and item.get("parse_status") in TERMINAL_PARSE:
                return item
            if item and item.get("parse_status") == "finalizing" and self.chunks_ready(item["id"]):
                return item
            time.sleep(2)
        raise APIError(f"parse timeout for {keyword}")

    def doc_status(self, knowledge_id: str) -> str:
        data = self.get(f"/api/v1/ext/doc/{knowledge_id}")
        return (data.get("data") or {}).get("status", "")

    def publish(self, knowledge_id: str, actor_dept_id: int | None) -> None:
        status = self.doc_status(knowledge_id)
        if status == "published":
            return
        if status != "draft":
            raise APIError(f"unexpected lifecycle status: {status}")
        self.post(
            f"/api/v1/ext/doc/{knowledge_id}/transition",
            {"event": "submit_review", "reason": "multiformat regression"},
        )
        body = {"event": "approve", "effective_from": dt.date.today().isoformat(),
                "reason": "multiformat regression"}
        if actor_dept_id:
            body["actor_dept_ids"] = [actor_dept_id]
        self.post(f"/api/v1/ext/doc/{knowledge_id}/transition", body)

    def new_session(self, name: str) -> str:
        data = self.post("/api/v1/sessions", {"name": name})
        return data["data"]["id"]

    def ask(self, session_id: str, kb_id: str, question: str,
            knowledge_id: str | None = None) -> tuple[str, int]:
        payload = {
            "query": question,
            "channel": "web",
            "knowledge_base_ids": [kb_id],
        }
        if knowledge_id:
            payload["knowledge_ids"] = [knowledge_id]
        req = urllib.request.Request(
            self.base + f"/api/v1/knowledge-chat/{session_id}",
            data=json.dumps(payload, ensure_ascii=False).encode("utf-8"),
            headers=self._headers({"Content-Type": "application/json"}),
            method="POST",
        )
        with urllib.request.urlopen(req, timeout=self.timeout) as resp:
            raw = resp.read().decode("utf-8", "replace")
        answer_parts = []
        citation_count = 0
        for line in raw.splitlines():
            if not line.startswith("data:"):
                continue
            try:
                event = json.loads(line[5:].strip())
            except json.JSONDecodeError:
                continue
            content = event.get("content") or ""
            if event.get("response_type") in ("answer", "final_answer"):
                answer_parts.append(content)
                citation_count += content.count("<kb")
        return "".join(answer_parts), citation_count


def esc_xml(text: str) -> str:
    return text.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;")


def esc_pdf(text: str) -> str:
    return text.replace("\\", "\\\\").replace("(", "\\(").replace(")", "\\)")


def write_txt(path: Path, line: str) -> None:
    path.write_text(line + "\n", encoding="utf-8")


def write_docx(path: Path, line: str) -> None:
    content_types = """<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>
</Types>"""
    rels = """<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>
</Relationships>"""
    document = f"""<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>{esc_xml(line)}</w:t></w:r></w:p></w:body></w:document>"""
    with zipfile.ZipFile(path, "w", zipfile.ZIP_DEFLATED) as z:
        z.writestr("[Content_Types].xml", content_types)
        z.writestr("_rels/.rels", rels)
        z.writestr("word/document.xml", document)


def write_pdf(path: Path, line: str) -> None:
    stream = f"BT /F1 14 Tf 50 760 Td ({esc_pdf(line)}) Tj ET".encode("latin-1", "replace")
    objects = [
        b"<< /Type /Catalog /Pages 2 0 R >>",
        b"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
        b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
        b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
        f"<< /Length {len(stream)} >>\nstream\n".encode() + stream + b"\nendstream",
    ]
    out = bytearray(b"%PDF-1.4\n")
    offsets = []
    for idx, obj in enumerate(objects, 1):
        offsets.append(len(out))
        out += f"{idx} 0 obj\n".encode() + obj + b"\nendobj\n"
    xref = len(out)
    out += f"xref\n0 {len(objects)+1}\n0000000000 65535 f \n".encode()
    for offset in offsets:
        out += f"{offset:010d} 00000 n \n".encode()
    out += f"trailer\n<< /Size {len(objects)+1} /Root 1 0 R >>\nstartxref\n{xref}\n%%EOF\n".encode()
    path.write_bytes(out)


def write_xlsx(path: Path, line: str) -> None:
    content_types = """<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">
<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>
<Default Extension="xml" ContentType="application/xml"/>
<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>
<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>
</Types>"""
    rels = """<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>
</Relationships>"""
    workbook = """<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>"""
    workbook_rels = """<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
</Relationships>"""
    sheet = f"""<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>{esc_xml(line)}</t></is></c></row></sheetData></worksheet>"""
    with zipfile.ZipFile(path, "w", zipfile.ZIP_DEFLATED) as z:
        z.writestr("[Content_Types].xml", content_types)
        z.writestr("_rels/.rels", rels)
        z.writestr("xl/workbook.xml", workbook)
        z.writestr("xl/_rels/workbook.xml.rels", workbook_rels)
        z.writestr("xl/worksheets/sheet1.xml", sheet)


def write_png(path: Path, token: str) -> None:
    try:
        from PIL import Image, ImageDraw, ImageFont
    except ImportError as exc:
        raise RuntimeError("Pillow is required for PNG regression") from exc
    font_path = None
    for candidate in [r"C:\Windows\Fonts\msyh.ttc", r"C:\Windows\Fonts\arial.ttf"]:
        if Path(candidate).exists():
            font_path = candidate
            break
    font = ImageFont.truetype(font_path, 28) if font_path else ImageFont.load_default()
    image = Image.new("RGB", (1500, 260), "white")
    draw = ImageDraw.Draw(image)
    draw.text((40, 45), "多格式自动回归", fill=(0, 0, 0), font=font)
    draw.text((40, 120), "唯一编号：" + token, fill=(0, 0, 0), font=font)
    image.save(path)


def generate_files(root: Path, run: str) -> list[tuple[str, Path, str]]:
    root.mkdir(parents=True, exist_ok=True)
    date = dt.date.today().strftime("%Y%m%d")
    specs = []
    for ext in SUPPORTED:
        filename = f"MFR{run}-{ext}_A0_{date}_多格式回归.{ext}"
        content_token = f"MFRCT-{run}-{ext}"
        line = f"多格式导入自动回归唯一编号：{content_token}。请回答该唯一编号。"
        path = root / filename
        if ext == "txt":
            write_txt(path, line)
        elif ext == "md":
            write_txt(path, "# 多格式导入自动回归\n\n" + line)
        elif ext == "docx":
            write_docx(path, line)
        elif ext == "pdf":
            write_pdf(path, line)
        elif ext == "png":
            write_png(path, content_token)
        elif ext == "xlsx":
            write_xlsx(path, line)
        specs.append((ext, path, content_token))
    return specs


def main() -> int:
    parser = argparse.ArgumentParser(description="WeKnora multi-format import regression")
    parser.add_argument("--base-url", default="http://localhost:8080/api/v1")
    parser.add_argument("--token", default=os.getenv("WEKNORA_TOKEN", ""))
    parser.add_argument("--kb-id", required=True)
    parser.add_argument("--work-dir", default="")
    parser.add_argument("--output", default="")
    parser.add_argument("--parse-timeout", type=int, default=300)
    parser.add_argument("--qa-attempts", type=int, default=2)
    parser.add_argument("--workers", type=int, default=3)
    parser.add_argument("--actor-dept-id", type=int, default=2)
    parser.add_argument("--formats", default=",".join(SUPPORTED))
    args = parser.parse_args()

    if not args.token:
        parser.error("--token or WEKNORA_TOKEN is required")
    formats = [item.strip().lower() for item in args.formats.split(",") if item.strip()]
    unknown = [item for item in formats if item not in SUPPORTED]
    if unknown:
        parser.error(f"unsupported formats: {unknown}")

    run = dt.datetime.now().strftime("%Y%m%d%H%M%S") + uuid.uuid4().hex[:4]
    work_dir = Path(args.work_dir) if args.work_dir else Path(".workbuddy/testdata/multiformat-regression") / run
    specs = [item for item in generate_files(work_dir, run) if item[0] in formats]
    client = Client(args.base_url, args.token)

    def run_one(spec):
        ext, path, content_token = spec
        keyword = path.name.split("_A0_")[0]
        result = {"format": ext, "file": path.name, "token": content_token,
                  "upload": "FAIL", "parse": "FAIL", "publish": "FAIL",
                  "qa": "FAIL", "citations": 0, "error": ""}
        try:
            client.upload(args.kb_id, path)
            result["upload"] = "PASS"
            item = client.wait_knowledge(args.kb_id, keyword, args.parse_timeout)
            if item.get("error_message"):
                raise APIError(item["error_message"])
            result["parse"] = "PASS"
            client.publish(item["id"], args.actor_dept_id)
            result["publish"] = "PASS"
            session_id = client.new_session(f"MFR-{run}-{ext}")
            question = f"在《{path.name}》中，唯一编号是什么？只回答编号。"
            answer, citations = "", 0
            for _ in range(max(1, args.qa_attempts)):
                answer, citations = client.ask(session_id, args.kb_id, question, item["id"])
                if content_token in answer:
                    break
            if not answer.strip():
                raise APIError("QA returned empty answer; check model quota/network in app logs")
            if content_token not in answer:
                raise APIError(f"QA token not found; answer={answer[:200]}")
            result["qa"] = "PASS"
            result["citations"] = citations
        except Exception as exc:
            result["error"] = str(exc)[:500]
        return result

    with concurrent.futures.ThreadPoolExecutor(max_workers=max(1, args.workers)) as pool:
        results = list(pool.map(run_one, specs))

    output = Path(args.output) if args.output else work_dir / "report.md"
    output.parent.mkdir(parents=True, exist_ok=True)
    lines = [
        "# 多格式导入自动回归报告",
        "",
        f"- 运行编号：{run}",
        f"- 知识库：{args.kb_id}",
        f"- 文件目录：{work_dir}",
        "",
        "| 格式 | 文件 | 上传 | 解析 | 发布 | 问答 | 引用 | 结果 |",
        "|---|---|---|---|---|---|---:|---|",
    ]
    for item in results:
        ok = all(item[key] == "PASS" for key in ("upload", "parse", "publish", "qa"))
        lines.append(
            f"| {item['format']} | {item['file']} | {item['upload']} | {item['parse']} | "
            f"{item['publish']} | {item['qa']} | {item['citations']} | {'PASS' if ok else 'FAIL'} |"
        )
        if item["error"]:
            lines.append(f"  - 错误：{item['error']}")
    output.write_text("\n".join(lines) + "\n", encoding="utf-8")
    print(f"REPORT {output}")

    failed = [item for item in results if not all(item[k] == "PASS" for k in ("upload", "parse", "publish", "qa"))]
    return 1 if failed else 0


if __name__ == "__main__":
    sys.exit(main())
