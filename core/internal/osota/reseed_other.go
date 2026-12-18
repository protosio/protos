//go:build !linux

package osota

import (
	"context"
	"crypto/ed25519"
)

// SeedActiveSystemSlot is a no-op on non-Linux hosts (macOS/Windows control-plane
// nodes publish releases explicitly via PublishOSRelease rather than seeding a
// local Protos OS A/B block partition).
func SeedActiveSystemSlot(_ context.Context, _ *Provider, _ string, _ []ed25519.PublicKey) (SeedActiveResult, error) {
	return SeedActiveResult{Seeded: false}, nil
}
