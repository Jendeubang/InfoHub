package wecomsync

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// DefaultWemeetAPIBase 为腾讯会议商业版 / 企业版官方 REST API 网关域名。
	DefaultWemeetAPIBase = "https://api.meeting.qq.com"

	// 腾讯会议 /v1/records 接口单次查询跨度上限为 31 天，按 30 天切窗避免边界越界。
	wemeetMaxWindowSeconds = 30 * 24 * 3600
	wemeetMaxPages         = 20
	wemeetMaxTranscriptPgs = 30
)

// WemeetCredential 保存租户级腾讯会议商业版/企业版 REST API 凭证。
// SecretKey 与 WebhookAESKey 在入库前均使用 utils.EncryptAESGCM（SYSTEM_AES_KEY）加密。
type WemeetCredential struct {
	TenantID       uint64    `json:"tenant_id" gorm:"column:tenant_id;primaryKey"`
	AppID          string    `json:"app_id" gorm:"column:app_id;size:128"`
	SdkID          string    `json:"sdk_id" gorm:"column:sdk_id;size:128"`
	SecretID       string    `json:"secret_id" gorm:"column:secret_id;size:128"`
	SecretKey      string    `json:"-" gorm:"column:secret_key;type:text"`
	OperatorID     string    `json:"operator_id" gorm:"column:operator_id;size:128"`
	OperatorIDType int       `json:"operator_id_type" gorm:"column:operator_id_type;default:1"`
	APIBase        string    `json:"api_base" gorm:"column:api_base;size:255"`
	WebhookToken   string    `json:"webhook_token" gorm:"column:webhook_token;size:128"`
	WebhookAESKey  string    `json:"-" gorm:"column:webhook_aes_key;type:text"`
	UpdatedBy      string    `json:"updated_by" gorm:"column:updated_by;size:64"`
	UpdatedAt      time.Time `json:"updated_at" gorm:"column:updated_at"`
}

func (WemeetCredential) TableName() string { return "wemeet_credentials" }

// WemeetCredentialView 对前端返回的脱敏视图（绝不回传明文 SecretKey / WebhookAESKey）。
type WemeetCredentialView struct {
	Configured       bool       `json:"configured"`
	Source           string     `json:"source"` // db | env | none
	AppID            string     `json:"app_id"`
	SdkID            string     `json:"sdk_id"`
	SecretID         string     `json:"secret_id"`
	HasSecretKey     bool       `json:"has_secret_key"`
	OperatorID       string     `json:"operator_id"`
	OperatorIDType   int        `json:"operator_id_type"`
	APIBase          string     `json:"api_base"`
	WebhookToken     string     `json:"webhook_token"`
	HasWebhookAESKey bool       `json:"has_webhook_aes_key"`
	UpdatedBy        string     `json:"updated_by,omitempty"`
	UpdatedAt        *time.Time `json:"updated_at,omitempty"`
}

// UpsertWemeetCredentialRequest 前端保存腾讯会议凭证请求体。
type UpsertWemeetCredentialRequest struct {
	AppID          string `json:"app_id" binding:"required"`
	SdkID          string `json:"sdk_id"`
	SecretID       string `json:"secret_id" binding:"required"`
	SecretKey      string `json:"secret_key"`
	OperatorID     string `json:"operator_id"`
	OperatorIDType int    `json:"operator_id_type"`
	APIBase        string `json:"api_base"`
	WebhookToken   string `json:"webhook_token"`
	WebhookAESKey  string `json:"webhook_aes_key"`
}

// WemeetTestResult 连通性测试响应。
type WemeetTestResult struct {
	OK              bool   `json:"ok"`
	APIBase         string `json:"api_base"`
	TotalRecords24h int    `json:"total_records_24h"`
	Message         string `json:"message"`
}

// ValidateWemeetAPIBase 严格限制腾讯会议 api_base 只能指向官方 HTTPS 域名或显式白名单，防范 SSRF。
func ValidateWemeetAPIBase(raw string) error {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return nil
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return fmt.Errorf("无效的腾讯会议 API 地址")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("腾讯会议 API 地址必须使用 https 协议")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("腾讯会议 API 地址不允许携带凭证、查询参数或锚点")
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if net.ParseIP(host) != nil {
		return fmt.Errorf("腾讯会议 API 地址不允许使用 IP 地址")
	}
	if host == "api.meeting.qq.com" || strings.HasSuffix(host, ".meeting.qq.com") {
		return nil
	}
	for _, extra := range strings.Split(os.Getenv("WEMEET_ALLOWED_HOSTS"), ",") {
		if h := strings.ToLower(strings.TrimSpace(extra)); h != "" && host == h {
			return nil
		}
	}
	return fmt.Errorf("腾讯会议 API 域名不在官方白名单内: %s", host)
}

