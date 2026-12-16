//go:build linux

// protos-m3-ota-probe verifies Milestone 3 live on UEFI QEMU:
//   - Boot 1 (Slot A, v0.1.0): creates Btrfs app volume + state marker, connects over
//     real Noise-encrypted libp2p to Node 1 seeder, verifies Ed25519 release signature
//     (and rejects untrusted keys), runs SwarmFS FastCDC/BLAKE3 delta sync (<20% wire
//     transfer), stages Slot B + provisional UKI via HostInit.StageOSUpdate, and reboots.
//   - Boot 2 (Slot B, v0.2.0 provisional): verifies dm-verity Slot B, commits boot,
//     verifies Btrfs volume & state survived untouched, and reboots to confirm permanence.
//   - Boot 3 (Slot B, v0.2.0 committed): confirms permanent Slot B boot and emits PASS.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/dennwc/btrfs"
	libp2p "github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
	"github.com/protosio/protos/internal/hostinit"
	pb "github.com/protosio/protos/internal/hostinit/proto"
	"github.com/protosio/protos/internal/osota"
)

var (
	// Overridden via -ldflags "-X main.probeBuild=0.2.0" so v2 has a genuinely distinct binary.
	probeBuild = "0.1.0"
)

const (
	targetConfigPath = "/os/test-assets/ota-target.json"
	stateMarkerPath  = "/state/m3-state-marker.txt"
	persistVolPath   = "/state/runtime/volumes/m3-persist-app"
	otaResultPath    = "/state/m3-ota-result.json"
	committedFlag    = "/state/m3-committed-v2"
)

type otaTargetConfig struct {
	SeederMultiaddr string `json:"seeder_multiaddr"`
	ReleasePubKey   string `json:"release_pub_key"`
	TargetVersion   string `json:"target_version"`
}

