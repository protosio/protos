package osota

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	pb "github.com/protosio/protos/internal/hostinit/proto"
	"github.com/zeebo/blake3"
)

// StageStream abstracts HostInit_StageOSUpdateClient so the delta updater can be
// driven against real protos-init on Linux and unit-tested cleanly on macOS.
type StageStream interface {
	Send(*pb.StageOSUpdateChunk) error
	CloseAndRecv() (*pb.StageOSUpdateResponse, error)
}

// StageOptions configures one SwarmFS/BLAKE3 P2P delta OS update staging run.
type StageOptions struct {
	Arch              string
	TargetVersion     string
	TargetSlot        string
	BootTries         uint32
	TrustedKeys       []ed25519.PublicKey
	Source            RemoteSource
	FallbackSource    RemoteSource
	LocalStore        *Store
	ActiveSlotReader  io.Reader
	ActiveSlotScanMax uint64
	ActiveUKIReader   io.Reader
	OpenStageStream   func(ctx context.Context) (StageStream, error)
	Logf              func(string, ...any)
}

// StageResult reports exact verified transfer and delta efficiency metrics.
type StageResult struct {
	Version          string
	TargetSlot       string
	StagedEntryName  string
	VerityRootHash   string
	SlotTotalBytes   uint64
	SlotReusedLocal  uint64
	SlotFetchedBytes uint64
	SlotDeltaPercent float64
	UKITotalBytes    uint64
	UKIReusedLocal   uint64
	UKIFetchedBytes  uint64
	WireStats        WireStats
}