// EffectiveAPIBase 返回去除尾斜杠的 API 地址。
func (c WemeetCredential) EffectiveAPIBase() string {
	b := strings.TrimRight(strings.TrimSpace(c.APIBase), "/")
	if b == "" {
		return DefaultWemeetAPIBase
	}
	return b
}

// EffectiveOperatorIDType 返回合法操作者 ID 类型（默认 1 = 企业内 userid）。
func (c WemeetCredential) EffectiveOperatorIDType() int {
	if c.OperatorIDType == 2 {
		return 2
	}
	return 1
}

// IsReady 检查凭证是否完整可用。
func (c WemeetCredential) IsReady() bool {
	return strings.TrimSpace(c.AppID) != "" &&
		strings.TrimSpace(c.SecretID) != "" &&
		strings.TrimSpace(c.SecretKey) != ""
}

// WemeetCredentialFromEnv 从环境变量加载兜底腾讯会议凭证。
func WemeetCredentialFromEnv() *WemeetCredential {
	appID := strings.TrimSpace(os.Getenv("WEMEET_APP_ID"))
	secretID := strings.TrimSpace(os.Getenv("WEMEET_SECRET_ID"))
	secretKey := strings.TrimSpace(os.Getenv("WEMEET_SECRET_KEY"))
	if appID == "" && secretID == "" && secretKey == "" {
		return nil
	}
	opType := 1
	if raw := strings.TrimSpace(os.Getenv("WEMEET_OPERATOR_ID_TYPE")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && (parsed == 1 || parsed == 2) {
			opType = parsed
		}
	}
	return &WemeetCredential{
		AppID:          appID,
		SdkID:          strings.TrimSpace(os.Getenv("WEMEET_SDK_ID")),
		SecretID:       secretID,
		SecretKey:      secretKey,
		OperatorID:     strings.TrimSpace(os.Getenv("WEMEET_OPERATOR_ID")),
		OperatorIDType: opType,
		APIBase:        strings.TrimSpace(os.Getenv("WEMEET_API_BASE")),
		WebhookToken:   strings.TrimSpace(os.Getenv("WEMEET_WEBHOOK_TOKEN")),
		WebhookAESKey:  strings.TrimSpace(os.Getenv("WEMEET_WEBHOOK_ENCODING_AES_KEY")),
	}
}

// SignWemeetRequest 按照腾讯会议商业版/企业版 OpenAPI v1 规范计算 X-TC-Signature：
//
//	headerString = "X-TC-Key=<SecretID>&X-TC-Nonce=<Nonce>&X-TC-Timestamp=<Timestamp>"
//	stringToSign = "<METHOD>\n<headerString>\n<RequestURI>\n<RequestBody>"
//	hexSig       = hex(HMAC-SHA256(SecretKey, stringToSign))
//	signature    = base64(hexSig)
func SignWemeetRequest(secretKey, secretID, method, requestURI, body, nonce, timestamp string) string {
	headerString := fmt.Sprintf("X-TC-Key=%s&X-TC-Nonce=%s&X-TC-Timestamp=%s", secretID, nonce, timestamp)
	stringToSign := fmt.Sprintf("%s\n%s\n%s\n%s", strings.ToUpper(strings.TrimSpace(method)), headerString, requestURI, body)
	mac := hmac.New(sha256.New, []byte(secretKey))
	mac.Write([]byte(stringToSign))
	hexDigest := hex.EncodeToString(mac.Sum(nil))
	return base64.StdEncoding.EncodeToString([]byte(hexDigest))
}

// WemeetClient 封装腾讯会议商业版/企业版 REST API 客户端。
type WemeetClient struct {
	cred               WemeetCredential
	client             *http.Client
	nowFn              func() time.Time
	skipBaseValidation bool
}

func NewWemeetClient(cred WemeetCredential) *WemeetClient {
	return &WemeetClient{
		cred: cred,
		client: &http.Client{
			Timeout: 45 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return errors.New("腾讯会议客户端禁止跨地址重定向")
			},
		},
		nowFn: time.Now,
	}
}

