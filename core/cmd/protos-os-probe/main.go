//go:build linux

// protos-os-probe is a tiny test-mode workload binary substituted for /os/bin/protosd
// during Milestone 1 automated OS verification tests (read-only EROFS check, persistent
// Btrfs check, StageOSUpdate over /run/protos-init.sock, CommitBoot, and forced rollback).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/protosio/protos/internal/hostinit"
	pb "github.com/protosio/protos/internal/hostinit/proto"
	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type stagePlan struct {
	PlanID              string `json:"plan_id"`
	Version             string `json:"version"`
	TargetSlot          string `json:"target_slot"`
	SlotImagePath       string `json:"slot_image_path"`
	UKIPath             string `json:"uki_path"`
	VerityRootHash      string `json:"verity_root_hash"`
	VerityDataBlocks    uint64 `json:"verity_data_blocks"`
	VerityDataBlockSize uint32 `json:"verity_data_block_size"`
	VerityHashBlockSize uint32 `json:"verity_hash_block_size"`
	VeritySalt          string `json:"verity_salt"`
	BootTries           uint32 `json:"boot_tries"`
	TamperSlotOffset    int64  `json:"tamper_slot_offset,omitempty"` // if > 0, flip 1 byte in inactive slot AFTER staging
	RebootAfterCommit   bool   `json:"reboot_after_commit,omitempty"`
}