// StageDeltaUpdate performs an end-to-end cryptographically verified delta OS update:
//   1. Fetches and verifies the Ed25519-signed ReleaseManifest against TrustedKeys.
//   2. Fetches and verifies the BLAKE3 FastCDC chunk indices for both slot and UKI.
//   3. Scans the active slot (and active UKI if provided) to build a local chunk map.
//   4. Fetches ONLY missing BLAKE3 chunks from Source (with optional FallbackSource),
//      caching every verified chunk in LocalStore so this node can seed peers.
//   5. Streams coalesced CopyFromActive + SlotData + UkiData chunks into HostInit.StageOSUpdate.
func StageDeltaUpdate(ctx context.Context, opts StageOptions) (StageResult, error) {
	if opts.Source == nil {
		return StageResult{}, fmt.Errorf("osota: remote source is required")
	}
	if opts.LocalStore == nil {
		return StageResult{}, fmt.Errorf("osota: local store is required")
	}
	if opts.OpenStageStream == nil {
		return StageResult{}, fmt.Errorf("osota: OpenStageStream callback is required")
	}
	if strings.TrimSpace(opts.Arch) == "" {
		opts.Arch = runtime.GOARCH
	}
	if opts.BootTries == 0 {
		opts.BootTries = 3
	}
	logf := opts.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}

	// 1. Fetch and verify Ed25519-signed release manifest.
	sr, err := fetchReleaseWithFallback(ctx, opts.Source, opts.FallbackSource, opts.Arch, opts.TargetVersion)
	if err != nil {
		return StageResult{}, fmt.Errorf("fetch release manifest: %w", err)
	}
	if err := VerifyRelease(sr, opts.TrustedKeys); err != nil {
		return StageResult{}, fmt.Errorf("verify release manifest: %w", err)
	}
	if sr.Manifest.Arch != opts.Arch {
		return StageResult{}, fmt.Errorf("release arch %q does not match host arch %q", sr.Manifest.Arch, opts.Arch)
	}
	_ = opts.LocalStore.PutRelease(sr)
	logf("verified Ed25519-signed OS release %s (%s, verity_root=%s...)",
		sr.Manifest.Version, sr.Manifest.Arch, sr.Manifest.VerityRootHash[:16])

	// 2. Fetch and verify BLAKE3 FastCDC chunk indices for slot and UKI.
	slotIdxHash, _ := ParseHex32(sr.Manifest.SlotChunkIndexHash)
	ukiIdxHash, _ := ParseHex32(sr.Manifest.UKIChunkIndexHash)

	slotIdxRaw, err := fetchOrCachedIndex(ctx, opts.LocalStore, opts.Source, opts.FallbackSource, slotIdxHash)
	if err != nil {
		return StageResult{}, fmt.Errorf("fetch slot chunk index: %w", err)
	}
	slotChunks, slotLen, err := DecodeChunkIndex(slotIdxRaw)
	if err != nil {
		return StageResult{}, fmt.Errorf("decode slot chunk index: %w", err)
	}
	if slotLen != sr.Manifest.SlotTotalBytes || uint32(len(slotChunks)) != sr.Manifest.SlotChunkCount {
		return StageResult{}, fmt.Errorf("slot chunk index metadata mismatch: len=%d/%d count=%d/%d",
			slotLen, sr.Manifest.SlotTotalBytes, len(slotChunks), sr.Manifest.SlotChunkCount)
	}

	ukiIdxRaw, err := fetchOrCachedIndex(ctx, opts.LocalStore, opts.Source, opts.FallbackSource, ukiIdxHash)
	if err != nil {
		return StageResult{}, fmt.Errorf("fetch UKI chunk index: %w", err)
	}
	ukiChunks, ukiLen, err := DecodeChunkIndex(ukiIdxRaw)
	if err != nil {
		return StageResult{}, fmt.Errorf("decode UKI chunk index: %w", err)
	}
	if ukiLen != sr.Manifest.UKITotalBytes || uint32(len(ukiChunks)) != sr.Manifest.UKIChunkCount {
		return StageResult{}, fmt.Errorf("uki chunk index metadata mismatch: len=%d/%d count=%d/%d",
			ukiLen, sr.Manifest.UKITotalBytes, len(ukiChunks), sr.Manifest.UKIChunkCount)
	}

	// 3. Scan active OS slot locally with SwarmFS FastCDC + BLAKE3.
	var localSlotIdx map[[32]byte]LocalSpan
	if opts.ActiveSlotReader != nil {
		scanMax := opts.ActiveSlotScanMax
		if scanMax == 0 {
			scanMax = sr.Manifest.SlotTotalBytes + 64*1024*1024
		}
		var scanned uint64
		localSlotIdx, scanned, err = IndexLocalStream(opts.ActiveSlotReader, scanMax)
		if err != nil {
			return StageResult{}, fmt.Errorf("index active OS slot: %w", err)
		}
		logf("indexed active OS slot locally (%d unique chunks across %d bytes)", len(localSlotIdx), scanned)
	}

	slotPlan := ComputeDeltaPlan(slotChunks, localSlotIdx, opts.LocalStore.HasChunk)
	logf("slot delta plan: total=%d reused_local=%d fetch=%d (%.2f%% over wire, %d missing chunks)",
		slotPlan.TotalBytes, slotPlan.LocalReuseBytes, slotPlan.FetchBytes, slotPlan.DeltaPercent(), len(slotPlan.MissingHashes))

	// Optional local UKI chunk reuse (if active UKI reader provided).
	var localUKIBuf []byte
	var localUKIIdx map[[32]byte]LocalSpan
	if opts.ActiveUKIReader != nil {
		if raw, rErr := io.ReadAll(opts.ActiveUKIReader); rErr == nil && len(raw) > 0 {
			localUKIBuf = raw
			localUKIIdx, _, _ = IndexLocalStream(bytes.NewReader(localUKIBuf), uint64(len(localUKIBuf)))
		}
	}
	ukiPlan := ComputeDeltaPlan(ukiChunks, localUKIIdx, opts.LocalStore.HasChunk)

	// 4. Fetch ONLY missing BLAKE3 chunks for slot and UKI (verifying BLAKE3 on every chunk).
	missingAll := make([][32]byte, 0, len(slotPlan.MissingHashes)+len(ukiPlan.MissingHashes))
	missingSeen := make(map[[32]byte]struct{}, len(slotPlan.MissingHashes)+len(ukiPlan.MissingHashes))
	for _, h := range slotPlan.MissingHashes {
		if _, ok := missingSeen[h]; !ok {
			missingSeen[h] = struct{}{}
			missingAll = append(missingAll, h)
		}
	}
	for _, h := range ukiPlan.MissingHashes {
		if _, ok := missingSeen[h]; !ok {
			missingSeen[h] = struct{}{}
			missingAll = append(missingAll, h)
		}
	}

	if len(missingAll) > 0 {
		if err := fetchChunksWithFallback(ctx, opts.Source, opts.FallbackSource, missingAll, func(h [32]byte, data []byte) error {
			return opts.LocalStore.PutChunk(h, data)
		}); err != nil {
			return StageResult{}, fmt.Errorf("fetch missing delta chunks: %w", err)
		}
	}

	// Reassemble and verify full UKI BLAKE3 before staging.
	ukiBuf := make([]byte, 0, sr.Manifest.UKITotalBytes)
	for _, op := range ukiPlan.Ops {
		if op.IsLocalCopy {
			start := op.Copy.SrcOffset
			end := start + op.Copy.Length
			if end > uint64(len(localUKIBuf)) {
				return StageResult{}, fmt.Errorf("local UKI copy span out of range")
			}
			ukiBuf = append(ukiBuf, localUKIBuf[start:end]...)
		} else {
			data, err := opts.LocalStore.GetChunk(op.Chunk.Hash)
			if err != nil {
				return StageResult{}, fmt.Errorf("read cached UKI chunk %x: %w", op.Chunk.Hash[:8], err)
			}
			ukiBuf = append(ukiBuf, data...)
		}
	}
	wantUKIB3, _ := ParseHex32(sr.Manifest.UKIBLAKE3)
	if got := blake3.Sum256(ukiBuf); got != wantUKIB3 {
		return StageResult{}, fmt.Errorf("reassembled UKI BLAKE3 mismatch: got %x want %x", got[:8], wantUKIB3[:8])
	}
	// Persist verified UKI binary in LocalStore so after rebooting into this slot
	// the node can immediately re-seed the full OS release (slot + UKI) to peers.
	if err := opts.LocalStore.PutUKI(sr.Manifest.Arch, sr.Manifest.Version, ukiBuf); err != nil {
		logf("warn: cache verified UKI for post-reboot P2P re-seeding: %v", err)
	}

	// 5. Stream coalesced CopyFromActive + delta SlotData + verified UKI to HostInit.StageOSUpdate.
	stream, err := opts.OpenStageStream(ctx)
	if err != nil {
		return StageResult{}, fmt.Errorf("open StageOSUpdate stream: %w", err)
	}
	if err := stream.Send(&pb.StageOSUpdateChunk{
		Payload: &pb.StageOSUpdateChunk_Header{
			Header: &pb.StageOSUpdateHeader{
				Version:            sr.Manifest.Version,
				TargetSlot:         opts.TargetSlot,
				VerityRootHash:     sr.Manifest.VerityRootHash,
				VeritySalt:         sr.Manifest.VeritySalt,
				VerityDataBlocks:   sr.Manifest.VerityDataBlocks,
				VerityDataBlockSize: sr.Manifest.VerityDataBlkSize,
				VerityHashBlockSize: sr.Manifest.VerityHashBlkSize,
				BootTries:          opts.BootTries,
				RootfsTotalBytes:   sr.Manifest.SlotTotalBytes,
				UkiTotalBytes:      sr.Manifest.UKITotalBytes,
			},
		},
	}); err != nil {
		return StageResult{}, fmt.Errorf("send StageOSUpdate header: %w", err)
	}

	for _, op := range slotPlan.Ops {
		if op.IsLocalCopy {
			if err := stream.Send(&pb.StageOSUpdateChunk{
				Payload: &pb.StageOSUpdateChunk_CopyFromActive{
					CopyFromActive: &pb.CopySlotRange{
						SrcOffset: op.Copy.SrcOffset,
						DstOffset: op.Copy.DstOffset,
						Length:    op.Copy.Length,
					},
				},
			}); err != nil {
				return StageResult{}, fmt.Errorf("send CopyFromActive dst=%d len=%d: %w", op.Copy.DstOffset, op.Copy.Length, err)
			}
		} else {
			data, err := opts.LocalStore.GetChunk(op.Chunk.Hash)
			if err != nil {
				return StageResult{}, fmt.Errorf("read cached slot chunk %x: %w", op.Chunk.Hash[:8], err)
			}
			if err := stream.Send(&pb.StageOSUpdateChunk{
				Payload: &pb.StageOSUpdateChunk_SlotData{
					SlotData: &pb.SlotDataChunk{
						Offset: op.Chunk.Offset,
						Data:   data,
					},
				},
			}); err != nil {
				return StageResult{}, fmt.Errorf("send SlotData offset=%d len=%d: %w", op.Chunk.Offset, len(data), err)
			}
		}
	}

	// Stream UKI in 256 KiB slices.
	const ukiSlice = 256 * 1024
	for off := 0; off < len(ukiBuf); off += ukiSlice {
		end := off + ukiSlice
		if end > len(ukiBuf) {
			end = len(ukiBuf)
		}
		if err := stream.Send(&pb.StageOSUpdateChunk{
			Payload: &pb.StageOSUpdateChunk_UkiData{
				UkiData: ukiBuf[off:end],
			},
		}); err != nil {
			return StageResult{}, fmt.Errorf("send UkiData offset=%d: %w", off, err)
		}
	}

	resp, err := stream.CloseAndRecv()
	if err != nil {
		return StageResult{}, fmt.Errorf("finalize StageOSUpdate: %w", err)
	}

	wireStats := opts.Source.Stats()
	if opts.FallbackSource != nil {
		fb := opts.FallbackSource.Stats()
		wireStats.RequestsSent += fb.RequestsSent
		wireStats.ChunksFetched += fb.ChunksFetched
		wireStats.WireBytesRx += fb.WireBytesRx
		wireStats.WireBytesTx += fb.WireBytesTx
	}

	return StageResult{
		Version:          sr.Manifest.Version,
		TargetSlot:       resp.GetTargetSlot(),
		StagedEntryName:  resp.GetStagedEntryName(),
		VerityRootHash:   resp.GetVerityRootHash(),
		SlotTotalBytes:   slotPlan.TotalBytes,
		SlotReusedLocal:  slotPlan.LocalReuseBytes,
		SlotFetchedBytes: slotPlan.FetchBytes,
		SlotDeltaPercent: slotPlan.DeltaPercent(),
		UKITotalBytes:    ukiPlan.TotalBytes,
		UKIReusedLocal:   ukiPlan.LocalReuseBytes,
		UKIFetchedBytes:  ukiPlan.FetchBytes,
		WireStats:        wireStats,
	}, nil
}

