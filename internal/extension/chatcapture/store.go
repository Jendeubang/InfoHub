package chatcapture

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

var ErrCandidateNotFound = errors.New("chat capture candidate not found")

// Store persists review candidates and import cursors. It is intentionally
// small: only two tables and no mutable singleton state.
type Store struct {
	db *gorm.DB
}

func NewStore(db *gorm.DB) *Store {
	s := &Store{db: db}
	if db != nil {
		_ = db.AutoMigrate(&Candidate{}, &Cursor{})
	}
	return s
}

func (s *Store) UpsertCandidates(ctx context.Context, tenantID uint64, kbID string, in []Candidate) (int, []string, error) {
	if s.db == nil {
		return 0, nil, fmt.Errorf("chatcapture: nil database")
	}
	created := 0
	createdIDs := make([]string, 0, len(in))
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		for i := range in {
			c := in[i]
			c.TenantID = tenantID
			c.TargetKBID = kbID
			c.CreatedAt = now
			c.UpdatedAt = now
			var existing Candidate
			err := tx.Where("tenant_id = ? AND group_id = ? AND msgid = ?", tenantID, c.GroupID, c.MsgID).
				First(&existing).Error
			switch {
			case err == nil:
				continue
			case !errors.Is(err, gorm.ErrRecordNotFound):
				return err
			}
			c.ID = newID()
			if c.Status == "" {
				c.Status = CandidatePending
			}
			if err := tx.Create(&c).Error; err != nil {
				return err
			}
			created++
			createdIDs = append(createdIDs, c.ID)
		}
		var cursor Cursor
		err := tx.Where("tenant_id = ? AND group_id = ?", tenantID, in[0].GroupID).First(&cursor).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return tx.Create(&Cursor{TenantID: tenantID, GroupID: in[0].GroupID, LastSeq: 1, UpdatedAt: now}).Error
		}
		if err != nil {
			return err
		}
		return tx.Model(&Cursor{}).
			Where("tenant_id = ? AND group_id = ?", tenantID, in[0].GroupID).
			Update("last_seq", cursor.LastSeq+1).Error
	})
	return created, createdIDs, err
}

func (s *Store) List(ctx context.Context, tenantID uint64, status CandidateStatus, groupID string, limit int) ([]Candidate, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	q := s.db.WithContext(ctx).Where("tenant_id = ?", tenantID)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if groupID != "" {
		q = q.Where("group_id = ?", groupID)
	}
	var out []Candidate
	err := q.Order("created_at DESC").Limit(limit).Find(&out).Error
	return out, err
}

func (s *Store) GetForReview(ctx context.Context, tenantID uint64, ids []string) ([]Candidate, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var out []Candidate
	err := s.db.WithContext(ctx).
		Where("tenant_id = ? AND id IN ?", tenantID, ids).
		Order("created_at ASC").Find(&out).Error
	if err != nil {
		return nil, err
	}
	if len(out) != len(ids) {
		return nil, ErrCandidateNotFound
	}
	return out, nil
}

func (s *Store) MarkDecision(ctx context.Context, tenantID uint64, ids []string, status CandidateStatus, reviewer, reason string) error {
	return s.db.WithContext(ctx).Model(&Candidate{}).
		Where("tenant_id = ? AND id IN ?", tenantID, ids).
		Updates(map[string]any{
			"status": status, "reviewer": reviewer, "reason": reason, "updated_at": time.Now(),
		}).Error
}