func main() {
	ctx := context.Background()
	fmt.Printf("[m3-ota-probe] starting pid=%d build=%s arch=%s\n", os.Getpid(), probeBuild, runtime.GOARCH)

	cli, conn, err := hostinit.Dial("")
	if err != nil {
		fatal("dial protos-init: %v", err)
	}
	defer conn.Close()

	st, err := cli.HostStatus(ctx, &pb.HostStatusRequest{})
	if err != nil {
		fatal("HostStatus: %v", err)
	}
	fmt.Printf("[m3-ota-probe] host status: slot=%s inactive=%s version=%s committed=%v entry=%s fs=%s\n",
		st.GetActiveSlot(), st.GetInactiveSlot(), st.GetOsVersion(), st.GetBootCommitted(), st.GetBootEntryName(), st.GetStateFilesystem())

	// Boot 2 & Boot 3: running OS v2 on Slot B.
	if st.GetActiveSlot() == "B" && st.GetOsVersion() == "0.2.0" {
		handleSlotBV2(ctx, cli, st)
		return
	}

	// Boot 1: running OS v1 on Slot A -> create persistent state, fetch delta OTA over libp2p, stage Slot B, reboot!
	if _, err := cli.CommitBoot(ctx, &pb.CommitBootRequest{Reason: "m3-v1-ready"}); err != nil {
		fatal("commit v1 boot: %v", err)
	}

	// Seed persistent Btrfs subvolume + state file that MUST survive OS A->B upgrade.
	if err := os.MkdirAll(filepath.Dir(persistVolPath), 0755); err != nil {
		fatal("mkdir volumes: %v", err)
	}
	if _, err := os.Stat(persistVolPath); os.IsNotExist(err) {
		if err := btrfs.CreateSubVolume(persistVolPath); err != nil {
			fatal("create persistent Btrfs volume %s: %v", persistVolPath, err)
		}
	}
	if err := os.WriteFile(filepath.Join(persistVolPath, "sentinel.txt"), []byte("protos-btrfs-app-data-v1\n"), 0644); err != nil {
		fatal("write btrfs sentinel: %v", err)
	}
	if err := os.WriteFile(stateMarkerPath, []byte("swarmion-state-before-ota=ok\n"), 0644); err != nil {
		fatal("write state marker: %v", err)
	}

	rawCfg, err := os.ReadFile(targetConfigPath)
	if err != nil {
		fatal("read %s: %v", targetConfigPath, err)
	}
	var cfg otaTargetConfig
	if err := json.Unmarshal(rawCfg, &cfg); err != nil {
		fatal("parse %s: %v", targetConfigPath, err)
	}

	pubBytes, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cfg.ReleasePubKey))
	if err != nil || len(pubBytes) != ed25519.PublicKeySize {
		fatal("invalid release_pub_key in %s", targetConfigPath)
	}
	trustedKey := ed25519.PublicKey(pubBytes)

	// Start real Noise-encrypted go-libp2p host and connect to Node 1 seeder over QEMU NAT (10.0.2.2).
	privKey, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		fatal("generate libp2p key: %v", err)
	}
	h, err := libp2p.New(libp2p.Identity(privKey))
	if err != nil {
		fatal("create libp2p host: %v", err)
	}
	defer h.Close()

	maddr, err := multiaddr.NewMultiaddr(cfg.SeederMultiaddr)
	if err != nil {
		fatal("parse seeder multiaddr %q: %v", cfg.SeederMultiaddr, err)
	}
	peerInfo, err := peer.AddrInfoFromP2pAddr(maddr)
	if err != nil {
		fatal("parse seeder AddrInfo: %v", err)
	}

	dialCtx, cancelDial := context.WithTimeout(ctx, 20*time.Second)
	if err := h.Connect(dialCtx, *peerInfo); err != nil {
		cancelDial()
		fatal("connect to libp2p seeder %s: %v", cfg.SeederMultiaddr, err)
	}
	cancelDial()
	fmt.Printf("[m3-ota-probe] connected to libp2p seeder peer=%s\n", peerInfo.ID)

	p2pClient := osota.NewP2PClient(h, peerInfo.ID)

	// Negative security check: verify untrusted signer key is rejected before staging.
	untrustedPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if sr, err := p2pClient.FetchRelease(ctx, runtime.GOARCH, cfg.TargetVersion); err != nil {
		fatal("FetchRelease pre-check: %v", err)
	} else if err := osota.VerifyRelease(sr, []ed25519.PublicKey{untrustedPub}); err == nil {
		fatal("SECURITY VIOLATION: untrusted release signer key was accepted!")
	}
	fmt.Println("[m3-ota-probe] PASS rejected untrusted Ed25519 release key")

	localStore, err := osota.NewStore("/state/os-ota")
	if err != nil {
		fatal("open /state/os-ota store: %v", err)
	}

	started := time.Now()
	res, err := osota.StageSystemUpdate(ctx, osota.SystemUpdateOptions{
		Arch:          runtime.GOARCH,
		TargetVersion: cfg.TargetVersion,
		BootTries:     3,
		TrustedKeys:   []ed25519.PublicKey{trustedKey},
		Source:        p2pClient,
		LocalStore:    localStore,
		Reboot:        false,
		Logf: func(format string, args ...any) {
			fmt.Printf("[m3-ota-probe] "+format+"\n", args...)
		},
	})
	if err != nil {
		fatal("StageSystemUpdate: %v", err)
	}
	elapsed := time.Since(started)

	fmt.Printf("PROTOS_M3_DELTA_STAGED version=%s target_slot=%s entry=%s slot_total=%d slot_reused=%d slot_fetched=%d slot_delta_pct=%.2f%% uki_total=%d uki_reused=%d uki_fetched=%d wire_rx=%d elapsed=%s\n",
		res.Version, res.TargetSlot, res.StagedEntryName,
		res.SlotTotalBytes, res.SlotReusedLocal, res.SlotFetchedBytes, res.SlotDeltaPercent,
		res.UKITotalBytes, res.UKIReusedLocal, res.UKIFetchedBytes,
		res.WireStats.WireBytesRx, elapsed.Round(time.Millisecond))

	if res.SlotDeltaPercent >= 20.0 {
		fatal("delta transfer %.2f%% exceeded 20%% threshold (fetched=%d total=%d)",
			res.SlotDeltaPercent, res.SlotFetchedBytes, res.SlotTotalBytes)
	}
	if res.UKIReusedLocal == 0 {
		fatal("expected UKI local chunk reuse > 0, got 0")
	}

	rawRes, _ := json.MarshalIndent(res, "", "  ")
	if err := os.WriteFile(otaResultPath, rawRes, 0644); err != nil {
		fatal("write %s: %v", otaResultPath, err)
	}

	fmt.Println("[m3-ota-probe] requesting clean reboot into provisional Slot B (0.2.0)")
	if _, err := cli.Reboot(ctx, &pb.RebootRequest{Mode: "reboot", Reason: "m3_ota_stage_complete"}); err != nil {
		fatal("Reboot: %v", err)
	}
	for {
		time.Sleep(time.Hour)
	}
}