func fetchReleaseWithFallback(ctx context.Context, primary, fallback RemoteSource, arch, version string) (SignedRelease, error) {
	sr, err := primary.FetchRelease(ctx, arch, version)
	if err == nil {
		return sr, nil
	}
	if fallback != nil {
		if fb, fbErr := fallback.FetchRelease(ctx, arch, version); fbErr == nil {
			return fb, nil
		}
	}
	return SignedRelease{}, err
}

func fetchOrCachedIndex(ctx context.Context, store *Store, primary, fallback RemoteSource, hash [32]byte) ([]byte, error) {
	if raw, err := store.GetIndex(hash); err == nil {
		return raw, nil
	}
	raw, err := primary.FetchIndex(ctx, hash)
	if err != nil && fallback != nil {
		raw, err = fallback.FetchIndex(ctx, hash)
	}
	if err != nil {
		return nil, err
	}
	if err := store.PutVerifiedIndex(hash, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func fetchChunksWithFallback(ctx context.Context, primary, fallback RemoteSource, hashes [][32]byte, onChunk func([32]byte, []byte) error) error {
	err := primary.FetchChunks(ctx, hashes, onChunk)
	if err == nil || fallback == nil {
		return err
	}
	return fallback.FetchChunks(ctx, hashes, onChunk)
}

// OpenActiveSlotDevice opens the read-only active OS slot device on Linux (/dev/...),
// or returns an error on non-Linux systems.
func OpenFileReadOnly(path string) (*os.File, error) {
	return os.Open(path)
}
