//go:build !linux

package appnet

import (
	"fmt"

	"github.com/protosio/protos/internal/pcrypto"
)

type Manager struct{}

func NewManager(_ string) *Manager { return &Manager{} }

func (m *Manager) EnsureAppNetwork(_ string, _ *pcrypto.Key, _ int) (AppNetwork, error) {
	return AppNetwork{}, fmt.Errorf("per-app WireGuard netns is only supported on Linux")
}

func (m *Manager) ConfigurePeers(_ string, _ []PeerSpec) error {
	return fmt.Errorf("per-app WireGuard netns is only supported on Linux")
}

func (m *Manager) InspectAppNetwork(_ string) (NetworkStats, error) {
	return NetworkStats{}, fmt.Errorf("per-app WireGuard netns is only supported on Linux")
}

func (m *Manager) TeardownAppNetwork(_ string) error { return nil }
