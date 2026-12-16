package osota

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	mathrand "math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	pb "github.com/protosio/protos/internal/hostinit/proto"
	"github.com/zeebo/blake3"
)

type mockStageStream struct {
	activeSlot []byte
	targetSlot []byte
	uki        bytes.Buffer
	header     *pb.StageOSUpdateHeader
	copied     uint64
	written    uint64
}

func (m *mockStageStream) Send(c *pb.StageOSUpdateChunk) error {
	switch p := c.Payload.(type) {
	case *pb.StageOSUpdateChunk_Header:
		m.header = p.Header
		m.targetSlot = make([]byte, p.Header.RootfsTotalBytes)
	case *pb.StageOSUpdateChunk_CopyFromActive:
		cp := p.CopyFromActive
		copy(m.targetSlot[cp.DstOffset:cp.DstOffset+cp.Length], m.activeSlot[cp.SrcOffset:cp.SrcOffset+cp.Length])
		m.copied += cp.Length
	case *pb.StageOSUpdateChunk_SlotData:
		sd := p.SlotData
		copy(m.targetSlot[sd.Offset:sd.Offset+uint64(len(sd.Data))], sd.Data)
		m.written += uint64(len(sd.Data))
	case *pb.StageOSUpdateChunk_UkiData:
		m.uki.Write(p.UkiData)
	}
	return nil
}

func (m *mockStageStream) CloseAndRecv() (*pb.StageOSUpdateResponse, error) {
	return &pb.StageOSUpdateResponse{
		TargetSlot:       "B",
		StagedEntryName:  "protos-" + m.header.Version + "+3-0.efi",
		VerityRootHash:   m.header.VerityRootHash,
		BytesWritten:     m.written,
		BytesCopiedLocal: m.copied,
	}, nil
}

func TestSignVerifyAndTamperRejection(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)

	h := hex.EncodeToString(make([]byte, 32))
	mf := ReleaseManifest{
		SchemaVersion:      ReleaseSchemaVersion,
		Version:            "0.2.0",
		Arch:               "arm64",
		Profile:            "prod",
		KernelVersion:      "6.12.121",
		SlotTotalBytes:     4096 * 100,
		SlotBLAKE3:         h,
		SlotChunkCount:     10,
		SlotChunkIndexHash: h,
		UKITotalBytes:      4096 * 10,
		UKIBLAKE3:          h,
		UKIChunkCount:      2,
		UKIChunkIndexHash:  h,
		VerityRootHash:     h,
		VeritySalt:         "abcd",
		VerityDataBlocks:   100,
		VerityDataBlkSize:  4096,
		VerityHashBlkSize:  4096,
	}

	signed, err := SignRelease(mf, priv)
	if err != nil {
		t.Fatalf("SignRelease: %v", err)
	}
	if err := VerifyRelease(signed, []ed25519.PublicKey{pub}); err != nil {
		t.Fatalf("VerifyRelease failed on valid manifest: %v", err)
	}

	// Untrusted signer key must be rejected.
	if err := VerifyRelease(signed, []ed25519.PublicKey{otherPub}); err == nil {
		t.Fatalf("expected error for untrusted signer key")
	}

	// Tampering any field must invalidate signature.
	tampered := signed
	tampered.Manifest.Version = "0.2.1"
	if err := VerifyRelease(tampered, []ed25519.PublicKey{pub}); err == nil {
		t.Fatalf("expected error for tampered manifest")
	}
}

