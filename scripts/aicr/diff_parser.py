"""Unified diff 解析器（零外部依赖）。"""

from __future__ import annotations

import re
from dataclasses import dataclass, field
from typing import List


_DIFF_HEADER_RE = re.compile(r"^diff --git a/(.+?) b/(.+)$")
_HUNK_RE = re.compile(r"^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@")


@dataclass
class AddedLine:
    line_no: int
    content: str


@dataclass
class FileDiff:
    path: str
    added_lines: List[AddedLine] = field(default_factory=list)
    hunks_text: List[str] = field(default_factory=list)


def parse_unified_diff(diff_text: str) -> List[FileDiff]:
    """解析 unified diff，返回每个变更文件及其新增行（带目标文件精确行号）。"""
    files: List[FileDiff] = []
    current: FileDiff | None = None
    new_line_no = 0
    in_hunk = False

    for raw_line in diff_text.splitlines():
        header_match = _DIFF_HEADER_RE.match(raw_line)
        if header_match:
            new_path = header_match.group(2).strip()
            current = FileDiff(path=new_path)
            files.append(current)
            in_hunk = False
            continue

        if current is None:
            continue

        if raw_line.startswith("+++ b/"):
            current.path = raw_line[6:].strip()
            continue
        if raw_line.startswith("+++ /dev/null"):
            # 删除的文件不扫描新增行
            files.pop()
            current = None
            in_hunk = False
            continue

        hunk_match = _HUNK_RE.match(raw_line)
        if hunk_match:
            new_line_no = int(hunk_match.group(1))
            in_hunk = True
            current.hunks_text.append(raw_line)
            continue

        if not in_hunk:
            continue

        if raw_line.startswith("+") and not raw_line.startswith("+++"):
            content = raw_line[1:]
            current.added_lines.append(AddedLine(line_no=new_line_no, content=content))
            current.hunks_text.append(raw_line)
            new_line_no += 1
        elif raw_line.startswith("-") and not raw_line.startswith("---"):
            current.hunks_text.append(raw_line)
        elif raw_line.startswith("\\"):
            # "\ No newline at end of file"
            continue
        else:
            current.hunks_text.append(raw_line)
            new_line_no += 1

    return files