func randomWemeetNonce() string {
	n, err := rand.Int(rand.Reader, big.NewInt(900000000))
	if err != nil {
		return strconv.FormatInt(time.Now().UnixNano()%900000000+100000, 10)
	}
	return strconv.FormatInt(n.Int64()+100000, 10)
}

type wemeetAPIError struct {
	ErrorInfo struct {
		ErrorCode    int    `json:"error_code"`
		NewErrorCode int    `json:"new_error_code"`
		Message      string `json:"message"`
	} `json:"error_info"`
}

func (c *WemeetClient) doGET(ctx context.Context, requestURI string, out any) error {
	if !c.cred.IsReady() {
		return errors.New("腾讯会议凭证未配置完整（需要 AppId、SecretId、SecretKey）")
	}
	if !c.skipBaseValidation {
		if err := ValidateWemeetAPIBase(c.cred.EffectiveAPIBase()); err != nil {
			return err
		}
	}
	fullURL := c.cred.EffectiveAPIBase() + requestURI
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return err
	}
	ts := strconv.FormatInt(c.nowFn().Unix(), 10)
	nonce := randomWemeetNonce()
	sig := SignWemeetRequest(c.cred.SecretKey, c.cred.SecretID, http.MethodGet, requestURI, "", nonce, ts)

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("AppId", strings.TrimSpace(c.cred.AppID))
	if sdk := strings.TrimSpace(c.cred.SdkID); sdk != "" {
		req.Header.Set("SdkId", sdk)
	}
	req.Header.Set("X-TC-Key", strings.TrimSpace(c.cred.SecretID))
	req.Header.Set("X-TC-Timestamp", ts)
	req.Header.Set("X-TC-Nonce", nonce)
	req.Header.Set("X-TC-Signature", sig)
	req.Header.Set("X-TC-Registered", "1")

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("调用腾讯会议接口 %s 失败: %w", requestURI, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr wemeetAPIError
		if json.Unmarshal(raw, &apiErr) == nil && apiErr.ErrorInfo.Message != "" {
			code := apiErr.ErrorInfo.ErrorCode
			if apiErr.ErrorInfo.NewErrorCode != 0 {
				code = apiErr.ErrorInfo.NewErrorCode
			}
			return fmt.Errorf("腾讯会议 API 错误 (HTTP %d, code=%d): %s", resp.StatusCode, code, apiErr.ErrorInfo.Message)
		}
		return fmt.Errorf("腾讯会议 API 返回异常状态 %d: %s", resp.StatusCode, string(raw[:minInt(len(raw), 300)]))
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("解析腾讯会议响应失败: %w", err)
		}
	}
	return nil
}

// --- 腾讯会议云录制列表、转写详情与下载地址数据结构 ---

type wemeetRecordsResp struct {
	TotalCount     int                   `json:"total_count"`
	CurrentSize    int                   `json:"current_size"`
	CurrentPage    int                   `json:"current_page"`
	TotalPage      int                   `json:"total_page"`
	RecordMeetings []wemeetRecordMeeting `json:"record_meetings"`
}

type wemeetRecordMeeting struct {
	MeetingRecordID string             `json:"meeting_record_id"`
	MeetingID       string             `json:"meeting_id"`
	MeetingCode     string             `json:"meeting_code"`
	Subject         string             `json:"subject"`
	HostUserID      string             `json:"host_user_id"`
	MediaStartTime  int64              `json:"media_start_time"` // 毫秒时间戳
	State           int                `json:"state"`            // 3=录制完成
	RecordFiles     []wemeetRecordFile `json:"record_files"`
}

type wemeetRecordFile struct {
	RecordFileID    string `json:"record_file_id"`
	RecordStartTime int64  `json:"record_start_time"`
	RecordEndTime   int64  `json:"record_end_time"`
	RecordSize      int64  `json:"record_size"`
	SharingState    int    `json:"sharing_state"`
	AllowDownload   bool   `json:"allow_download"`
}

