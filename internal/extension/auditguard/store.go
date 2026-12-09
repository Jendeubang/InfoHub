package auditguard

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RequestStatusPending  = "pending"
	RequestStatusApproved = "approved"
	RequestStatusConsumed = "consumed"
	RequestStatusRejected = "rejected"
	RequestStatusExpired  = "expired"
)

var (
	ErrRequestNotFound      = errors.New("approval request not found")
	ErrRequestNotPending    = errors.New("approval request is not pending")
	ErrRequestExpired       = errors.New("approval request has expired")
	ErrApproverIsInitiator  = errors.New("initiator cannot approve own request")
	ErrDuplicateApprover    = errors.New("approver has already approved this request")
	ErrRequestNotApproved   = errors.New("approval request has not reached two approvals")
	ErrNotInitiator         = errors.New("only the initiator can claim the approval token")
	ErrTokenAlreadyConsumed = errors.New("approval token has already been consumed or is invalid")
)

// ApprovalRequest 表示一条持久化双人复核审批工单。
type ApprovalRequest struct {
	ID          string     `gorm:"column:id;primaryKey" json:"id"`
	TenantID    uint64     `gorm:"column:tenant_id" json:"tenant_id"`
	Operation   string     `gorm:"column:operation" json:"operation"`
	TargetRef   string     `gorm:"column:target_ref" json:"target_ref"`
	Reason      string     `gorm:"column:reason" json:"reason"`
	InitiatorID string     `gorm:"column:initiator_id" json:"initiator_id"`
	Approver1ID string     `gorm:"column:approver1_id" json:"approver1_id"`
	Approver1At *time.Time `gorm:"column:approver1_at" json:"approver1_at,omitempty"`
	Approver2ID string     `gorm:"column:approver2_id" json:"approver2_id"`
	Approver2At *time.Time `gorm:"column:approver2_at" json:"approver2_at,omitempty"`
	Status      string     `gorm:"column:status" json:"status"`
	TokenJTI    string     `gorm:"column:token_jti" json:"-"`
	ExpiresAt   time.Time  `gorm:"column:expires_at" json:"expires_at"`
	ConsumedAt  *time.Time `gorm:"column:consumed_at" json:"consumed_at,omitempty"`
	ConsumedBy  string     `gorm:"column:consumed_by" json:"consumed_by,omitempty"`
	CreatedAt   time.Time  `gorm:"column:created_at" json:"created_at"`
	UpdatedAt   time.Time  `gorm:"column:updated_at" json:"updated_at"`
}

func (ApprovalRequest) TableName() string { return "approval_requests" }

// Store 管理双人审批工单和单次令牌消费状态（生产走 DB，单测可传 nil 走内存）。
type Store struct {
	db       *gorm.DB
	mu       sync.Mutex
	memReqs  map[string]*ApprovalRequest
	consumed map[string]bool
}

func NewStore(db *gorm.DB) *Store {
	return &Store{
		db:       db,
		memReqs:  make(map[string]*ApprovalRequest),
		consumed: make(map[string]bool),
	}
}

func (s *Store) CreateRequest(ctx context.Context, tenantID uint64, operation, targetRef, reason, initiatorID string) (*ApprovalRequest, error) {
	now := time.Now().UTC()
	req := &ApprovalRequest{
		ID:          "apr-" + uuid.New().String(),
		TenantID:    tenantID,
		Operation:   operation,
		TargetRef:   targetRef,
		Reason:      reason,
		InitiatorID: initiatorID,
		Status:      RequestStatusPending,
		ExpiresAt:   now.Add(approvalTTL),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if s.db == nil {
		s.mu.Lock()
		cp := *req
		s.memReqs[req.ID] = &cp
		s.mu.Unlock()
		return req, nil
	}
	if err := s.db.WithContext(ctx).Create(req).Error; err != nil {
		return nil, fmt.Errorf("create approval request: %w", err)
	}
	return req, nil
}

func (s *Store) ListRequests(ctx context.Context, initiatorID string, includeAll bool, status string, limit int) ([]*ApprovalRequest, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if s.db == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		out := make([]*ApprovalRequest, 0, len(s.memReqs))
		for _, r := range s.memReqs {
			if !includeAll && r.InitiatorID != initiatorID {
				continue
			}
			if status != "" && r.Status != status {
				continue
			}
			cp := *r
			out = append(out, &cp)
		}
		return out, nil
	}
	q := s.db.WithContext(ctx).Model(&ApprovalRequest{})
	if !includeAll {
		q = q.Where("initiator_id = ?", initiatorID)
	}
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var rows []*ApprovalRequest
	if err := q.Order("created_at DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *Store) GetRequest(ctx context.Context, id string) (*ApprovalRequest, error) {
	if s.db == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		r, ok := s.memReqs[id]
		if !ok {
			return nil, ErrRequestNotFound
		}
		cp := *r
		return &cp, nil
	}
	var row ApprovalRequest
	if err := s.db.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRequestNotFound
		}
		return nil, err
	}
	return &row, nil
}

