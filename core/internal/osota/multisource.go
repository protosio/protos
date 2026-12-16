package osota

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"sync"
)

// MultiSource fans out OS OTA release, chunk-index, and missing-chunk requests
// across multiple RemoteSources (for example all currently connected libp2p
// cluster peers). It pins the first source returning a cryptographically valid
// SignedRelease as preferred, while transparently failing over to remaining
// sources if an index or individual chunk batch is missing or interrupted.
type MultiSource struct {
	sources     []RemoteSource
	trustedKeys []ed25519.PublicKey

	mu        sync.Mutex
	preferred int
}

func NewMultiSource(sources []RemoteSource, trustedKeys []ed25519.PublicKey) *MultiSource {
	filtered := make([]RemoteSource, 0, len(sources))
	for _, s := range sources {
		if s != nil {
			filtered = append(filtered, s)
		}
	}
	return &MultiSource{
		sources:     filtered,
		trustedKeys: append([]ed25519.PublicKey(nil), trustedKeys...),
		preferred:   -1,
	}
}

func (m *MultiSource) orderedIndices() []int {
	m.mu.Lock()
	pref := m.preferred
	m.mu.Unlock()

	out := make([]int, 0, len(m.sources))
	if pref >= 0 && pref < len(m.sources) {
		out = append(out, pref)
	}
	for i := range m.sources {
		if i != pref {
			out = append(out, i)
		}
	}
	return out
}

func (m *MultiSource) FetchRelease(ctx context.Context, arch, version string) (SignedRelease, error) {
	if len(m.sources) == 0 {
		return SignedRelease{}, fmt.Errorf("osota: no peer sources available")
	}
	var lastErr error
	for _, idx := range m.orderedIndices() {
		sr, err := m.sources[idx].FetchRelease(ctx, arch, version)
		if err != nil {
			lastErr = err
			continue
		}
		if len(m.trustedKeys) > 0 {
			if vErr := VerifyRelease(sr, m.trustedKeys); vErr != nil {
				lastErr = fmt.Errorf("rejected untrusted release from peer %d: %w", idx, vErr)
				continue
			}
		}
		m.mu.Lock()
		m.preferred = idx
		m.mu.Unlock()
		return sr, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no peer returned release %s (%s)", version, arch)
	}
	return SignedRelease{}, lastErr
}

func (m *MultiSource) FetchIndex(ctx context.Context, indexHash [32]byte) ([]byte, error) {
	if len(m.sources) == 0 {
		return nil, fmt.Errorf("osota: no peer sources available")
	}
	var lastErr error
	for _, idx := range m.orderedIndices() {
		raw, err := m.sources[idx].FetchIndex(ctx, indexHash)
		if err == nil {
			return raw, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func (m *MultiSource) FetchChunks(ctx context.Context, hashes [][32]byte, onChunk func(hash [32]byte, data []byte) error) error {
	if len(hashes) == 0 {
		return nil
	}
	if len(m.sources) == 0 {
		return fmt.Errorf("osota: no peer sources available")
	}

	remaining := append([][32]byte(nil), hashes...)
	delivered := make(map[[32]byte]struct{}, len(hashes))
	var lastErr error

	for _, idx := range m.orderedIndices() {
		if len(remaining) == 0 {
			return nil
		}
		err := m.sources[idx].FetchChunks(ctx, remaining, func(h [32]byte, data []byte) error {
			if _, already := delivered[h]; already {
				return nil
			}
			if onChunk != nil {
				if cbErr := onChunk(h, data); cbErr != nil {
					return cbErr
				}
			}
			delivered[h] = struct{}{}
			return nil
		})
		if err == nil {
			return nil
		}
		lastErr = err
		nextRemaining := remaining[:0]
		for _, h := range remaining {
			if _, ok := delivered[h]; !ok {
				nextRemaining = append(nextRemaining, h)
			}
		}
		remaining = nextRemaining
	}
	if len(remaining) == 0 {
		return nil
	}
	return fmt.Errorf("failed to fetch %d remaining OS delta chunk(s) across %d source(s): %w", len(remaining), len(m.sources), lastErr)
}

func (m *MultiSource) Stats() WireStats {
	var total WireStats
	for _, s := range m.sources {
		st := s.Stats()
		total.RequestsSent += st.RequestsSent
		total.ChunksFetched += st.ChunksFetched
		total.WireBytesRx += st.WireBytesRx
		total.WireBytesTx += st.WireBytesTx
	}
	return total
}