type wemeetTranscriptDetailsResp struct {
	Minutes struct {
		Keywords   []string `json:"keywords"`
		Summary    string   `json:"summary"`
		Chapters   []struct {
			Title   string `json:"title"`
			Summary string `json:"summary"`
		} `json:"chapters"`
		Todos []struct {
			Title    string `json:"title"`
			Content  string `json:"content"`
			Assignee string `json:"assignee"`
		} `json:"todos"`
		Paragraphs []wemeetTranscriptParagraph `json:"paragraphs"`
	} `json:"minutes"`
	Paragraphs []wemeetTranscriptParagraph `json:"paragraphs"`
	More       bool                        `json:"more"`
	NextPID    string                      `json:"next_pid"`
}

type wemeetTranscriptParagraph struct {
	PID         string `json:"pid"`
	StartTime   int64  `json:"start_time"` // 毫秒
	EndTime     int64  `json:"end_time"`
	SpeakerInfo struct {
		UserID   string `json:"userid"`
		Username string `json:"username"`
	} `json:"speaker_info"`
	Sentences []struct {
		SID       string `json:"sid"`
		StartTime int64  `json:"start_time"`
		EndTime   int64  `json:"end_time"`
		Text      string `json:"text"`
		Words     []struct {
			Text string `json:"text"`
		} `json:"words"`
	} `json:"sentences"`
	Text string `json:"text"`
}

type wemeetAddressResp struct {
	RecordFileID string `json:"record_file_id"`
	MeetingID    string `json:"meeting_id"`
	MeetingSummary []struct {
		DownloadAddress string `json:"download_address"`
		FileType        string `json:"file_type"`
	} `json:"meeting_summary"`
	AIMeetingTranscripts []struct {
		DownloadAddress string `json:"download_address"`
		FileType        string `json:"file_type"`
	} `json:"ai_meeting_transcripts"`
	AudioAddress string `json:"audio_address"`
}

// TestConnection 校验当前腾讯会议商业版/企业版凭证能否正常调通 /v1/records。
func (c *WemeetClient) TestConnection(ctx context.Context) (*WemeetTestResult, error) {
	now := c.nowFn().Unix()
	start := now - 24*3600
	resp, err := c.listRecordsPage(ctx, start, now, 1, 1, c.cred.OperatorID)
	if err != nil {
		return nil, err
	}
	return &WemeetTestResult{
		OK:              true,
		APIBase:         c.cred.EffectiveAPIBase(),
		TotalRecords24h: resp.TotalCount,
		Message:         fmt.Sprintf("连通成功，近 24 小时可访问云录制 %d 条", resp.TotalCount),
	}, nil
}

