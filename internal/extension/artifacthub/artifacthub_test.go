package artifacthub

import (
	"archive/zip"
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestGeneratorsProduceValidPDFDocxXlsx(t *testing.T) {
	md := "# 2026年第一季度生产质量总结报告\n\n## 一、核心结论\n本月外观不良率下降至 **0.32%**，飞边异常显著收敛。\n\n| 产线 | 合格率 | 负责人 |\n|---|---|---|\n| 一号线 | 99.7% | 张三 |\n| 二号线 | 99.5% | 李四 |\n\n- 继续加强首件检验\n- 每周复盘异常台账\n"

	// 1. 验证中文 PDF
	pdfBytes, err := RenderCJKPDF("2026年Q1质量报告", md)
	if err != nil {
		t.Fatalf("RenderCJKPDF failed: %v", err)
	}
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF-1.4")) || !bytes.Contains(pdfBytes, []byte("STSong-Light")) || !bytes.Contains(pdfBytes, []byte("%%EOF")) {
		t.Fatalf("invalid PDF structure, len=%d", len(pdfBytes))
	}

	// 2. 验证 Word .docx（ZIP + XML 可正常解包）
	docxBytes, err := RenderDocx("2026年Q1质量报告", md)
	if err != nil {
		t.Fatalf("RenderDocx failed: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(docxBytes), int64(len(docxBytes)))
	if err != nil || len(zr.File) < 3 {
		t.Fatalf("invalid docx zip: err=%v files=%d", err, len(zr.File))
	}

	// 3. 验证 Excel .xlsx（excelize 可回读）
	xlsxBytes, err := RenderXlsx("2026年Q1质量报告", md)
	if err != nil {
		t.Fatalf("RenderXlsx failed: %v", err)
	}
	xf, err := excelize.OpenReader(bytes.NewReader(xlsxBytes))
	if err != nil {
		t.Fatalf("open generated xlsx failed: %v", err)
	}
	defer xf.Close()
	val, _ := xf.GetCellValue("Sheet1", "A2")
	if val != "一号线" {
		t.Fatalf("expected Sheet1!A2=一号线, got %q", val)
	}
}

func TestAutoCaptureBotReplyAndFormatDetection(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	store := NewStore(db)
	store.baseDir = t.TempDir()
	SetGlobalStore(store)
	defer SetGlobalStore(nil)

	longReply := "# 供应链齐套料优化方案\n\n本方案围绕 ERP 齐套料分析、采购提前期预警与委外库存对齐三个核心环节展开，明确责任部门与交付节点，确保订单准时交付率提升至 98% 以上，并沉淀标准作业指导书供团队持续复用。"

	// 普通闲聊不沉淀
	if art := AutoCaptureBotReply(context.Background(), 1, "u1", "张三", "im_wecom", "s1", "闲聊", "m0", "你好", longReply); art != nil {
		t.Fatalf("expected greeting not to auto-capture, got %v", art)
	}

	// 要求生成 PDF 方案 -> 自动生成 .pdf 产物
	art := AutoCaptureBotReply(context.Background(), 1, "u1", "张三", "im_wecom", "s1", "企微会话", "m1", "帮我生成一份供应链齐套料优化方案 PDF", longReply)
	if art == nil {
		t.Fatalf("expected PDF artifact to be auto-captured")
	}
	if art.FileType != ".pdf" || !strings.HasSuffix(art.FileName, ".pdf") || art.FileSize == 0 {
		t.Fatalf("unexpected artifact metadata: %+v", art)
	}

	// 同 message_id 幂等不重复生成
	art2 := AutoCaptureBotReply(context.Background(), 1, "u1", "张三", "im_wecom", "s1", "企微会话", "m1", "帮我生成一份供应链齐套料优化方案 PDF", longReply)
	if art2 == nil || art2.ID != art.ID {
		t.Fatalf("expected idempotent capture for same message_id")
	}
}
