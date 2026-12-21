// Package artifacthub 提供不依赖外部沙盒的轻量级文档/PDF/Word/Excel 产物生成与自动沉淀能力。
// 覆盖 Web 对话、企微/IM 机器人以及前端一键导出，统一沉淀至「产物」页面供预览、下载与归档。
package artifacthub

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

// RenderArtifactBytes 根据目标格式（pdf / docx / xlsx / md）将 Markdown 内容渲染为真实可打开的文件字节。
func RenderArtifactBytes(format, title, markdown string) (data []byte, ext, mimeType string, err error) {
	f := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(format), "."))
	switch f {
	case "pdf":
		b, e := RenderCJKPDF(title, markdown)
		return b, ".pdf", "application/pdf", e
	case "docx", "doc", "word":
		b, e := RenderDocx(title, markdown)
		return b, ".docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", e
	case "xlsx", "xls", "excel":
		b, e := RenderXlsx(title, markdown)
		return b, ".xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", e
	default:
		b := RenderMarkdown(title, markdown)
		return b, ".md", "text/markdown; charset=utf-8", nil
	}
}

// RenderMarkdown 生成带标准标题头的 Markdown 文档字节。
func RenderMarkdown(title, markdown string) []byte {
	body := strings.TrimSpace(markdown)
	if title != "" && !strings.HasPrefix(body, "#") {
		body = fmt.Sprintf("# %s\n\n%s\n", title, body)
	} else {
		body += "\n"
	}
	return []byte(body)
}

// ---------------- 纯 Go CJK PDF 1.4 生成器（原生中文 STSong-Light + UniGB-UCS2-H） ----------------

type pdfLine struct {
	text     string
	fontSize float64
	spaceTop float64
	isRule   bool
}

// RenderCJKPDF 生成标准 PDF 1.4 文件，采用 PDF 规范内置的 Adobe-GB1 (UniGB-UCS2-H / STSong-Light)
// 编码，零外部字体/浏览器依赖，Chrome/Edge/Acrobat/WPS/pdf.js 均可直接高清渲染简体中文与英文。
func RenderCJKPDF(title, markdown string) ([]byte, error) {
	const (
		pageW      = 595.28 // A4 pt
		pageH      = 841.89
		marginX    = 48.0
		marginTop  = 54.0
		marginBot  = 54.0
		contentW   = pageW - marginX*2
	)

	lines := buildPDFLines(title, markdown, contentW)
	if len(lines) == 0 {
		lines = []pdfLine{{text: title, fontSize: 16}}
	}

	// 自动分页
	var pages [][]pdfLine
	var curPage []pdfLine
	y := pageH - marginTop
	for _, ln := range lines {
		lineH := ln.fontSize*1.55 + ln.spaceTop
		if ln.isRule {
			lineH = 12
		}
		if y-lineH < marginBot && len(curPage) > 0 {
			pages = append(pages, curPage)
			curPage = nil
			y = pageH - marginTop
		}
		curPage = append(curPage, ln)
		y -= lineH
	}
	if len(curPage) > 0 {
		pages = append(pages, curPage)
	}

	// 组装 PDF 对象：
	// 1: Catalog
	// 2: Pages
	// 3: Type0 CJK Font (STSong-Light + UniGB-UCS2-H)
	// 4: Descendant CIDFontType0
	// 5: FontDescriptor
	// 6..: 每页 (Page obj + Content stream obj)
	var objs []string
	// 占位 1..5
	objs = append(objs, "", "", "", "", "")

	pageObjNums := make([]int, 0, len(pages))
	for pIdx, pLines := range pages {
		var stream bytes.Buffer
		curY := pageH - marginTop
		for _, ln := range pLines {
			if ln.isRule {
				curY -= 6
				fmt.Fprintf(&stream, "0.82 0.85 0.88 RG 0.8 w %.2f %.2f m %.2f %.2f l S\n",
					marginX, curY, pageW-marginX, curY)
				curY -= 6
				continue
			}
			curY -= ln.spaceTop
			curY -= ln.fontSize * 1.2
			fmt.Fprintf(&stream, "BT /F1 %.2f Tf 0.12 0.14 0.18 rg %.2f %.2f Td <%s> Tj ET\n",
				ln.fontSize, marginX, curY, encodeUTF16BEHex(ln.text))
			curY -= ln.fontSize * 0.35
		}
		// 页脚：时间 + 页码
		footer := fmt.Sprintf("InfoHub 产物  |  %s  |  第 %d / %d 页",
			time.Now().Format("2006-01-02 15:04"), pIdx+1, len(pages))
		fmt.Fprintf(&stream, "BT /F1 9 Tf 0.50 0.54 0.58 rg %.2f %.2f Td <%s> Tj ET\n",
			marginX, 26.0, encodeUTF16BEHex(footer))

		streamBytes := stream.Bytes()
		contentObjNum := len(objs) + 1
		objs = append(objs, fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(streamBytes), string(streamBytes)))

		pageObjNum := len(objs) + 1
		pageObjNums = append(pageObjNums, pageObjNum)
		objs = append(objs, fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.2f %.2f] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>",
			pageW, pageH, contentObjNum,
		))
	}

	kids := make([]string, 0, len(pageObjNums))
	for _, n := range pageObjNums {
		kids = append(kids, fmt.Sprintf("%d 0 R", n))
	}

	objs[0] = "<< /Type /Catalog /Pages 2 0 R >>"
	objs[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pageObjNums))
	objs[2] = "<< /Type /Font /Subtype /Type0 /BaseFont /STSong-Light-UniGB-UCS2-H /Encoding /UniGB-UCS2-H /DescendantFonts [4 0 R] >>"
	objs[3] = "<< /Type /Font /Subtype /CIDFontType0 /BaseFont /STSong-Light /CIDSystemInfo << /Registry (Adobe) /Ordering (GB1) /Supplement 2 >> /FontDescriptor 5 0 R /DW 1000 /W [1 95 500] >>"
	objs[4] = "<< /Type /FontDescriptor /FontName /STSong-Light /Flags 4 /FontBBox [-250 -250 1000 1000] /ItalicAngle 0 /Ascent 880 /Descent -120 /CapHeight 700 /StemV 80 >>"

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")
	offsets := make([]int, len(objs)+1)
	for i, obj := range objs {
		offsets[i+1] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xrefOffset := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", len(objs)+1)
	buf.WriteString("0000000000 65535 f \n")
	for i := 1; i <= len(objs); i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xrefOffset)
	return buf.Bytes(), nil
}