func (c *WemeetClient) listRecordsPage(ctx context.Context, startSec, endSec int64, page, pageSize int, operatorOverride string) (*wemeetRecordsResp, error) {
	q := url.Values{}
	q.Set("start_time", strconv.FormatInt(startSec, 10))
	q.Set("end_time", strconv.FormatInt(endSec, 10))
	q.Set("page", strconv.Itoa(page))
	q.Set("page_size", strconv.Itoa(pageSize))
	op := strings.TrimSpace(operatorOverride)
	if op == "" {
		op = strings.TrimSpace(c.cred.OperatorID)
	}
	if op != "" {
		q.Set("operator_id", op)
		q.Set("operator_id_type", strconv.Itoa(c.cred.EffectiveOperatorIDType()))
		q.Set("userid", op)
	}
	uri := "/v1/records?" + q.Encode()
	var resp wemeetRecordsResp
	if err := c.doGET(ctx, uri, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// FetchRecordings 按回溯小时数拉取腾讯会议云录制、AI 智能纪要与发言转写全文，输出标准化 Markdown 文档列表。
// operatorOverride 允许策略级按指定主持人/操作者过滤（留空使用租户凭证默认操作者或全企业范围）。
func (c *WemeetClient) FetchRecordings(ctx context.Context, lookbackHours int, operatorOverride string) ([]WorkspaceDocument, error) {
	if !c.cred.IsReady() {
		return nil, errors.New("腾讯会议凭证未配置，请先在「腾讯会议凭证配置」中填写 AppId / SecretId / SecretKey")
	}
	if lookbackHours <= 0 {
		lookbackHours = 72
	}
	if lookbackHours > 720 {
		lookbackHours = 720
	}

	endSec := c.nowFn().Unix()
	startSec := endSec - int64(lookbackHours)*3600

	seenFiles := make(map[string]struct{})
	var docs []WorkspaceDocument

	// 按 ≤ 30 天切窗，确保满足腾讯会议 /v1/records 最大 31 天跨度限制。
	for winStart := startSec; winStart < endSec; winStart += wemeetMaxWindowSeconds {
		winEnd := winStart + wemeetMaxWindowSeconds
		if winEnd > endSec {
			winEnd = endSec
		}
		for page := 1; page <= wemeetMaxPages; page++ {
			listResp, err := c.listRecordsPage(ctx, winStart, winEnd, page, 20, operatorOverride)
			if err != nil {
				return nil, err
			}
			for _, m := range listResp.RecordMeetings {
				for _, rf := range m.RecordFiles {
					if strings.TrimSpace(rf.RecordFileID) == "" {
						continue
					}
					key := m.MeetingID + ":" + rf.RecordFileID
					if _, dup := seenFiles[key]; dup {
						continue
					}
					seenFiles[key] = struct{}{}

					doc, ok := c.buildMeetingDocument(ctx, m, rf, operatorOverride)
					if ok {
						docs = append(docs, doc)
					}
				}
			}
			if listResp.TotalPage == 0 || page >= listResp.TotalPage || len(listResp.RecordMeetings) == 0 {
				break
			}
		}
	}

	return docs, nil
}

func (c *WemeetClient) buildMeetingDocument(
	ctx context.Context,
	m wemeetRecordMeeting,
	rf wemeetRecordFile,
	operatorOverride string,
) (WorkspaceDocument, bool) {
	op := strings.TrimSpace(operatorOverride)
	if op == "" {
		op = strings.TrimSpace(c.cred.OperatorID)
	}
	if op == "" {
		op = strings.TrimSpace(m.HostUserID)
	}

	// Stage 1: 官方智能纪要与逐字稿接口 /v1/records/transcripts/details
	summaryText, chapters, keywords, todos, transcriptLines := c.fetchTranscriptDetails(ctx, m.MeetingID, rf.RecordFileID, op)

	// Stage 2: 若 Stage 1 未拿到内容，回退查 /v1/addresses/{record_file_id} 拉取纪要/转写下载链接
	fallbackSummary := ""
	fallbackTranscript := ""
	if summaryText == "" && len(transcriptLines) == 0 {
		fallbackSummary, fallbackTranscript = c.fetchFallbackAddresses(ctx, rf.RecordFileID, op)
	}

	if summaryText == "" && len(chapters) == 0 && len(todos) == 0 && len(transcriptLines) == 0 && fallbackSummary == "" && fallbackTranscript == "" {
		// 该录制尚未生成转写或纪要，跳过待下次轮询再采
		return WorkspaceDocument{}, false
	}

	subject := strings.TrimSpace(m.Subject)
	if subject == "" {
		subject = "腾讯会议_" + m.MeetingCode
	}
	startMs := rf.RecordStartTime
	if startMs <= 0 {
		startMs = m.MediaStartTime
	}
	startTimeStr := ""
	datePrefix := ""
	if startMs > 0 {
		// 兼容秒级或毫秒级时间戳
		var t time.Time
		if startMs > 1e12 {
			t = time.UnixMilli(startMs).In(time.FixedZone("CST", 8*3600))
		} else {
			t = time.Unix(startMs, 0).In(time.FixedZone("CST", 8*3600))
		}
		startTimeStr = t.Format("2006-01-02 15:04:05")
		datePrefix = t.Format("20060102") + "_"
	}

	var md strings.Builder
	md.WriteString("# " + subject + "\n\n")
	md.WriteString("- **来源平台**：腾讯会议（商业版/企业版）\n")
	if m.MeetingCode != "" {
		md.WriteString("- **会议号**：" + m.MeetingCode + "\n")
	}
	if startTimeStr != "" {
		md.WriteString("- **开始时间**：" + startTimeStr + "\n")
	}
	if rf.RecordStartTime > 0 && rf.RecordEndTime > rf.RecordStartTime {
		durMs := rf.RecordEndTime - rf.RecordStartTime
		if rf.RecordStartTime < 1e12 {
			durMs *= 1000
		}
		mins := durMs / 60000
		if mins > 0 {
			md.WriteString(fmt.Sprintf("- **录制时长**：约 %d 分钟\n", mins))
		}
	}
	if m.HostUserID != "" {
		md.WriteString("- **主持人 ID**：" + m.HostUserID + "\n")
	}
	md.WriteString("- **会议 ID**：`" + m.MeetingID + "`\n")
	md.WriteString("- **录制文件 ID**：`" + rf.RecordFileID + "`\n")

	if len(keywords) > 0 {
		md.WriteString("- **关键词**：" + strings.Join(keywords, "、") + "\n")
	}
	md.WriteString("\n")

	if summaryText != "" || len(chapters) > 0 || len(todos) > 0 || fallbackSummary != "" {
		md.WriteString("## 一、AI 智能纪要\n\n")
		if summaryText != "" {
			md.WriteString("### 核心摘要\n\n" + summaryText + "\n\n")
		} else if fallbackSummary != "" {
			md.WriteString(fallbackSummary + "\n\n")
		}
		if len(chapters) > 0 {
			md.WriteString("### 议题要点\n\n")
			for _, ch := range chapters {
				md.WriteString("- **" + ch[0] + "**：" + ch[1] + "\n")
			}
			md.WriteString("\n")
		}
		if len(todos) > 0 {
			md.WriteString("### 待办事项\n\n")
			for _, td := range todos {
				md.WriteString("- [ ] " + td + "\n")
			}
			md.WriteString("\n")
		}
	}

	if len(transcriptLines) > 0 || fallbackTranscript != "" {
		md.WriteString("## 二、发言转写全文\n\n")
		if len(transcriptLines) > 0 {
			for _, line := range transcriptLines {
				md.WriteString(line + "\n")
			}
		} else {
			md.WriteString(fallbackTranscript + "\n")
		}
	}

	fileName := sanitizeFilename(datePrefix + subject + ".md")
	return WorkspaceDocument{
		ExternalID: fmt.Sprintf("wemeet:%s:%s", m.MeetingID, rf.RecordFileID),
		SourceType: SourceTypeWemeet,
		Title:      subject,
		FileName:   fileName,
		Content:    []byte(md.String()),
		Metadata: map[string]string{
			"source_system":  "tencent_meeting",
			"meeting_id":     m.MeetingID,
			"meeting_code":   m.MeetingCode,
			"record_file_id": rf.RecordFileID,
			"host_user_id":   m.HostUserID,
		},
	}, true
}

func (c *WemeetClient) fetchTranscriptDetails(
	ctx context.Context,
	meetingID, recordFileID, operatorID string,
) (summary string, chapters [][2]string, keywords []string, todos []string, lines []string) {
	pid := ""
	for pg := 0; pg < wemeetMaxTranscriptPgs; pg++ {
		q := url.Values{}
		q.Set("meeting_id", meetingID)
		q.Set("record_file_id", recordFileID)
		if operatorID != "" {
			q.Set("operator_id", operatorID)
			q.Set("operator_id_type", strconv.Itoa(c.cred.EffectiveOperatorIDType()))
		}
		q.Set("limit", "100")
		if pid != "" {
			q.Set("pid", pid)
		}
		var resp wemeetTranscriptDetailsResp
		if err := c.doGET(ctx, "/v1/records/transcripts/details?"+q.Encode(), &resp); err != nil {
			return
		}
		if pg == 0 {
			summary = strings.TrimSpace(resp.Minutes.Summary)
			keywords = resp.Minutes.Keywords
			for _, ch := range resp.Minutes.Chapters {
				if strings.TrimSpace(ch.Title) != "" || strings.TrimSpace(ch.Summary) != "" {
					chapters = append(chapters, [2]string{strings.TrimSpace(ch.Title), strings.TrimSpace(ch.Summary)})
				}
			}
			for _, td := range resp.Minutes.Todos {
				item := strings.TrimSpace(td.Content)
				if item == "" {
					item = strings.TrimSpace(td.Title)
				}
				if item == "" {
					continue
				}
				if strings.TrimSpace(td.Assignee) != "" {
					item = fmt.Sprintf("%s（负责人：%s）", item, strings.TrimSpace(td.Assignee))
				}
				todos = append(todos, item)
			}
		}

		paras := resp.Paragraphs
		if len(paras) == 0 {
			paras = resp.Minutes.Paragraphs
		}
		for _, p := range paras {
			speaker := strings.TrimSpace(p.SpeakerInfo.Username)
			if speaker == "" {
				speaker = strings.TrimSpace(p.SpeakerInfo.UserID)
			}
			if speaker == "" {
				speaker = "参会人"
			}
			text := strings.TrimSpace(p.Text)
			if text == "" && len(p.Sentences) > 0 {
				var sb strings.Builder
				for _, s := range p.Sentences {
					if strings.TrimSpace(s.Text) != "" {
						sb.WriteString(strings.TrimSpace(s.Text))
					} else {
						for _, w := range s.Words {
							sb.WriteString(w.Text)
						}
					}
				}
				text = strings.TrimSpace(sb.String())
			}
			if text == "" {
				continue
			}
			tsTag := formatMillisOffset(p.StartTime)
			lines = append(lines, fmt.Sprintf("- **[%s] %s**：%s", tsTag, speaker, text))
		}
		if !resp.More || resp.NextPID == "" || resp.NextPID == pid {
			break
		}
		pid = resp.NextPID
	}
	return
}

func (c *WemeetClient) fetchFallbackAddresses(ctx context.Context, recordFileID, operatorID string) (string, string) {
	q := url.Values{}
	if operatorID != "" {
		q.Set("operator_id", operatorID)
		q.Set("operator_id_type", strconv.Itoa(c.cred.EffectiveOperatorIDType()))
		q.Set("userid", operatorID)
	}
	uri := "/v1/addresses/" + url.PathEscape(recordFileID)
	if enc := q.Encode(); enc != "" {
		uri += "?" + enc
	}
	var resp wemeetAddressResp
	if err := c.doGET(ctx, uri, &resp); err != nil {
		return "", ""
	}
	var sumText, trText string
	for _, s := range resp.MeetingSummary {
		if t := c.downloadTextURL(ctx, s.DownloadAddress); t != "" {
			sumText = t
			break
		}
	}
	for _, tr := range resp.AIMeetingTranscripts {
		if t := c.downloadTextURL(ctx, tr.DownloadAddress); t != "" {
			trText = t
			break
		}
	}
	return sumText, trText
}

func (c *WemeetClient) downloadTextURL(ctx context.Context, rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ""
	}
	resp, err := c.client.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			resp.Body.Close()
		}
		return ""
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func formatMillisOffset(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	sec := ms / 1000
	h := sec / 3600
	m := (sec % 3600) / 60
	s := sec % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

// VerifyWemeetWebhookSignature 校验腾讯会议事件订阅回调的 SHA1 签名：
// sort(token, timestamp, nonce, data) 后拼接计算 sha1 hex。
func VerifyWemeetWebhookSignature(token, timestamp, nonce, data, expectedSig string) bool {
	if token == "" || expectedSig == "" {
		return false
	}
	parts := []string{token, timestamp, nonce, data}
	sort.Strings(parts)
	h := sha1.Sum([]byte(strings.Join(parts, "")))
	return hmac.Equal([]byte(hex.EncodeToString(h[:])), []byte(strings.ToLower(strings.TrimSpace(expectedSig))))
}

// DecryptWemeetWebhookPayload 解密腾讯会议事件订阅的 AES-256-CBC 加密报文（check_str 或事件 JSON）。
// 规范与企业微信回调一致：AESKey = base64(EncodingAESKey + "=")，IV = AESKey[:16]，
// 明文格式 = random(16B) + msgLen(4B big-endian) + msg + receiveId + PKCS#7 padding。
func DecryptWemeetWebhookPayload(encodingAESKey, encryptedB64 string) ([]byte, error) {
	rawKey, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encodingAESKey) + "=")
	if err != nil || len(rawKey) != 32 {
		return nil, errors.New("invalid Wemeet EncodingAESKey")
	}
	ciphertext, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encryptedB64))
	if err != nil || len(ciphertext) < aes.BlockSize || len(ciphertext)%aes.BlockSize != 0 {
		return nil, errors.New("invalid encrypted payload")
	}
	block, err := aes.NewCipher(rawKey)
	if err != nil {
		return nil, err
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, rawKey[:aes.BlockSize]).CryptBlocks(plain, ciphertext)

	pad := int(plain[len(plain)-1])
	if pad <= 0 || pad > 32 || pad > len(plain) {
		return nil, errors.New("invalid PKCS7 padding")
	}
	plain = plain[:len(plain)-pad]
	if len(plain) < 20 {
		return nil, errors.New("decrypted payload too short")
	}
	msgLen := binary.BigEndian.Uint32(plain[16:20])
	if int(20+msgLen) > len(plain) {
		return nil, errors.New("decrypted payload length overflow")
	}
	return plain[20 : 20+msgLen], nil
}
