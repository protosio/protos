package osota

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/zeebo/blake3"
)

// SeedActiveOptions describes the running OS slot and signed release context used
// to register this node's active verified OS slot as a zero-copy P2P OTA seeder.
type SeedActiveOptions struct {
	Arch              string
	RunningVersion    string
	ActiveSlot        string
	RunningVerityRoot string
	SlotPath          string
	UKIPath           string
	FallbackUKIBytes  []byte
	TrustedKeys       []ed25519.PublicKey
}

// SeedActiveResult summarizes an active-slot P2P re-seeding pass.
type SeedActiveResult struct {
	Seeded     bool
	Version    string
	Arch       string
	ActiveSlot string
	SlotChunks int
	UKIChunks  int
	SlotBytes  uint64
	UKIBytes   uint64
}

// SeedActiveRelease verifies that the local Provider's Store holds a trusted,
// Ed25519-signed release matching RunningVersion and RunningVerityRoot, then
// FastCDC-indexes the active read-only OS slot (bounded to SlotTotalBytes) and
// cached UKI for zero-duplication P2P serving over /protos/os-ota/0.0.1.
//
// If no signed release exists in Store for RunningVersion (e.g. fresh first-boot
// cloud image before any OTA), it returns Seeded=false with nil error.
func SeedActiveRelease(p *Provider, opts SeedActiveOptions) (SeedActiveResult, error) {
	if p == nil || p.store == nil {
		return SeedActiveResult{}, fmt.Errorf("osota provider is not initialized")
	}
	version := strings.TrimSpace(opts.RunningVersion)
	slotPath := strings.TrimSpace(opts.SlotPath)
	if version == "" || slotPath == "" {
		return SeedActiveResult{Seeded: false}, nil
	}
	arch := strings.TrimSpace(opts.Arch)
	if arch == "" {
		arch = runtime.GOARCH
	}

	sr, err := p.store.GetRelease(arch, version)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return SeedActiveResult{Seeded: false}, nil
		}
		return SeedActiveResult{}, fmt.Errorf("load local release %s/%s: %w", arch, version, err)
	}
	if err := VerifyRelease(sr, opts.TrustedKeys); err != nil {
		return SeedActiveResult{}, fmt.Errorf("verify local release %s/%s: %w", arch, version, err)
	}
	if sr.Manifest.Arch != arch {
		return SeedActiveResult{}, fmt.Errorf("local release arch %q does not match host arch %q", sr.Manifest.Arch, arch)
	}
	runningVerity := strings.TrimSpace(opts.RunningVerityRoot)
	if runningVerity == "" || !strings.EqualFold(runningVerity, strings.TrimSpace(sr.Manifest.VerityRootHash)) {
		return SeedActiveResult{}, fmt.Errorf("active slot verity root %q does not match signed release %s verity root %q",
			runningVerity, sr.Manifest.Version, sr.Manifest.VerityRootHash)
	}

	wantSlotB3, err := ParseHex32(sr.Manifest.SlotBLAKE3)
	if err != nil {
		return SeedActiveResult{}, fmt.Errorf("parse release slot_blake3: %w", err)
	}
	wantSlotIdxB3, err := ParseHex32(sr.Manifest.SlotChunkIndexHash)
	if err != nil {
		return SeedActiveResult{}, fmt.Errorf("parse release slot_chunk_index_blake3: %w", err)
	}
	wantUKIB3, err := ParseHex32(sr.Manifest.UKIBLAKE3)
	if err != nil {
		return SeedActiveResult{}, fmt.Errorf("parse release uki_blake3: %w", err)
	}
	wantUKIIdxB3, err := ParseHex32(sr.Manifest.UKIChunkIndexHash)
	if err != nil {
		return SeedActiveResult{}, fmt.Errorf("parse release uki_chunk_index_blake3: %w", err)
	}

	// Verify active slot file/partition completely BEFORE registering spans in Provider.
	slotEntries, slotIdxRaw, slotFullHash, slotBytes, err := scanBackingFileLimit(slotPath, sr.Manifest.SlotTotalBytes)
	if err != nil {
		return SeedActiveResult{}, fmt.Errorf("scan active OS slot %s: %w", slotPath, err)
	}
	if slotBytes != sr.Manifest.SlotTotalBytes {
		return SeedActiveResult{}, fmt.Errorf("active OS slot size mismatch: got %d want %d", slotBytes, sr.Manifest.SlotTotalBytes)
	}
	if slotFullHash != wantSlotB3 {
		return SeedActiveResult{}, fmt.Errorf("active OS slot BLAKE3 mismatch: got %x want %x", slotFullHash[:8], wantSlotB3[:8])
	}
	if gotIdx := blake3.Sum256(slotIdxRaw); gotIdx != wantSlotIdxB3 {
		return SeedActiveResult{}, fmt.Errorf("active OS slot chunk index mismatch: got %x want %x", gotIdx[:8], wantSlotIdxB3[:8])
	}

	// Verify UKI chunks via cached UKI file, ESP fallback bytes, or cached chunk store.
	ukiPath := strings.TrimSpace(opts.UKIPath)
	if ukiPath == "" {
		ukiPath = p.store.UKIPath(arch, sr.Manifest.Version)
	}
	var ukiEntries []ChunkEntry
	var ukiIdxRaw []byte
	var ukiBackingPath string
	var ukiBytes uint64

	if _, statErr := os.Stat(ukiPath); statErr != nil && len(opts.FallbackUKIBytes) > 0 {
		if uint64(len(opts.FallbackUKIBytes)) == sr.Manifest.UKITotalBytes && blake3.Sum256(opts.FallbackUKIBytes) == wantUKIB3 {
			if putErr := p.store.PutUKI(arch, sr.Manifest.Version, opts.FallbackUKIBytes); putErr == nil {
				ukiPath = p.store.UKIPath(arch, sr.Manifest.Version)
			}
		}
	}

	if _, statErr := os.Stat(ukiPath); statErr == nil {
		entries, idxRaw, fullHash, totalBytes, scanErr := scanBackingFileLimit(ukiPath, sr.Manifest.UKITotalBytes)
		if scanErr != nil {
			return SeedActiveResult{}, fmt.Errorf("scan cached UKI %s: %w", ukiPath, scanErr)
		}
		if totalBytes != sr.Manifest.UKITotalBytes || fullHash != wantUKIB3 || blake3.Sum256(idxRaw) != wantUKIIdxB3 {
			return SeedActiveResult{}, fmt.Errorf("cached UKI %s failed BLAKE3 verification against signed release %s", ukiPath, sr.Manifest.Version)
		}
		ukiEntries = entries
		ukiIdxRaw = idxRaw
		ukiBackingPath = ukiPath
		ukiBytes = totalBytes
	} else {
		// Fallback: verify all UKI chunks are already cached inside Store.
		idxRaw, idxErr := p.store.GetIndex(wantUKIIdxB3)
		if idxErr != nil {
			return SeedActiveResult{}, fmt.Errorf("UKI %s missing and cached UKI index unavailable: %w", ukiPath, idxErr)
		}
		entries, totalBytes, decErr := DecodeChunkIndex(idxRaw)
		if decErr != nil || totalBytes != sr.Manifest.UKITotalBytes {
			return SeedActiveResult{}, fmt.Errorf("invalid cached UKI index for %s", sr.Manifest.Version)
		}
		for _, e := range entries {
			if !p.store.HasChunk(e.Hash) {
				return SeedActiveResult{}, fmt.Errorf("missing cached UKI chunk %x for %s", e.Hash[:8], sr.Manifest.Version)
			}
		}
		ukiEntries = entries
		ukiIdxRaw = idxRaw
		ukiBytes = totalBytes
	}

	// Commit verified indices and zero-copy backing spans into Provider.
	if err := p.store.PutVerifiedIndex(wantSlotIdxB3, slotIdxRaw); err != nil {
		return SeedActiveResult{}, fmt.Errorf("save verified slot chunk index: %w", err)
	}
	if err := p.store.PutVerifiedIndex(wantUKIIdxB3, ukiIdxRaw); err != nil {
		return SeedActiveResult{}, fmt.Errorf("save verified UKI chunk index: %w", err)
	}
	p.RegisterIndexedFile(slotPath, slotEntries)
	if ukiBackingPath != "" {
		p.RegisterIndexedFile(ukiBackingPath, ukiEntries)
	}

	return SeedActiveResult{
		Seeded:     true,
		Version:    sr.Manifest.Version,
		Arch:       sr.Manifest.Arch,
		ActiveSlot: strings.TrimSpace(opts.ActiveSlot),
		SlotChunks: len(slotEntries),
		UKIChunks:  len(ukiEntries),
		SlotBytes:  slotBytes,
		UKIBytes:   ukiBytes,
	}, nil
}

func scanBackingFileLimit(path string, maxBytes uint64) (entries []ChunkEntry, idxRaw []byte, fullHash [32]byte, totalBytes uint64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, [32]byte{}, 0, err
	}
	defer f.Close()

	fullHash, totalBytes, err = ChunkStream(f, maxBytes, func(e ChunkEntry, _ []byte) error {
		entries = append(entries, e)
		return nil
	})
	if err != nil {
		return nil, nil, [32]byte{}, 0, err
	}
	return entries, EncodeChunkIndex(entries), fullHash, totalBytes, nil
}