func encodeUTF16BEHex(s string) string {
	var b strings.Builder
	b.Grow(len(s) * 4)
	for _, r := range s {
		if r > 0xFFFF {
			// 超出 BMP 的表情符号转为占位符，避免破坏 UCS2 编码
			r = ' '
		}
		fmt.Fprintf(&b, "%04X", uint16(r))
	}
	return b.String()
}

func buildPDFLines(title, markdown string, maxWidthPt float64) []pdfLine {
	var out []pdfLine
	if t := strings.TrimSpace(title); t != "" {
		for _, wrapped := range wrapVisualText(t, 18, maxWidthPt) {
			out = append(out, pdfLine{text: wrapped, fontSize: 18, spaceTop: 4})
		}
		out = append(out, pdfLine{isRule: true})
	}

	rawLines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	inCodeBlock := false
	for _, raw := range rawLines {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "```") {
			inCodeBlock = !inCodeBlock
			continue
		}
		if trimmed == "" {
			out = append(out, pdfLine{text: " ", fontSize: 6})
			continue
		}
		if trimmed == "---" || trimmed == "***" {
			out = append(out, pdfLine{isRule: true})
			continue
		}
		fontSize := 11.0
		spaceTop := 1.0
		clean := trimmed
		if !inCodeBlock {
			switch {
			case strings.HasPrefix(trimmed, "### "):
				fontSize = 13
				spaceTop = 6
				clean = stripInlineMD(strings.TrimPrefix(trimmed, "### "))
			case strings.HasPrefix(trimmed, "## "):
				fontSize = 14.5
				spaceTop = 8
				clean = stripInlineMD(strings.TrimPrefix(trimmed, "## "))
			case strings.HasPrefix(trimmed, "# "):
				fontSize = 16
				spaceTop = 10
				clean = stripInlineMD(strings.TrimPrefix(trimmed, "# "))
			case strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* "):
				clean = "• " + stripInlineMD(trimmed[2:])
			case strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|"):
				if isMarkdownTableSep(trimmed) {
					continue
				}
				cells := splitMarkdownRow(trimmed)
				clean = strings.Join(cells, "   |   ")
				fontSize = 10
			default:
				clean = stripInlineMD(trimmed)
			}
		} else {
			fontSize = 9.5
		}
		for idx, w := range wrapVisualText(clean, fontSize, maxWidthPt) {
			st := 0.0
			if idx == 0 {
				st = spaceTop
			}
			out = append(out, pdfLine{text: w, fontSize: fontSize, spaceTop: st})
		}
	}
	return out
}

