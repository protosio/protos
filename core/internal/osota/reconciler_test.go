package osota

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bokwoon95/sq"
	"github.com/protosio/protos/internal/config"
	"github.com/protosio/protos/internal/db"
	"github.com/protosio/protos/internal/hostinit"
	"github.com/protosio/protos/internal/pcrypto"
	"github.com/protosio/protos/internal/tasks"
	"github.com/protosio/protos/internal/testswarmion"
	"github.com/zeebo/blake3"
)

func TestLoadTrustedKeysSupportsBase64PEMAndFailsClosed(t *testing.T) {
	pub1, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub2, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	b64File := filepath.Join(dir, "keys.pub")
	content := "# Pinned release keys\n" + base64.StdEncoding.EncodeToString(pub1) + "\n"
	if err := os.WriteFile(b64File, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	pkixBytes, err := x509.MarshalPKIXPublicKey(pub2)
	if err != nil {
		t.Fatal(err)
	}
	pemFile := filepath.Join(dir, "key2.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pkixBytes})
	if err := os.WriteFile(pemFile, pemBytes, 0644); err != nil {
		t.Fatal(err)
	}

	keys, err := LoadTrustedKeys([]string{b64File, pemFile, filepath.Join(dir, "missing.pub")}, base64.StdEncoding.EncodeToString(pub1))
	if err != nil {
		t.Fatalf("LoadTrustedKeys: %v", err)
	}
	if len(keys) != 2 {
		t.Fatalf("loaded keys = %d, want 2 deduplicated keys", len(keys))
	}

	if _, err := LoadTrustedKeys([]string{filepath.Join(dir, "missing.pub")}, ""); err == nil {
		t.Fatal("expected fail-closed error when no trusted keys are configured")
	}
}

func TestMultiSourceSkipsUntrustedPeerAndFailsOverMissingChunks(t *testing.T) {
	trustedPub, trustedPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, untrustedPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	chunk1 := []byte("chunk-one-payload")
	chunk2 := []byte("chunk-two-payload")
	h1 := blake3.Sum256(chunk1)
	h2 := blake3.Sum256(chunk2)
	idxBytes := []byte("fake-index")
	idxHash := blake3.Sum256(idxBytes)
	zeros := hex.EncodeToString(make([]byte, 32))

	mf := ReleaseManifest{
		SchemaVersion:      ReleaseSchemaVersion,
		Version:            "0.2.0",
		Arch:               "amd64",
		SlotTotalBytes:     1024,
		SlotBLAKE3:         zeros,
		SlotChunkCount:     1,
		SlotChunkIndexHash: hex.EncodeToString(idxHash[:]),
		UKITotalBytes:      512,
		UKIBLAKE3:          zeros,
		UKIChunkCount:      1,
		UKIChunkIndexHash:  hex.EncodeToString(idxHash[:]),
		VerityRootHash:     zeros,
		VeritySalt:         "deadbeef",
		VerityDataBlocks:   1,
	}
	untrustedSR, err := SignRelease(mf, untrustedPriv)
	if err != nil {
		t.Fatal(err)
	}
	trustedSR, err := SignRelease(mf, trustedPriv)
	if err != nil {
		t.Fatal(err)
	}

	peerUntrusted := &fakeRemoteSource{release: &untrustedSR}
	peerPartial := &fakeRemoteSource{
		release: &trustedSR,
		indices: map[[32]byte][]byte{idxHash: idxBytes},
		chunks:  map[[32]byte][]byte{h1: chunk1}, // missing h2
	}
	peerBackup := &fakeRemoteSource{
		chunks: map[[32]byte][]byte{h2: chunk2},
	}

	ms := NewMultiSource([]RemoteSource{peerUntrusted, peerPartial, peerBackup}, []ed25519.PublicKey{trustedPub})
	sr, err := ms.FetchRelease(context.Background(), "amd64", "0.2.0")
	if err != nil {
		t.Fatalf("FetchRelease: %v", err)
	}
	if sr.SignerPubKey != trustedSR.SignerPubKey {
		t.Fatalf("expected trusted release signer, got %s", sr.SignerPubKey)
	}

	gotIdx, err := ms.FetchIndex(context.Background(), idxHash)
	if err != nil || string(gotIdx) != string(idxBytes) {
		t.Fatalf("FetchIndex got=%q err=%v", string(gotIdx), err)
	}

	received := map[[32]byte]string{}
	if err := ms.FetchChunks(context.Background(), [][32]byte{h1, h2}, func(h [32]byte, data []byte) error {
		received[h] = string(data)
		return nil
	}); err != nil {
		t.Fatalf("FetchChunks failover failed: %v", err)
	}
	if received[h1] != string(chunk1) || received[h2] != string(chunk2) {
		t.Fatalf("unexpected received chunks: %+v", received)
	}
}

func TestReconcilerStagesAndSchedulesRebootOnDesiredOSVersion(t *testing.T) {
	storeDB, localKey := newTestOTADB(t)
	localPeerID, err := db.PeerIDFromPublicKeyString(localKey.PublicString())
	if err != nil {
		t.Fatal(err)
	}
	machineID := insertOTATestMachine(t, storeDB, "scaleway-vm", localKey.PublicString(), "", "")
	otaStore, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	hostStatus := hostinit.HostOSStatus{
		Managed:       true,
		ActiveSlot:    "A",
		InactiveSlot:  "B",
		OSVersion:     "0.1.0",
		BootCommitted: false, // initially uncommitted -> reconciler must defer
	}
	var stageCalls atomic.Int32
	rebootedCh := make(chan string, 2)
	taskMgr := tasks.NewManager(storeDB)

	rec := NewReconciler(ReconcilerOptions{
		LocalPeerID: localPeerID,
		Arch:        "amd64",
		DB:          storeDB,
		Tasks:       taskMgr,
		Store:       otaStore,
		PeerSources: func() []RemoteSource {
			return []RemoteSource{&fakeRemoteSource{}}
		},
		QueryHostStatus: func(context.Context) (hostinit.HostOSStatus, error) {
			return hostStatus, nil
		},
		LoadTrustedKeys: func() ([]ed25519.PublicKey, error) {
			return []ed25519.PublicKey{pub}, nil
		},
		StageUpdate: func(_ context.Context, opts SystemUpdateOptions) (StageResult, error) {
			stageCalls.Add(1)
			if opts.TargetVersion != "0.2.0" {
				t.Errorf("TargetVersion = %q, want 0.2.0", opts.TargetVersion)
			}
			if opts.Reboot {
				t.Error("Reconciler must pass Reboot=false to StageSystemUpdate and schedule reboot after task persistence")
			}
			return StageResult{
				Version:          opts.TargetVersion,
				TargetSlot:       "B",
				StagedEntryName:  "protos-0.2.0+3-0.efi",
				VerityRootHash:   "abcd",
				SlotTotalBytes:   1000,
				SlotReusedLocal:  980,
				SlotFetchedBytes: 20,
				SlotDeltaPercent: 2.0,
			}, nil
		},
		RequestReboot: func(_ context.Context, reason string) error {
			rebootedCh <- reason
			return nil
		},
		RebootGraceDelay: 10 * time.Millisecond,
	})
	defer rec.Stop()

	// 1. No desired_os_version set -> no-op.
	rec.Notify()
	if err := taskMgr.RunPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if stageCalls.Load() != 0 {
		t.Fatalf("expected 0 stage calls when desired_os_version is empty")
	}

	// 2. Set desired_os_version="0.2.0", but current boot not yet committed -> must defer.
	setMachineDesiredOSVersion(t, storeDB, machineID, "0.2.0", "")
	rec.Notify()
	if err := taskMgr.RunPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if stageCalls.Load() != 0 {
		t.Fatalf("expected 0 stage calls while current boot is uncommitted")
	}

	// 3. Commit current boot -> reconciler stages 0.2.0 and schedules reboot!
	hostStatus.BootCommitted = true
	rec.Notify()
	if err := taskMgr.RunPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if stageCalls.Load() != 1 {
		t.Fatalf("stageCalls = %d, want 1", stageCalls.Load())
	}
	select {
	case reason := <-rebootedCh:
		if reason != "os_delta_update:0.2.0" {
			t.Fatalf("reboot reason = %q, want os_delta_update:0.2.0", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for scheduled reboot after staging")
	}

	// 4. Simulate reboot into Slot B v0.2.0 -> Notify must be idempotent no-op.
	hostStatus.ActiveSlot = "B"
	hostStatus.InactiveSlot = "A"
	hostStatus.OSVersion = "0.2.0"
	rec.Notify()
	if err := taskMgr.RunPending(context.Background()); err != nil {
		t.Fatal(err)
	}
	if stageCalls.Load() != 1 {
		t.Fatalf("expected no re-staging once running version matches desired; stageCalls=%d", stageCalls.Load())
	}
}

func newTestOTADB(t *testing.T) (*db.DB, *pcrypto.Key) {
	t.Helper()
	cfg := config.Get()
	previousP2PPort := cfg.P2PPort
	cfg.P2PPort = 0
	t.Cleanup(func() { cfg.P2PPort = previousP2PPort })

	workDir := t.TempDir()
	key, err := pcrypto.GetLocalKey(workDir)
	if err != nil {
		t.Fatalf("get local key: %v", err)
	}
	store, err := db.Open(workDir, "protos_osota_test", key, testswarmion.NewBorrowedLink(t, key))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Init(); err != nil {
		t.Fatalf("init db: %v", err)
	}
	return store, key
}

func insertOTATestMachine(t *testing.T, store *db.DB, name, pubKey, desiredOS, releaseURL string) string {
	t.Helper()
	id := db.MustNewUUIDv7()
	mIns := func() sq.InsertQuery {
		m := sq.New[db.MACHINE]("")
		return sq.InsertInto(m).ColumnValues(func(col *sq.Column) {
			col.SetString(m.ID, db.MustCanonicalUUID(id))
			col.SetString(m.NAME, name)
			col.SetString(m.KIND, "cloud_vm")
			col.SetString(m.DESIRED_STATUS, "running")
			col.SetInt(m.REPLICATION_PRIORITY, 100)
			col.SetString(m.DESIRED_OS_VERSION, desiredOS)
			col.SetString(m.OS_RELEASE_URL, releaseURL)
		})
	}
	cmmIns := func() sq.InsertQuery {
		c := sq.New[db.CLOUD_MACHINE_METADATA]("")
		return sq.InsertInto(c).ColumnValues(func(col *sq.Column) {
			col.SetString(c.ID, db.MustCanonicalUUID(id))
			col.SetString(c.CLOUD_ID, "test")
			col.SetString(c.PROVIDER_RESOURCE_ID, name)
			col.SetString(c.PUBLIC_IP, "127.0.0.1")
			col.SetString(c.LOCATION, "fr-par-1")
			col.SetString(c.ARCHITECTURE, "amd64")
			col.SetString(c.PUBLIC_KEY, pubKey)
		})
	}
	if _, err := db.InsertWithReceiptContext(context.Background(), store, mIns, cmmIns); err != nil {
		t.Fatalf("insert test machine: %v", err)
	}
	return id
}

func setMachineDesiredOSVersion(t *testing.T, store *db.DB, machineID, version, url string) {
	t.Helper()
	upd := func() sq.UpdateQuery {
		m := sq.New[db.MACHINE]("")
		return sq.Update(m).SetFunc(func(col *sq.Column) {
			col.SetString(m.DESIRED_OS_VERSION, version)
			col.SetString(m.OS_RELEASE_URL, url)
		}).Where(db.UUIDEq(m.ID, machineID))
	}
	if _, err := db.UpdateWithAvailabilityContext(context.Background(), store, upd); err != nil {
		t.Fatalf("update desired_os_version: %v", err)
	}
}

type fakeRemoteSource struct {
	release *SignedRelease
	indices map[[32]byte][]byte
	chunks  map[[32]byte][]byte
}

func (f *fakeRemoteSource) FetchRelease(context.Context, string, string) (SignedRelease, error) {
	if f.release == nil {
		return SignedRelease{}, os.ErrNotExist
	}
	return *f.release, nil
}

func (f *fakeRemoteSource) FetchIndex(_ context.Context, h [32]byte) ([]byte, error) {
	if raw, ok := f.indices[h]; ok {
		return raw, nil
	}
	return nil, os.ErrNotExist
}

func (f *fakeRemoteSource) FetchChunks(_ context.Context, hashes [][32]byte, onChunk func([32]byte, []byte) error) error {
	for _, h := range hashes {
		data, ok := f.chunks[h]
		if !ok {
			return errors.New("chunk missing")
		}
		if err := onChunk(h, data); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeRemoteSource) Stats() WireStats { return WireStats{} }