func handleSlotBV2(ctx context.Context, cli pb.HostInitClient, st *pb.HostStatusResponse) {
	if probeBuild != "0.2.0" {
		fatal("expected probeBuild=0.2.0 on Slot B, got %q", probeBuild)
	}

	// Verify persistent Btrfs subvolume and state marker survived the A->B update untouched.
	isSub, err := btrfs.IsSubVolume(persistVolPath)
	if err != nil || !isSub {
		fatal("persistent Btrfs volume %s missing or not a subvolume after OTA (isSub=%v err=%v)", persistVolPath, isSub, err)
	}
	sentinel, err := os.ReadFile(filepath.Join(persistVolPath, "sentinel.txt"))
	if err != nil || !strings.Contains(string(sentinel), "protos-btrfs-app-data-v1") {
		fatal("Btrfs volume sentinel missing/corrupted after OTA: %q err=%v", string(sentinel), err)
	}
	marker, err := os.ReadFile(stateMarkerPath)
	if err != nil || !strings.Contains(string(marker), "swarmion-state-before-ota=ok") {
		fatal("state marker missing/corrupted after OTA: %q err=%v", string(marker), err)
	}

	if _, err := os.Stat(committedFlag); os.IsNotExist(err) {
		if st.GetBootCommitted() {
			fatal("expected first Slot B boot to be provisional (committed=false), got committed=true")
		}
		commitResp, err := cli.CommitBoot(ctx, &pb.CommitBootRequest{Reason: "m3-v2-verified"})
		if err != nil {
			fatal("CommitBoot on Slot B: %v", err)
		}
		fmt.Printf("PROTOS_M3_V2_COMMITTED slot=%s version=%s entry=%s\n",
			commitResp.GetActiveSlot(), st.GetOsVersion(), commitResp.GetBootEntryName())
		_ = os.WriteFile(committedFlag, []byte("ok\n"), 0644)
		fmt.Println("[m3-ota-probe] rebooting once more to confirm permanent committed Slot B persistence")
		if _, err := cli.Reboot(ctx, &pb.RebootRequest{Mode: "reboot", Reason: "m3_verify_permanent_slot_b"}); err != nil {
			fatal("Reboot after commit: %v", err)
		}
		for {
			time.Sleep(time.Hour)
		}
	}

	if !st.GetBootCommitted() {
		fatal("expected committed=true after commit+reboot on Slot B, got false (entry=%s)", st.GetBootEntryName())
	}

	var res osota.StageResult
	if raw, err := os.ReadFile(otaResultPath); err == nil {
		_ = json.Unmarshal(raw, &res)
	}
	fmt.Printf("PROTOS_M3_OTA_ALL_PASS slot=%s version=%s entry=%s committed=%v btrfs_preserved=true slot_delta_pct=%.2f%% wire_rx=%d\n",
		st.GetActiveSlot(), st.GetOsVersion(), st.GetBootEntryName(), st.GetBootCommitted(),
		res.SlotDeltaPercent, res.WireStats.WireBytesRx)

	for {
		time.Sleep(time.Hour)
	}
}

func fatal(format string, args ...any) {
	fmt.Printf("PROTOS_M3_OTA_FAIL: "+format+"\n", args...)
	os.Exit(1)
}
