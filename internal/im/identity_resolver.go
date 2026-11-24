package im

import (
	"context"

	"github.com/Tencent/WeKnora/internal/types"
)

// IdentityResolver optionally maps an IM-platform user to a local WeKnora user.
//
// It is a hook for extension-layer identity binding (e.g. WeCom userid ->
// local account, SPEC-ID-03/T-10). The IM Service calls it after withIMIdentity
// and before resolveSession; returning nil/error simply leaves the existing
// synthetic IM identity untouched, so upstream behavior is unchanged when no
// resolver is registered (additive-only, ADR-006).
type IdentityResolver interface {
	// Resolve returns the local user bound to this IM identity, or nil to
	// keep the current synthetic IM identity. Must be idempotent.
	Resolve(ctx context.Context, msg *IncomingMessage, channel *IMChannel) (*types.User, error)
}

// SetIdentityResolver registers the optional identity binding hook.
// Pass nil to disable. Safe to call once at startup from the wiring point.
func (s *Service) SetIdentityResolver(r IdentityResolver) {
	s.identityResolver = r
}
