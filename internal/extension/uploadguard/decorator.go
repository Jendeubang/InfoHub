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
	"io"
	"mime/multipart"
	"path/filepath"
	"strings"

	"github.com/Tencent/WeKnora/internal/extension/admission"
	"github.com/Tencent/WeKnora/internal/extension/docreview"
	"github.com/Tencent/WeKnora/internal/extension/imagegov"
	"github.com/Tencent/WeKnora/internal/infrastructure/docparser"
	"github.com/Tencent/WeKnora/internal/logger"
	apperrors "github.com/Tencent/WeKnora/internal/errors"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"gorm.io/gorm"
)

// Service 装饰 KnowledgeService，只覆盖 CreateKnowledgeFromFile，
// 其余方法由嵌入接口自动转发。
type Service struct {
	interfaces.KnowledgeService
	dlq  *admission.DLQRepository
	docs *docreview.Repository
	db   *gorm.DB
}

// DecorateKnowledgeService 是 dig.Decorate 函数：dig 把原始的
// interfaces.KnowledgeService 作为第一个参数传入并替换为带守卫的版本。
func DecorateKnowledgeService(
	inner interfaces.KnowledgeService,
	dlq *admission.DLQRepository,
	docs *docreview.Repository,
	db *gorm.DB,
) interfaces.KnowledgeService {
	return &Service{KnowledgeService: inner, dlq: dlq, docs: docs, db: db}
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

	// ③ 图片统一走 imagegov：像素哈希 + 受控编号 + published 生命周期。
	// Web 与 IM 入口都收敛到这里，避免两条路径各写一次。
	if docparser.IsImageFormat(strings.ToLower(filepath.Ext(knowledge.FileName))) {
		s.registerImage(ctx, knowledge, file)
		_ = docreview.ApplyInheritedFolderOwner(ctx, s.db, knowledge)
		if _, _, e := docreview.EnforceFolderUploadApproval(ctx, s.db, knowledge); e != nil {
			logger.Warnf(ctx, "[UploadGuard] folder upload approval check failed: knowledge=%s err=%v", knowledge.ID, e)
		}
		return knowledge, nil
	}
	docNo, version, _ := docreview.ParseFilename(knowledge.FileName)
	if docNo != "" {
		// 文件名里是 A0/A1，审核流与台账展示用 A/0、A/1。
		if len(version) == 2 && (version[0] == 'A' || version[0] == 'B') {
			version = version[:1] + "/" + version[1:]
		}
		// 解析归口部门：没有 owner_dept 时审核流的 submit_review 守卫会拒绝。
		var ownerDept *int64
		if src, e := file.Open(); e == nil {
			content, readErr := io.ReadAll(src)
			_ = src.Close()
			if readErr == nil {
				ownerDept = ResolveOwnerDept(ctx, s.db, content)
			}
		}
		if ownerDept == nil {
			logger.Warnf(ctx, "[UploadGuard] owner dept unresolved: knowledge=%s file=%s", knowledge.ID, knowledge.FileName)
		}
		if e := s.docs.CreateInitial(ctx, knowledge.ID, knowledge.KnowledgeBaseID,
			knowledge.TenantID, docNo, version, ownerDept); e != nil {
			logger.Warnf(ctx, "[UploadGuard] create lifecycle failed: knowledge=%s err=%v", knowledge.ID, e)
		}
	} else {
		// 普通文件名文档自动登记为已发布台账，确保所有上传文档都能在「文档治理 → 文档台账」中统一展示与指派 Owner
		if e := s.docs.EnsurePublishedLifecycle(ctx, knowledge); e != nil {
			logger.Warnf(ctx, "[UploadGuard] ensure published lifecycle failed: knowledge=%s err=%v", knowledge.ID, e)
		}
	}
	// 自动继承所属文件夹（或祖先文件夹）配置的默认知识 Owner
	_ = docreview.ApplyInheritedFolderOwner(ctx, s.db, knowledge)
	// ④ 文件夹负责人审核门禁：受控文件夹的非负责人上传自动置为 in_review 并进入文档治理待审核队列。
	if _, _, e := docreview.EnforceFolderUploadApproval(ctx, s.db, knowledge); e != nil {
		logger.Warnf(ctx, "[UploadGuard] folder upload approval check failed: knowledge=%s err=%v", knowledge.ID, e)
	}
	return knowledge, nil
}

// CreateKnowledgeFromManual 同样自动登记台账、继承目录 Owner 并走文件夹负责人上传审核门禁。
func (s *Service) CreateKnowledgeFromManual(
	ctx context.Context,
	kbID string,
	payload *types.ManualKnowledgePayload,
	channel string,
) (*types.Knowledge, error) {
	knowledge, err := s.KnowledgeService.CreateKnowledgeFromManual(ctx, kbID, payload, channel)
	if err != nil || knowledge == nil {
		return knowledge, err
	}
	_ = s.docs.EnsurePublishedLifecycle(ctx, knowledge)
	_ = docreview.ApplyInheritedFolderOwner(ctx, s.db, knowledge)
	if _, _, e := docreview.EnforceFolderUploadApproval(ctx, s.db, knowledge); e != nil {
		logger.Warnf(ctx, "[UploadGuard] folder manual upload approval check failed: knowledge=%s err=%v", knowledge.ID, e)
	}
	return knowledge, nil
}

// registerImage 为图片计算像素哈希、改受控文件名并登记生命周期。
// IM 入口已经用原始字节做过内容去重，这里只做登记（Register 内部幂等）。
func (s *Service) registerImage(ctx context.Context, knowledge *types.Knowledge, file *multipart.FileHeader) {
	if s.db == nil {
		return
	}
	src, err := file.Open()
	if err != nil {
		logger.Warnf(ctx, "[UploadGuard] open image failed: knowledge=%s err=%v", knowledge.ID, err)
		return
	}
	defer src.Close()
	data, err := io.ReadAll(src)
	if err != nil {
		logger.Warnf(ctx, "[UploadGuard] read image failed: knowledge=%s err=%v", knowledge.ID, err)
		return
	}
	hash := imagegov.ContentHash(data)
	if hash == "" {
		return
	}
	name := imagegov.ControlledFileName(hash, strings.TrimPrefix(strings.ToLower(filepath.Ext(knowledge.FileName)), "."))
	if e := s.db.WithContext(ctx).Table("knowledges").Where("id = ?", knowledge.ID).
		Update("title", name).Error; e != nil {
		logger.Warnf(ctx, "[UploadGuard] rename image failed: knowledge=%s err=%v", knowledge.ID, e)
	}
	if e := imagegov.Register(s.db, knowledge.ID, knowledge.KnowledgeBaseID,
		knowledge.TenantID, hash); e != nil {
		logger.Warnf(ctx, "[UploadGuard] register image failed: knowledge=%s err=%v", knowledge.ID, e)
	}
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