// Approve 由已登录且具权限的系统管理员逐人确认。达到 2 位不同管理员后自动置为 approved 并生成唯一 token_jti。
func (s *Store) Approve(ctx context.Context, id, approverID string) (*ApprovalRequest, bool, error) {
	now := time.Now().UTC()
	if s.db == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		r, ok := s.memReqs[id]
		if !ok {
			return nil, false, ErrRequestNotFound
		}
		justApproved, err := applyApprovalToRow(r, approverID, now)
		if err != nil {
			return nil, false, err
		}
		cp := *r
		return &cp, justApproved, nil
	}

	var out *ApprovalRequest
	var justApproved bool
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row ApprovalRequest
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrRequestNotFound
			}
			return err
		}
		var err error
		justApproved, err = applyApprovalToRow(&row, approverID, now)
		if err != nil {
			return err
		}
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		out = &row
		return nil
	})
	return out, justApproved, err
}

func applyApprovalToRow(row *ApprovalRequest, approverID string, now time.Time) (bool, error) {
	if row.Status != RequestStatusPending {
		return false, ErrRequestNotPending
	}
	if now.After(row.ExpiresAt) {
		row.Status = RequestStatusExpired
		row.UpdatedAt = now
		return false, ErrRequestExpired
	}
	if approverID == "" || approverID == row.InitiatorID {
		return false, ErrApproverIsInitiator
	}
	if approverID == row.Approver1ID || approverID == row.Approver2ID {
		return false, ErrDuplicateApprover
	}
	if row.Approver1ID == "" {
		row.Approver1ID = approverID
		row.Approver1At = &now
		row.UpdatedAt = now
		return false, nil
	}
	row.Approver2ID = approverID
	row.Approver2At = &now
	row.Status = RequestStatusApproved
	row.TokenJTI = uuid.New().String()
	row.UpdatedAt = now
	return true, nil
}

// Reject 允许管理员驳回待审批工单。
func (s *Store) Reject(ctx context.Context, id, actorID string) (*ApprovalRequest, error) {
	now := time.Now().UTC()
	if s.db == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		r, ok := s.memReqs[id]
		if !ok {
			return nil, ErrRequestNotFound
		}
		if r.Status != RequestStatusPending {
			return nil, ErrRequestNotPending
		}
		r.Status = RequestStatusRejected
		r.UpdatedAt = now
		cp := *r
		return &cp, nil
	}
	var out *ApprovalRequest
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row ApprovalRequest
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrRequestNotFound
			}
			return err
		}
		if row.Status != RequestStatusPending {
			return ErrRequestNotPending
		}
		row.Status = RequestStatusRejected
		row.UpdatedAt = now
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		out = &row
		return nil
	})
	return out, err
}

// ConsumeTokenJTI 原子标记单次审批令牌已消费，阻止任何重放攻击。
func (s *Store) ConsumeTokenJTI(ctx context.Context, jti, actorID string) error {
	if jti == "" {
		return ErrTokenAlreadyConsumed
	}
	now := time.Now().UTC()
	if s.db == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.consumed[jti] {
			return ErrTokenAlreadyConsumed
		}
		// 若内存中存在对应工单，则同时校验工单状态为 approved 且未过期。
		for _, r := range s.memReqs {
			if r.TokenJTI == jti {
				if r.Status != RequestStatusApproved || now.After(r.ExpiresAt) {
					return ErrTokenAlreadyConsumed
				}
				r.Status = RequestStatusConsumed
				r.ConsumedAt = &now
				r.ConsumedBy = actorID
				r.UpdatedAt = now
				s.consumed[jti] = true
				return nil
			}
		}
		// 兼容纯内存单测直接签发带 JTI 的令牌。
		s.consumed[jti] = true
		return nil
	}

	res := s.db.WithContext(ctx).Model(&ApprovalRequest{}).
		Where("token_jti = ? AND status = ? AND expires_at > ?", jti, RequestStatusApproved, now).
		Updates(map[string]any{
			"status":      RequestStatusConsumed,
			"consumed_at": now,
			"consumed_by": actorID,
			"updated_at":  now,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrTokenAlreadyConsumed
	}
	return nil
}