func main() {
	manifest, _ := hostinit.ReadManifest("")
	mode := manifest.Components["probe_mode"]
	if mode == "" {
		mode = "healthy"
	}

	fmt.Printf("[protos-os-probe] starting version=%s mode=%s\n", manifest.Version, mode)
	if mode == "crash" {
		fmt.Printf("[protos-os-probe] PROTOS_PROBE_CRASH version=%s exiting with code 1\n", manifest.Version)
		os.Exit(1)
	}

	// 1. Verify root filesystem is strictly read-only (dm-verity EROFS).
	if err := os.WriteFile("/os/should-fail", []byte("x"), 0644); err == nil {
		fmt.Printf("[protos-os-probe] PROTOS_PROBE_FAIL rootfs was writable!\n")
		os.Exit(2)
	}

	// 2. Verify persistent Btrfs /state is writable and record boot breadcrumb.
	stateMarker := "/state/protos/boot-history.log"
	_ = os.MkdirAll(filepath.Dir(stateMarker), 0755)
	if f, err := os.OpenFile(stateMarker, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644); err == nil {
		_, _ = fmt.Fprintf(f, "%s version=%s\n", time.Now().UTC().Format(time.RFC3339), manifest.Version)
		_ = f.Sync()
		_ = f.Close()
	} else {
		fmt.Printf("[protos-os-probe] PROTOS_PROBE_FAIL /state not writable: %v\n", err)
		os.Exit(2)
	}

	sock := os.Getenv("PROTOS_HOSTINIT_SOCKET")
	if sock == "" {
		sock = hostinit.DefaultSocketPath
	}

	conn, err := grpc.NewClient(
		"unix://"+sock,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", strings.TrimPrefix(addr, "unix://"))
		}),
	)
	if err != nil {
		fmt.Printf("[protos-os-probe] dial %s failed: %v\n", sock, err)
		os.Exit(1)
	}
	defer conn.Close()
	client := pb.NewHostInitClient(conn)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	status, err := client.HostStatus(ctx, &pb.HostStatusRequest{})
	cancel()
	if err != nil {
		fmt.Printf("[protos-os-probe] HostStatus failed: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("[protos-os-probe] PROTOS_OS_STATUS slot=%s version=%s committed=%v tries_left=%d tries_done=%d entry=%s fs=%s\n",
		status.ActiveSlot, status.OsVersion, status.BootCommitted, status.BootTriesLeft, status.BootTriesDone, status.BootEntryName, status.StateFilesystem)

	// 3. If this boot is provisional and mode == healthy, commit boot!
	justCommitted := false
	if !status.BootCommitted {
		commitCtx, commitCancel := context.WithTimeout(context.Background(), 20*time.Second)
		cResp, err := client.CommitBoot(commitCtx, &pb.CommitBootRequest{Reason: "protos-os-probe healthy"})
		commitCancel()
		if err != nil {
			fmt.Printf("[protos-os-probe] CommitBoot failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("[protos-os-probe] PROTOS_OS_COMMITTED slot=%s version=%s entry=%s\n",
			cResp.ActiveSlot, status.OsVersion, cResp.BootEntryName)
		status.BootCommitted = true
		status.BootEntryName = cResp.BootEntryName
		justCommitted = true
	}

	// If a previous stage plan requested a verification reboot after commit, do that once.
	rebootAfterCommitFlag := "/state/protos/reboot-after-commit"
	if justCommitted {
		if _, err := os.Stat(rebootAfterCommitFlag); err == nil {
			_ = os.Remove(rebootAfterCommitFlag)
			fmt.Printf("[protos-os-probe] PROTOS_REBOOT_AFTER_COMMIT slot=%s version=%s\n", status.ActiveSlot, status.OsVersion)
			rCtx, rCancel := context.WithTimeout(context.Background(), 10*time.Second)
			_, _ = client.Reboot(rCtx, &pb.RebootRequest{Mode: "reboot", Reason: "verify committed persistence"})
			rCancel()
			time.Sleep(30 * time.Second)
			return
		}
	}

	// 4. Check for an unapplied stage plan on /state/protos/stage-plan.json OR an attached vfat update disk (/dev/vdb, /dev/sdb).
	if plan, cleanup, ok := loadPendingStagePlan(); ok {
		defer cleanup()
		markPlanApplied(plan.PlanID)
		if plan.RebootAfterCommit {
			_ = os.WriteFile(rebootAfterCommitFlag, []byte("1\n"), 0644)
		}
		if err := executeStagePlan(client, plan); err != nil {
			fmt.Printf("[protos-os-probe] PROTOS_STAGE_FAIL: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("[protos-os-probe] PROTOS_STAGE_OK version=%s slot=%s triggering reboot\n", plan.Version, plan.TargetSlot)
		rCtx, rCancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, _ = client.Reboot(rCtx, &pb.RebootRequest{Mode: "reboot", Reason: "activate staged update"})
		rCancel()
		time.Sleep(30 * time.Second)
		return
	}

	// Print preserved boot history count so tests can prove /state survived A/B transitions.
	historyRaw, _ := os.ReadFile(stateMarker)
	historyLines := len(strings.Split(strings.TrimSpace(string(historyRaw)), "\n"))
	fmt.Printf("[protos-os-probe] PROTOS_OS_READY slot=%s version=%s committed=%v entry=%s boot_history_lines=%d\n",
		status.ActiveSlot, status.OsVersion, status.BootCommitted, status.BootEntryName, historyLines)

	// Power off cleanly if requested by /state/protos/auto-poweroff or probe_auto_poweroff.
	if _, err := os.Stat("/state/protos/auto-poweroff"); err == nil || manifest.Components["auto_poweroff"] == "1" {
		_ = os.Remove("/state/protos/auto-poweroff")
		pCtx, pCancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, _ = client.Reboot(pCtx, &pb.RebootRequest{Mode: "poweroff", Reason: "probe test complete"})
		pCancel()
	}
	select {}
}

func loadPendingStagePlan() (stagePlan, func(), bool) {
	noop := func() {}
	if raw, err := os.ReadFile("/state/protos/stage-plan.json"); err == nil {
		var p stagePlan
		if json.Unmarshal(raw, &p) == nil && p.Version != "" && !isPlanApplied(p.PlanID) {
			_ = os.Remove("/state/protos/stage-plan.json")
			return p, noop, true
		}
	}

	mnt := "/run/protos-upd-mnt"
	_ = os.MkdirAll(mnt, 0700)
	for _, dev := range []string{"/dev/vdb", "/dev/sdb", "/dev/nvme1n1"} {
		if err := unix.Mount(dev, mnt, "vfat", unix.MS_RDONLY, ""); err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(mnt, "stage-plan.json"))
		if err != nil {
			_ = unix.Unmount(mnt, 0)
			continue
		}
		var p stagePlan
		if err := json.Unmarshal(raw, &p); err != nil || p.Version == "" || isPlanApplied(p.PlanID) {
			_ = unix.Unmount(mnt, 0)
			continue
		}
		if !filepath.IsAbs(p.SlotImagePath) {
			p.SlotImagePath = filepath.Join(mnt, p.SlotImagePath)
		}
		if !filepath.IsAbs(p.UKIPath) {
			p.UKIPath = filepath.Join(mnt, p.UKIPath)
		}
		return p, func() { _ = unix.Unmount(mnt, 0) }, true
	}
	return stagePlan{}, noop, false
}

func isPlanApplied(id string) bool {
	if id == "" {
		return false
	}
	raw, err := os.ReadFile("/state/protos/applied-plans.log")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(line) == id {
			return true
		}
	}
	return false
}

func markPlanApplied(id string) {
	if id == "" {
		return
	}
	if f, err := os.OpenFile("/state/protos/applied-plans.log", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644); err == nil {
		_, _ = fmt.Fprintln(f, id)
		_ = f.Sync()
		_ = f.Close()
	}
}

func executeStagePlan(client pb.HostInitClient, plan stagePlan) error {
	slotFile, err := os.Open(plan.SlotImagePath)
	if err != nil {
		return fmt.Errorf("open slot image %s: %w", plan.SlotImagePath, err)
	}
	defer slotFile.Close()
	slotStat, err := slotFile.Stat()
	if err != nil {
		return err
	}

	ukiBytes, err := os.ReadFile(plan.UKIPath)
	if err != nil {
		return fmt.Errorf("read UKI %s: %w", plan.UKIPath, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	stream, err := client.StageOSUpdate(ctx)
	if err != nil {
		return fmt.Errorf("StageOSUpdate open stream: %w", err)
	}

	if err := stream.Send(&pb.StageOSUpdateChunk{
		Payload: &pb.StageOSUpdateChunk_Header{
			Header: &pb.StageOSUpdateHeader{
				Version:             plan.Version,
				TargetSlot:          plan.TargetSlot,
				RootfsTotalBytes:    uint64(slotStat.Size()),
				VerityRootHash:      plan.VerityRootHash,
				VerityDataBlocks:    plan.VerityDataBlocks,
				VerityDataBlockSize: plan.VerityDataBlockSize,
				VerityHashBlockSize: plan.VerityHashBlockSize,
				VeritySalt:          plan.VeritySalt,
				BootTries:           plan.BootTries,
				UkiTotalBytes:       uint64(len(ukiBytes)),
			},
		},
	}); err != nil {
		return fmt.Errorf("send header: %w", err)
	}

	buf := make([]byte, 512*1024)
	var offset uint64
	for {
		n, rErr := slotFile.Read(buf)
		if n > 0 {
			if err := stream.Send(&pb.StageOSUpdateChunk{
				Payload: &pb.StageOSUpdateChunk_SlotData{
					SlotData: &pb.SlotDataChunk{
						Offset: offset,
						Data:   append([]byte(nil), buf[:n]...),
					},
				},
			}); err != nil {
				return fmt.Errorf("send slot data at %d: %w", offset, err)
			}
			offset += uint64(n)
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return fmt.Errorf("read slot image: %w", rErr)
		}
	}

	// Stream UKI in 512 KiB chunks.
	for i := 0; i < len(ukiBytes); i += 512 * 1024 {
		end := i + 512*1024
		if end > len(ukiBytes) {
			end = len(ukiBytes)
		}
		if err := stream.Send(&pb.StageOSUpdateChunk{
			Payload: &pb.StageOSUpdateChunk_UkiData{
				UkiData: ukiBytes[i:end],
			},
		}); err != nil {
			return fmt.Errorf("send UKI chunk: %w", err)
		}
	}

	resp, err := stream.CloseAndRecv()
	if err != nil {
		return fmt.Errorf("StageOSUpdate finalize: %w", err)
	}
	fmt.Printf("[protos-os-probe] staged %s (%d bytes written)\n", resp.StagedEntryName, resp.BytesWritten)

	// Optional tamper-after-stage simulation (flips 1 byte directly on target slot block device).
	if plan.TamperSlotOffset > 0 {
		part, err := hostinit.WaitForPartitionByLabel(hostinit.SlotPartLabel(plan.TargetSlot), 5*time.Second)
		if err != nil {
			return fmt.Errorf("locate target slot for tamper test: %w", err)
		}
		f, err := os.OpenFile(part.DevPath, os.O_RDWR, 0)
		if err != nil {
			return fmt.Errorf("open %s for tamper test: %w", part.DevPath, err)
		}
		one := make([]byte, 1)
		if _, err := f.ReadAt(one, plan.TamperSlotOffset); err != nil {
			_ = f.Close()
			return err
		}
		one[0] ^= 0xff
		if _, err := f.WriteAt(one, plan.TamperSlotOffset); err != nil {
			_ = f.Close()
			return err
		}
		_ = f.Sync()
		_ = f.Close()
		fmt.Printf("[protos-os-probe] PROTOS_TAMPER_INJECTED slot=%s offset=%d\n", plan.TargetSlot, plan.TamperSlotOffset)
	}
	return nil
}
