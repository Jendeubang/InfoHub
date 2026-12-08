package lexiangsync

import (
	"context"
	"fmt"
)

// MappingResolverImpl resolves mappings from the ExtendedStore. It is the
// single place where sync_confirmed, content_types and conflict checks live,
// so both the API and the sync worker see the same fail-closed decision.
type MappingResolverImpl struct {
	store      ExtendedStore
	requireAll bool
	mode       RuntimeMode
}

// NewMappingResolver wires the resolver. requireAll must be true in real
// source+writer mode: a subset of content_types is invalid (40001).
func NewMappingResolver(store ExtendedStore, requireAll bool, mode RuntimeMode) *MappingResolverImpl {
	return &MappingResolverImpl{store: store, requireAll: requireAll, mode: mode}
}

var _ MappingResolver = (*MappingResolverImpl)(nil)

// Resolve implements MappingResolver.
func (r *MappingResolverImpl) Resolve(ctx context.Context, tenantID uint64, kbID string, sType SourceType, sourceID string) (*SyncTarget, error) {
	if err := ValidateSourceType(sType); err != nil {
		return nil, err
	}
	target, err := r.store.ResolveMapping(ctx, tenantID, kbID, sType, sourceID)
	if err != nil {
		return nil, err
	}
	if err := validateConfiguredTarget(*target); err != nil {
		return nil, err
	}
	if r.requireAll && !AllContentTypesSelected(target.ContentTypes) {
		return nil, fmt.Errorf("%w: real mode requires all four content_types, got %v",
			ErrInvalidParam, target.ContentTypes)
	}
	if target.SyncConfirmed == false && r.mode.Effective == ModeReal {
		return nil, fmt.Errorf("%w: %s kb=%s", ErrMappingUnconfirmed, sType, kbID)
	}
	return target, nil
}

// All implements MappingResolver.
func (r *MappingResolverImpl) All(ctx context.Context) ([]SyncTarget, error) {
	return r.store.ListMappings(ctx)
}