func TestTwoHostLibp2pDeltaOTAUnder20Percent(t *testing.T) {
	ctx := context.Background()

	// Synthesize realistic 4 MiB OS v1 and OS v2 images where 256 KiB in the middle
	// changed AND grew by +17 KiB (shifting every subsequent block, just like an EROFS
	// rebuild when protosd changes!).
	rng := mathrand.New(mathrand.NewPCG(42, 99))
	slotV1 := make([]byte, 4*1024*1024)
	for i := range slotV1 {
		slotV1[i] = byte(rng.Uint32())
	}
	changedMid := make([]byte, 256*1024+17*1024)
	for i := range changedMid {
		changedMid[i] = byte(rng.Uint32())
	}
	slotV2 := make([]byte, 0, len(slotV1)+17*1024)
	slotV2 = append(slotV2, slotV1[:1500*1024]...)
	slotV2 = append(slotV2, changedMid...)
	slotV2 = append(slotV2, slotV1[1500*1024+256*1024:]...)

	ukiV1 := make([]byte, 512*1024)
	for i := range ukiV1 {
		ukiV1[i] = byte(rng.Uint32())
	}
	ukiV2 := append([]byte(nil), ukiV1...)
	copy(ukiV2[10000:14096], []byte("new-cmdline-and-signature"))

	// Seeder (Node 1) indexes OS v2 and signs the release manifest.
	seederDir := t.TempDir()
	slotV2Path := filepath.Join(seederDir, "slot-v2.img")
	ukiV2Path := filepath.Join(seederDir, "protos-0.2.0.efi")
	if err := os.WriteFile(slotV2Path, slotV2, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ukiV2Path, ukiV2, 0644); err != nil {
		t.Fatal(err)
	}

	seederStore, err := NewStore(filepath.Join(seederDir, "ota"))
	if err != nil {
		t.Fatal(err)
	}
	provider := NewProvider(seederStore)
	slotEntries, slotIdxHash, slotFullHash, slotBytes, err := provider.IndexBackingFile(slotV2Path)
	if err != nil {
		t.Fatal(err)
	}
	ukiEntries, ukiIdxHash, ukiFullHash, ukiBytes, err := provider.IndexBackingFile(ukiV2Path)
	if err != nil {
		t.Fatal(err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dummyVerity := blake3.Sum256(slotV2)
	signed, err := SignRelease(ReleaseManifest{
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
		VerityRootHash:     hex.EncodeToString(dummyVerity[:]),
		VeritySalt:         "00112233",
		VerityDataBlocks:   slotBytes / 4096,
		VerityDataBlkSize:  4096,
		VerityHashBlkSize:  4096,
	}, priv)
	if err != nil {
		t.Fatal(err)
	}
	if err := seederStore.PutRelease(signed); err != nil {
		t.Fatal(err)
	}

	// Spin up two real Noise-encrypted go-libp2p hosts on loopback.
	host1, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer host1.Close()
	host1.SetStreamHandler(ProtocolID, func(s network.Stream) {
		defer s.Close()
		provider.HandleStream(ctx, s)
	})

	host2, err := libp2p.New(libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))
	if err != nil {
		t.Fatal(err)
	}
	defer host2.Close()

	if err := host2.Connect(ctx, peer.AddrInfo{ID: host1.ID(), Addrs: host1.Addrs()}); err != nil {
		t.Fatalf("libp2p connect: %v", err)
	}

	// Node 2 runs StageDeltaUpdate against Node 1 using its active Slot A (slotV1) + active UKI (ukiV1).
	node2Store, err := NewStore(filepath.Join(t.TempDir(), "ota"))
	if err != nil {
		t.Fatal(err)
	}
	mockStream := &mockStageStream{activeSlot: slotV1}
	client := NewP2PClient(host2, host1.ID())

	res, err := StageDeltaUpdate(ctx, StageOptions{
		Arch:              "arm64",
		TargetVersion:     "0.2.0",
		TargetSlot:        "B",
		TrustedKeys:       []ed25519.PublicKey{pub},
		Source:            client,
		LocalStore:        node2Store,
		ActiveSlotReader:  bytes.NewReader(slotV1),
		ActiveSlotScanMax: uint64(len(slotV1)),
		ActiveUKIReader:   bytes.NewReader(ukiV1),
		OpenStageStream: func(context.Context) (StageStream, error) {
			return mockStream, nil
		},
	})
	if err != nil {
		t.Fatalf("StageDeltaUpdate: %v", err)
	}

	if !bytes.Equal(mockStream.targetSlot, slotV2) {
		t.Fatalf("reassembled Slot B does not match slotV2 byte-for-byte!")
	}
	if !bytes.Equal(mockStream.uki.Bytes(), ukiV2) {
		t.Fatalf("reassembled UKI does not match ukiV2 byte-for-byte!")
	}
	if res.SlotDeltaPercent >= 20.0 {
		t.Fatalf("expected slot delta transfer <20%%, got %.2f%% (fetched=%d total=%d)",
			res.SlotDeltaPercent, res.SlotFetchedBytes, res.SlotTotalBytes)
	}
	if res.UKIReusedLocal == 0 {
		t.Fatalf("expected active UKI chunks to be reused locally")
	}

	rawRes, _ := json.Marshal(res)
	t.Logf("2-node libp2p delta OTA verified: %s", string(rawRes))
}
