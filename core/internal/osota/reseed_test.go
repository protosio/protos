package osota

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	mathrand "math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/zeebo/blake3"
)

// TestThreeNodeMeshOTACascadeAfterReboot proves true P2P mesh OS dissemination:
//   1. Node A publishes OS 0.2.0 and serves it to Node B (running 0.1.0).
//   2. Node B stages 0.2.0 into Slot B (with trailing block-device padding) and reboots.
//   3. Node A goes completely OFFLINE.
//   4. Node B runs SeedActiveRelease on its booted Slot B (zero-copy backing index).
//   5. Node C (running 0.1.0) upgrades 0.1.0 -> 0.2.0 purely from Node B over libp2p,
//      achieving >90% local slot reuse and byte-for-byte identical Slot B + UKI.
func TestThreeNodeMeshOTACascadeAfterReboot(t *testing.T) {
	ctx := context.Background()
	rng := mathrand.New(mathrand.NewPCG(77, 1337))

	slotV1 := make([]byte, 4*1024*1024)
	for i := range slotV1 {
		slotV1[i] = byte(rng.Uint32())
	}
	changed := make([]byte, 128*1024+9*1024)
	for i := range changed {
		changed[i] = byte(rng.Uint32())
	}
	slotV2 := make([]byte, 0, len(slotV1)+9*1024)
	slotV2 = append(slotV2, slotV1[:1024*1024]...)
	slotV2 = append(slotV2, changed...)
	slotV2 = append(slotV2, slotV1[1024*1024+128*1024:]...)

	ukiV1 := make([]byte, 256*1024)
	for i := range ukiV1 {
		ukiV1[i] = byte(rng.Uint32())
	}
	ukiV2 := append([]byte(nil), ukiV1...)
	copy(ukiV2[4096:8192], []byte("protos-0.2.0-uki-cmdline-and-signature"))

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verityRoot := hex.EncodeToString(bytes.Repeat([]byte{0x5a}, 32))

	// Node A: initial publisher.
	dirA := t.TempDir()
	slotV2Path := filepath.Join(dirA, "slot-v2.img")
	ukiV2Path := filepath.Join(dirA, "protos-0.2.0.efi")
	if err := os.WriteFile(slotV2Path, slotV2, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ukiV2Path, ukiV2, 0644); err != nil {
		t.Fatal(err)
	}
	storeA, err := NewStore(filepath.Join(dirA, "ota"))
	if err != nil {
		t.Fatal(err)
	}
	providerA := NewProvider(storeA)
	slotEntries, slotIdxHash, slotFullHash, slotBytes, err := providerA.IndexBackingFile(slotV2Path)
	if err != nil {
		t.Fatal(err)
	}
	ukiEntries, ukiIdxHash, ukiFullHash, ukiBytes, err := providerA.IndexBackingFile(ukiV2Path)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := SignRelease(ReleaseManifest{
		SchemaVersion:      ReleaseSchemaVersion,
		Version:            "0.2.0",
		Arch:               "amd64",
		Profile:            "prod",
		KernelVersion:      "6.12.121",
		SlotTotalBytes:     slotBytes,
		SlotBLAKE3:         hex.EncodeToString(slotFullHash[:]),
		SlotChunkCount:     uint32(len(slotEntries)),
		SlotChunkIndexHash: hex.EncodeToString(slotIdxHash[:]),
		UKITotalBytes:      ukiBytes,
		UKIBLAKE3:          hex.EncodeToString(ukiFullHash[:]),
		UKIChunkCount:      uint32(len(ukiEntries)),
		UKIChunkIndexHash:  hex.EncodeToString(ukiIdxHash[:]),
		VerityRootHash:     verityRoot,
		VeritySalt:         "deadbeef",
		VerityDataBlocks:   uint64(len(slotV2) / 4096),
		VerityDataBlkSize:  4096,
		VerityHashBlkSize:  4096,
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := storeA.PutRelease(signed); err != nil {
		t.Fatal(err)
	}

	hostA, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	hostA.SetStreamHandler(ProtocolID, func(s network.Stream) { providerA.HandleStream(ctx, s) })

	// Node B: upgrades 0.1.0 -> 0.2.0 from Node A.
	dirB := t.TempDir()
	storeB, err := NewStore(filepath.Join(dirB, "ota"))
	if err != nil {
		t.Fatal(err)
	}
	hostB, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer hostB.Close()
	if err := hostB.Connect(ctx, peer.AddrInfo{ID: hostA.ID(), Addrs: hostA.Addrs()}); err != nil {
		t.Fatal(err)
	}
	streamB := &mockStageStream{activeSlot: slotV1}
	resB, err := StageDeltaUpdate(ctx, StageOptions{
		Arch:             "amd64",
		TargetVersion:    "0.2.0",
		TargetSlot:       "B",
		TrustedKeys:      []ed25519.PublicKey{pub},
		Source:           NewP2PClient(hostB, hostA.ID()),
		LocalStore:       storeB,
		ActiveSlotReader: bytes.NewReader(slotV1),
		ActiveUKIReader:  bytes.NewReader(ukiV1),
		OpenStageStream:  func(context.Context) (StageStream, error) { return streamB, nil },
	})
	if err != nil {
		t.Fatalf("Node B StageDeltaUpdate failed: %v", err)
	}
	if !bytes.Equal(streamB.targetSlot, slotV2) || !bytes.Equal(streamB.uki.Bytes(), ukiV2) {
		t.Fatalf("Node B staged bytes mismatch")
	}
	if resB.SlotDeltaPercent >= 15 {
		t.Fatalf("Node B delta too large: %.2f%%", resB.SlotDeltaPercent)
	}

	// Simulate Node A going completely offline!
	_ = hostA.Close()

	// Simulate Node B rebooting into Slot B:
	// - Write Slot B with +512 KiB trailing zero padding (like a real 512 MiB partition).
	// - Reopen fresh Store + empty Provider (no in-memory backing spans).
	slotBDevPath := filepath.Join(dirB, "PROTOS-OS-B.dev")
	paddedSlotB := append(append([]byte(nil), streamB.targetSlot...), make([]byte, 512*1024)...)
	if err := os.WriteFile(slotBDevPath, paddedSlotB, 0644); err != nil {
		t.Fatal(err)
	}
	storeBAfterReboot, err := NewStore(filepath.Join(dirB, "ota"))
	if err != nil {
		t.Fatal(err)
	}
	providerB := NewProvider(storeBAfterReboot)
	seedRes, err := SeedActiveRelease(providerB, SeedActiveOptions{
		Arch:              "amd64",
		RunningVersion:    "0.2.0",
		ActiveSlot:        "B",
		RunningVerityRoot: verityRoot,
		SlotPath:          slotBDevPath,
		TrustedKeys:       []ed25519.PublicKey{pub},
	})
	if err != nil {
		t.Fatalf("Node B SeedActiveRelease after reboot failed: %v", err)
	}
	if !seedRes.Seeded || seedRes.SlotChunks == 0 || seedRes.UKIChunks == 0 {
		t.Fatalf("expected active-slot re-seed to succeed, got %+v", seedRes)
	}
	hostB.SetStreamHandler(ProtocolID, func(s network.Stream) { providerB.HandleStream(ctx, s) })

	// Node C: upgrades 0.1.0 -> 0.2.0 PURELY from Node B (while Node A is dead).
	dirC := t.TempDir()
	storeC, err := NewStore(filepath.Join(dirC, "ota"))
	if err != nil {
		t.Fatal(err)
	}
	hostC, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer hostC.Close()
	if err := hostC.Connect(ctx, peer.AddrInfo{ID: hostB.ID(), Addrs: hostB.Addrs()}); err != nil {
		t.Fatal(err)
	}
	streamC := &mockStageStream{activeSlot: slotV1}
	resC, err := StageDeltaUpdate(ctx, StageOptions{
		Arch:             "amd64",
		TargetVersion:    "0.2.0",
		TargetSlot:       "B",
		TrustedKeys:      []ed25519.PublicKey{pub},
		Source:           NewP2PClient(hostC, hostB.ID()),
		LocalStore:       storeC,
		ActiveSlotReader: bytes.NewReader(slotV1),
		ActiveUKIReader:  bytes.NewReader(ukiV1),
		OpenStageStream:  func(context.Context) (StageStream, error) { return streamC, nil },
	})
	if err != nil {
		t.Fatalf("Node C StageDeltaUpdate from re-seeded Node B failed: %v", err)
	}
	if !bytes.Equal(streamC.targetSlot, slotV2) {
		t.Fatalf("Node C staged Slot B does not match canonical v0.2.0")
	}
	if !bytes.Equal(streamC.uki.Bytes(), ukiV2) {
		t.Fatalf("Node C staged UKI does not match canonical v0.2.0")
	}
	if resC.SlotDeltaPercent >= 15 {
		t.Fatalf("Node C delta too large: %.2f%%", resC.SlotDeltaPercent)
	}
	chunksServed, bytesServed := providerB.ServedStats()
	if chunksServed == 0 || bytesServed == 0 {
		t.Fatalf("expected Node B to serve delta chunks to Node C, got chunks=%d bytes=%d", chunksServed, bytesServed)
	}
	t.Logf("3-node P2P mesh cascade verified: Node B served %d chunks (%d bytes) to Node C (%.2f%% slot delta) while Node A was offline",
		chunksServed, bytesServed, resC.SlotDeltaPercent)
}

func TestSeedActiveReleaseFailClosedChecks(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(filepath.Join(dir, "ota"))
	if err != nil {
		t.Fatal(err)
	}
	provider := NewProvider(store)

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	verityRoot := hex.EncodeToString(bytes.Repeat([]byte{0xab}, 32))

	slotData := bytes.Repeat([]byte("protos-slot-data-"), 4096)
	ukiData := bytes.Repeat([]byte("protos-uki-data-"), 512)
	slotPath := filepath.Join(dir, "slot.img")
	if err := os.WriteFile(slotPath, slotData, 0644); err != nil {
		t.Fatal(err)
	}

	// 1. No release in Store yet -> cleanly returns Seeded=false, err=nil.
	res, err := SeedActiveRelease(provider, SeedActiveOptions{
		Arch:              "arm64",
		RunningVersion:    "0.1.0",
		ActiveSlot:        "A",
		RunningVerityRoot: verityRoot,
		SlotPath:          slotPath,
		TrustedKeys:       []ed25519.PublicKey{pub},
	})
	if err != nil || res.Seeded {
		t.Fatalf("expected clean no-op when manifest missing, got res=%+v err=%v", res, err)
	}

	// Index & sign release.
	slotEntries, slotIdxHash, slotFullHash, slotBytes, err := store.IngestFile(slotPath)
	if err != nil {
		t.Fatal(err)
	}
	ukiEntries, ukiIdxHash, ukiFullHash, ukiBytes, err := store.IngestReader(bytes.NewReader(ukiData))
	if err != nil {
		t.Fatal(err)
	}
	sr, err := SignRelease(ReleaseManifest{
		SchemaVersion:      ReleaseSchemaVersion,
		Version:            "0.2.0",
		Arch:               "arm64",
		Profile:            "prod",
		KernelVersion:      "6.12.121",
		SlotTotalBytes:     slotBytes,
		SlotBLAKE3:         hex.EncodeToString(slotFullHash[:]),
		SlotChunkCount:     uint32(len(slotEntries)),
		SlotChunkIndexHash: hex.EncodeToString(slotIdxHash[:]),
		UKITotalBytes:      ukiBytes,
		UKIBLAKE3:          hex.EncodeToString(ukiFullHash[:]),
		UKIChunkCount:      uint32(len(ukiEntries)),
		UKIChunkIndexHash:  hex.EncodeToString(ukiIdxHash[:]),
		VerityRootHash:     verityRoot,
		VeritySalt:         "beef",
		VerityDataBlocks:   16,
		VerityDataBlkSize:  4096,
		VerityHashBlkSize:  4096,
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PutRelease(sr); err != nil {
		t.Fatal(err)
	}

	// 2. Untrusted key -> fail closed.
	if _, err := SeedActiveRelease(provider, SeedActiveOptions{
		Arch:              "arm64",
		RunningVersion:    "0.2.0",
		ActiveSlot:        "B",
		RunningVerityRoot: verityRoot,
		SlotPath:          slotPath,
		FallbackUKIBytes:  ukiData,
		TrustedKeys:       []ed25519.PublicKey{otherPub},
	}); err == nil {
		t.Fatalf("expected untrusted key to fail closed")
	}

	// 3. Verity root mismatch -> fail closed.
	if _, err := SeedActiveRelease(provider, SeedActiveOptions{
		Arch:              "arm64",
		RunningVersion:    "0.2.0",
		ActiveSlot:        "B",
		RunningVerityRoot: hex.EncodeToString(bytes.Repeat([]byte{0x01}, 32)),
		SlotPath:          slotPath,
		FallbackUKIBytes:  ukiData,
		TrustedKeys:       []ed25519.PublicKey{pub},
	}); err == nil {
		t.Fatalf("expected verity root mismatch to fail closed")
	}

	// 4. Tampered slot file -> fail closed.
	tamperedPath := filepath.Join(dir, "tampered.img")
	tampered := append([]byte(nil), slotData...)
	tampered[1234] ^= 0xff
	if err := os.WriteFile(tamperedPath, tampered, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := SeedActiveRelease(provider, SeedActiveOptions{
		Arch:              "arm64",
		RunningVersion:    "0.2.0",
		ActiveSlot:        "B",
		RunningVerityRoot: verityRoot,
		SlotPath:          tamperedPath,
		FallbackUKIBytes:  ukiData,
		TrustedKeys:       []ed25519.PublicKey{pub},
	}); err == nil {
		t.Fatalf("expected tampered slot bytes to fail closed")
	}

	// 5. Valid slot + FallbackUKIBytes (simulating ESP read) persists UKI and succeeds.
	res, err = SeedActiveRelease(NewProvider(store), SeedActiveOptions{
		Arch:              "arm64",
		RunningVersion:    "0.2.0",
		ActiveSlot:        "B",
		RunningVerityRoot: verityRoot,
		SlotPath:          slotPath,
		FallbackUKIBytes:  ukiData,
		TrustedKeys:       []ed25519.PublicKey{pub},
	})
	if err != nil || !res.Seeded {
		t.Fatalf("expected valid ESP fallback re-seed to succeed, got res=%+v err=%v", res, err)
	}
	persisted, err := os.ReadFile(store.UKIPath("arm64", "0.2.0"))
	if err != nil || blake3.Sum256(persisted) != ukiFullHash {
		t.Fatalf("expected verified FallbackUKIBytes to be persisted into Store.UKIPath")
	}
}
