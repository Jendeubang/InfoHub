// Package uploadguard 把已实现但从未接线的上传准入（admission.InspectFile /
// DLQRepository.Enqueue）与文档生命周期登记（docreview.CreateInitial）
// 接到统一的 KnowledgeService 入口（ADR-006 注册式接入）。
//
// Web 上传、企微 IM 附件、数据源同步三条入口最终都调用
// interfaces.KnowledgeService.CreateKnowledgeFromFile，因此只对这一处做
// dig Decorate 即可全覆盖，上游 handler/service 不改一行。
package uploadguard

import (
	"context"
	"mime/multipart"
	"path/filepath"
	"strings"

	"github.com/Tencent/WeKnora/internal/extension/admission"
	"github.com/Tencent/WeKnora/internal/extension/docreview"
	"github.com/Tencent/WeKnora/internal/infrastructure/docparser"
	"github.com/Tencent/WeKnora/internal/logger"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// Service 装饰 KnowledgeService，只覆盖 CreateKnowledgeFromFile，
// 其余方法由嵌入接口自动转发。
type Service struct {
	interfaces.KnowledgeService
	dlq  *admission.DLQRepository
	docs *docreview.Repository
}

// DecorateKnowledgeService 是 dig.Decorate 函数：dig 把原始的
// interfaces.KnowledgeService 作为第一个参数传入并替换为带守卫的版本。
func DecorateKnowledgeService(
	inner interfaces.KnowledgeService,
	dlq *admission.DLQRepository,
	docs *docreview.Repository,
) interfaces.KnowledgeService {
	return &Service{KnowledgeService: inner, dlq: dlq, docs: docs}
}

func (s *Service) CreateKnowledgeFromFile(
	ctx context.Context,
	kbID string,
	file *multipart.FileHeader,
	metadata map[string]string,
	enableMultimodel *bool,
	customFileName string,
	tagIDs []string,
	channel string,
	processOverrides *types.KnowledgeProcessOverrides,
) (*types.Knowledge, error) {
	// ① 上传准入：用独立 reader 嗅探，绝不消耗后续哈希/存储要用的 reader。
	if result, err := s.inspect(ctx, kbID, file); err != nil {
		return nil, err
	} else if result != nil && !result.Allowed {
		return nil, apperrors.NewBadRequestError(result.Message)
	}

	// ② 原链路
	knowledge, err := s.KnowledgeService.CreateKnowledgeFromFile(
		ctx, kbID, file, metadata, enableMultimodel, customFileName, tagIDs, channel, processOverrides)
	if err != nil || knowledge == nil {
		// 重复文件也记入 DLQ（尽力而为）。
		if err != nil && strings.Contains(err.Error(), "duplicate") {
			s.enqueueDLQ(ctx, kbID, file, "",
				admission.FailureDuplicate, err.Error())
		}
		return knowledge, err
	}

	// ③ 生命周期登记：图片由 imagegov.Register 写 published 记录，
	// 跳过以免唯一键冲突或把图片阻塞在 draft。
	if docparser.IsImageFormat(strings.ToLower(filepath.Ext(knowledge.FileName))) {
		return knowledge, nil
	}
	docNo, version, _ := docreview.ParseFilename(knowledge.FileName)
	if docNo == "" {
		// 非受控文件名不建无编号台账。
		return knowledge, nil
	}
	// 文件名里是 A0/A1，审核流与台账展示用 A/0、A/1。
	if len(version) == 2 && (version[0] == 'A' || version[0] == 'B') {
		version = version[:1] + "/" + version[1:]
	}
	if e := s.docs.CreateInitial(ctx, knowledge.ID, knowledge.KnowledgeBaseID,
		knowledge.TenantID, docNo, version, nil); e != nil {
		logger.Warnf(ctx, "[UploadGuard] create lifecycle failed: knowledge=%s err=%v", knowledge.ID, e)
	}
	return knowledge, nil
}

// inspect 执行准入嗅探；不允许时写 DLQ。返回 nil 表示无需拦截。
func (s *Service) inspect(ctx context.Context, kbID string, file *multipart.FileHeader) (*admission.CheckResult, error) {
	src, err := file.Open()
	if err != nil {
		// 读不了文件交给原链路报错，不在这里拦截。
		return nil, nil
	}
	result, err := admission.InspectFile(src, file.Filename, file.Size)
	_ = src.Close()
	if err != nil || result == nil || result.Allowed {
		return result, nil
	}
	s.enqueueDLQ(ctx, kbID, file, result.SHA256, result.FailureType, result.Message)
	logger.Warnf(ctx, "[UploadGuard] rejected file: kb=%s file=%s type=%s msg=%s",
		kbID, file.Filename, result.FailureType, result.Message)
	return result, nil
}

// enqueueDLQ 尽力而为写死信队列，失败不影响上传主流程。
func (s *Service) enqueueDLQ(
	ctx context.Context, kbID string, file *multipart.FileHeader, hash, failureType, message string,
) {
	if s.dlq == nil {
		return
	}
	tenantID, _ := types.TenantIDFromContext(ctx)
	uploader, _ := types.BoundLocalUserIDFromContext(ctx)
	if uploader == "" {
		uploader, _ = types.UserIDFromContext(ctx)
	}
	if err := s.dlq.Enqueue(ctx, &admission.DLQEntry{
		TenantID:        tenantID,
		KnowledgeBaseID: kbID,
		FileName:        file.Filename,
		FileHash:        hash,
		FileSize:        file.Size,
		FailureType:     failureType,
		ErrorMessage:    message,
		UploaderID:      uploader,
	}); err != nil {
		logger.Warnf(ctx, "[UploadGuard] DLQ enqueue failed: file=%s err=%v", file.Filename, err)
	}
}
