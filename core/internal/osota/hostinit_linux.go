//go:build linux

package osota

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/protosio/protos/internal/hostinit"
	pb "github.com/protosio/protos/internal/hostinit/proto"
)

// SystemUpdateOptions runs a complete SwarmFS/BLAKE3 delta OS update against
// the live Protos Linux Server host via /run/protos-init.sock.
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

// StageSystemUpdate queries protos-init for the active/inactive slot, indexes the
// running active slot partition (and active UKI on PROTOS-ESP) locally with FastCDC,
// fetches only missing BLAKE3 chunks over P2P (or HTTPS fallback), verifies all hashes
// and the Ed25519 signature, streams CopyFromActive + delta chunks to HostInit.StageOSUpdate,
// and optionally triggers a clean reboot into the provisional slot.
func StageSystemUpdate(ctx context.Context, opts SystemUpdateOptions) (StageResult, error) {
	cli, conn, err := hostinit.Dial(opts.SocketPath)
	if err != nil {
		return StageResult{}, fmt.Errorf("dial protos-init: %w", err)
	}
	defer conn.Close()

	status, err := cli.HostStatus(ctx, &pb.HostStatusRequest{})
	if err != nil {
		return StageResult{}, fmt.Errorf("HostStatus: %w", err)
	}

	activeLabel := hostinit.SlotPartLabel(status.GetActiveSlot())
	if activeLabel == "" {
		return StageResult{}, fmt.Errorf("unknown active slot %q", status.GetActiveSlot())
	}
	activePart, err := hostinit.WaitForPartitionByLabel(activeLabel, 5_000_000_000)
	if err != nil {
		return StageResult{}, fmt.Errorf("locate active slot partition %s: %w", activeLabel, err)
	}
	activeFile, err := os.Open(activePart.DevPath)
	if err != nil {
		return StageResult{}, fmt.Errorf("open active slot %s: %w", activePart.DevPath, err)
	}
	defer activeFile.Close()

	// Best-effort read of the currently booted UKI from PROTOS-ESP so unchanged
	// kernel/initramfs chunks are also reused locally without P2P transfer.
	var activeUKIReader io.Reader
	if entryName := status.GetBootEntryName(); entryName != "" {
		var ukiBytes []byte
		_ = hostinit.WithESP(func(espDir string) error {
			raw, rErr := os.ReadFile(filepath.Join(espDir, "EFI", "Linux", entryName))
			if rErr == nil {
				ukiBytes = raw
			}
			return rErr
		})
		if len(ukiBytes) > 0 {
			activeUKIReader = bytes.NewReader(ukiBytes)
		}
	}

	res, err := StageDeltaUpdate(ctx, StageOptions{
		Arch:             opts.Arch,
		TargetVersion:    opts.TargetVersion,
		TargetSlot:       status.GetInactiveSlot(),
		BootTries:        opts.BootTries,
		TrustedKeys:      opts.TrustedKeys,
		Source:           opts.Source,
		FallbackSource:   opts.FallbackSource,
		LocalStore:       opts.LocalStore,
		ActiveSlotReader: activeFile,
		ActiveUKIReader:  activeUKIReader,
		OpenStageStream: func(streamCtx context.Context) (StageStream, error) {
			return cli.StageOSUpdate(streamCtx)
		},
		Logf: opts.Logf,
	})
	if err != nil {
		return StageResult{}, err
	}

	if opts.Reboot {
		if _, err := cli.Reboot(ctx, &pb.RebootRequest{
			Mode:   "reboot",
			Reason: fmt.Sprintf("os_delta_update:%s", res.Version),
		}); err != nil {
			return res, fmt.Errorf("schedule reboot after staging %s: %w", res.Version, err)
		}
	}
	return res, nil
}