func wrapVisualText(text string, fontSize, maxWidthPt float64) []string {
	if text == "" {
		return []string{" "}
	}
	var lines []string
	var cur strings.Builder
	curW := 0.0
	for _, r := range text {
		rw := fontSize
		if r < 128 {
			rw = fontSize * 0.54
		}
		if curW+rw > maxWidthPt && cur.Len() > 0 {
			lines = append(lines, cur.String())
			cur.Reset()
			curW = 0
		}
		cur.WriteRune(r)
		curW += rw
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

// ---------------- 纯 Go 标准 Word (.docx) 生成器 ----------------

// RenderDocx 生成标准 OOXML .docx 文档，原生支持中文标题、段落、项目符号与 Markdown 表格。
func RenderDocx(title, markdown string) ([]byte, error) {
	var bodyXML strings.Builder
	if t := strings.TrimSpace(title); t != "" {
		writeDocxParagraph(&bodyXML, t, 32, true)
	}

	rawLines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	for i := 0; i < len(rawLines); i++ {
		trimmed := strings.TrimSpace(rawLines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "```") {
			continue
		}
		// 识别 Markdown 表格块
		if strings.HasPrefix(trimmed, "|") && strings.HasSuffix(trimmed, "|") {
			var tableRows [][]string
			for i < len(rawLines) {
				lt := strings.TrimSpace(rawLines[i])
				if !strings.HasPrefix(lt, "|") || !strings.HasSuffix(lt, "|") {
					i--
					break
				}
				if !isMarkdownTableSep(lt) {
					tableRows = append(tableRows, splitMarkdownRow(lt))
				}
				i++
			}
			if len(tableRows) > 0 {
				writeDocxTable(&bodyXML, tableRows)
			}
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "### "):
			writeDocxParagraph(&bodyXML, stripInlineMD(trimmed[4:]), 24, true)
		case strings.HasPrefix(trimmed, "## "):
			writeDocxParagraph(&bodyXML, stripInlineMD(trimmed[3:]), 28, true)
		case strings.HasPrefix(trimmed, "# "):
			writeDocxParagraph(&bodyXML, stripInlineMD(trimmed[2:]), 32, true)
		case strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* "):
			writeDocxParagraph(&bodyXML, "• "+stripInlineMD(trimmed[2:]), 21, false)
		default:
			writeDocxParagraph(&bodyXML, stripInlineMD(trimmed), 21, false)
		}
	}

	docXML := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
		`<w:body>` + bodyXML.String() +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/></w:sectPr>` +
		`</w:body></w:document>`

	contentTypes := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
		`</Types>`

	rootRels := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
		`</Relationships>`

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := map[string]string{
		"[Content_Types].xml": contentTypes,
		"_rels/.rels":         rootRels,
		"word/document.xml":   docXML,
	}
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(content)); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func xmlEscapeString(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func writeDocxParagraph(b *strings.Builder, text string, halfPt int, bold bool) {
	b.WriteString(`<w:p><w:pPr><w:spacing w:before="80" w:after="100"/></w:pPr><w:r><w:rPr>`)
	b.WriteString(`<w:rFonts w:ascii="Calibri" w:eastAsia="Microsoft YaHei" w:hAnsi="Calibri"/>`)
	if bold {
		b.WriteString(`<w:b/>`)
	}
	fmt.Fprintf(b, `<w:sz w:val="%d"/><w:szCs w:val="%d"/>`, halfPt, halfPt)
	b.WriteString(`</w:rPr><w:t xml:space="preserve">`)
	b.WriteString(xmlEscapeString(text))
	b.WriteString(`</w:t></w:r></w:p>`)
}

func writeDocxTable(b *strings.Builder, rows [][]string) {
	b.WriteString(`<w:tbl><w:tblPr><w:tblBorders>` +
		`<w:top w:val="single" w:sz="4" w:color="CCCCCC"/>` +
		`<w:left w:val="single" w:sz="4" w:color="CCCCCC"/>` +
		`<w:bottom w:val="single" w:sz="4" w:color="CCCCCC"/>` +
		`<w:right w:val="single" w:sz="4" w:color="CCCCCC"/>` +
		`<w:insideH w:val="single" w:sz="4" w:color="DDDDDD"/>` +
		`<w:insideV w:val="single" w:sz="4" w:color="DDDDDD"/>` +
		`</w:tblBorders></w:tblPr>`)
	for rIdx, row := range rows {
		b.WriteString(`<w:tr>`)
		for _, cell := range row {
			b.WriteString(`<w:tc>`)
			writeDocxParagraph(b, cell, 19, rIdx == 0)
			b.WriteString(`</w:tc>`)
		}
		b.WriteString(`</w:tr>`)
	}
	b.WriteString(`</w:tbl>`)
}

// ---------------- Excel (.xlsx) 生成器（复用 excelize/v2） ----------------

// RenderXlsx 将 Markdown 表格（或结构化内容）渲染为标准 .xlsx 电子表格。
func RenderXlsx(title, markdown string) ([]byte, error) {
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()
	sheet := "Sheet1"

	headerStyle, _ := f.NewStyle(&excelize.Style{
		Font: &excelize.Font{Bold: true, Size: 11},
		Fill: excelize.Fill{Type: "pattern", Color: []string{"E8F5EE"}, Pattern: 1},
	})

	// 优先提取 Markdown 表格
	var tableRows [][]string
	for _, raw := range strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n") {
		lt := strings.TrimSpace(raw)
		if strings.HasPrefix(lt, "|") && strings.HasSuffix(lt, "|") && !isMarkdownTableSep(lt) {
			tableRows = append(tableRows, splitMarkdownRow(lt))
		}
	}

	if len(tableRows) > 0 {
		for rIdx, row := range tableRows {
			for cIdx, val := range row {
				cell, _ := excelize.CoordinatesToCellName(cIdx+1, rIdx+1)
				_ = f.SetCellValue(sheet, cell, val)
				if rIdx == 0 && headerStyle > 0 {
					_ = f.SetCellStyle(sheet, cell, cell, headerStyle)
				}
			}
		}
	} else {
		rowNum := 1
		if t := strings.TrimSpace(title); t != "" {
			_ = f.SetCellValue(sheet, "A1", t)
			if headerStyle > 0 {
				_ = f.SetCellStyle(sheet, "A1", "A1", headerStyle)
			}
			rowNum = 2
		}
		for _, raw := range strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n") {
			lt := strings.TrimSpace(raw)
			if lt == "" {
				continue
			}
			cell, _ := excelize.CoordinatesToCellName(1, rowNum)
			_ = f.SetCellValue(sheet, cell, stripInlineMD(lt))
			rowNum++
		}
	}
	_ = f.SetColWidth(sheet, "A", "H", 24)

	var buf bytes.Buffer
	if err := f.Write(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ---------------- Markdown 工具函数 ----------------

func stripInlineMD(s string) string {
	r := strings.NewReplacer("**", "", "__", "", "`", "", "~~", "")
	s = r.Replace(s)
	return strings.TrimSpace(s)
}

func isMarkdownTableSep(line string) bool {
	trimmed := strings.Trim(line, "| ")
	if trimmed == "" {
		return false
	}
	for _, ch := range trimmed {
		if ch != '-' && ch != ':' && ch != '|' && ch != ' ' {
			return false
		}
	}
	return true
}

func splitMarkdownRow(line string) []string {
	inner := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(line), "|"), "|")
	parts := strings.Split(inner, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		out = append(out, stripInlineMD(p))
	}
	return out
}

func sanitizeFileNameBase(name string) string {
	s := strings.TrimSpace(name)
	replacer := strings.NewReplacer(
		"/", "-", "\\", "-", ":", "-", "*", "", "?", "",
		"\"", "", "<", "", ">", "", "|", "-", "\n", " ", "\r", "", "\t", " ",
	)
	s = strings.TrimSpace(replacer.Replace(s))
	// 去除常见扩展名后缀避免重复拼接
	for _, ext := range []string{".pdf", ".docx", ".doc", ".xlsx", ".xls", ".md", ".txt"} {
		if strings.HasSuffix(strings.ToLower(s), ext) {
			s = strings.TrimSpace(s[:len(s)-len(ext)])
		}
	}
	if s == "" {
		s = "AI生成文档_" + time.Now().Format("20060102_1504")
	}
	if utf8.RuneCountInString(s) > 42 {
		runes := []rune(s)
		s = strings.TrimSpace(string(runes[:42]))
	}
	return s
}
