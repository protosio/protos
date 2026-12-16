//go:build !linux

package osota

import (
	"context"
	"crypto/ed25519"
	"errors"
)

var ErrUnsupportedPlatform = errors.New("osota: system A/B staging is only supported on Protos Linux Server")

// SystemUpdateOptions configures a live SwarmFS/BLAKE3 delta OS update against
// protos-init. On non-Linux platforms StageSystemUpdate returns ErrUnsupportedPlatform.
type SystemUpdateOptions struct {
	SocketPath     string
	Arch           string
	TargetVersion  string
	BootTries      uint32
	TrustedKeys    []ed25519.PublicKey
	Source         RemoteSource
	FallbackSource RemoteSource
	LocalStore     *Store
	Reboot         bool
	Logf           func(string, ...any)
}

func StageSystemUpdate(_ context.Context, _ SystemUpdateOptions) (StageResult, error) {
	return StageResult{}, ErrUnsupportedPlatform
}
