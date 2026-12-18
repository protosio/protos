//go:build linux

package osota

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/protosio/protos/internal/hostinit"
	pb "github.com/protosio/protos/internal/hostinit/proto"
)

// SeedActiveSystemSlot inspects the running Protos Linux Server via protos-init
// and, if a trusted signed OS release exists in Provider's Store matching the
// active slot's version and dm-verity root hash, registers the active slot
// partition (PROTOS-OS-A or PROTOS-OS-B) and cached UKI for zero-copy P2P seeding.
func SeedActiveSystemSlot(ctx context.Context, p *Provider, socketPath string, trustedKeys []ed25519.PublicKey) (SeedActiveResult, error) {
	if p == nil || p.store == nil {
		return SeedActiveResult{}, nil
	}
	var status hostinit.HostOSStatus
	var err error
	if strings.TrimSpace(socketPath) == "" {
		status, err = hostinit.QueryHostOSStatusIfManaged(ctx)
	} else {
		cli, conn, dialErr := hostinit.Dial(socketPath)
		if dialErr != nil {
			return SeedActiveResult{}, fmt.Errorf("dial protos-init: %w", dialErr)
		}
		defer conn.Close()
		resp, stErr := cli.HostStatus(ctx, &pb.HostStatusRequest{})
		if stErr != nil {
			return SeedActiveResult{}, fmt.Errorf("HostStatus: %w", stErr)
		}
		status = hostinit.HostOSStatus{
			Managed:        true,
			ActiveSlot:     resp.GetActiveSlot(),
			InactiveSlot:   resp.GetInactiveSlot(),
			OSVersion:      resp.GetOsVersion(),
			VerityRootHash: resp.GetVerityRootHash(),
			BootCommitted:  resp.GetBootCommitted(),
			BootEntryName:  resp.GetBootEntryName(),
		}
	}
	if err != nil {
		return SeedActiveResult{}, fmt.Errorf("query host OS status: %w", err)
	}
	if !status.Managed || strings.TrimSpace(status.OSVersion) == "" {
		return SeedActiveResult{Seeded: false}, nil
	}

	if len(trustedKeys) == 0 {
		trustedKeys, err = LoadDefaultTrustedKeys()
		if err != nil {
			return SeedActiveResult{}, err
		}
	}

	// Fast exit when no signed release exists for this running version yet
	// (avoids opening partitions or ESP unnecessarily on initial cloud images).
	if _, err := p.store.GetRelease(runtime.GOARCH, status.OSVersion); err != nil {
		if os.IsNotExist(err) {
			return SeedActiveResult{Seeded: false}, nil
		}
		return SeedActiveResult{}, err
	}

	activeLabel := hostinit.SlotPartLabel(status.ActiveSlot)
	if activeLabel == "" {
		return SeedActiveResult{}, fmt.Errorf("unknown active slot %q", status.ActiveSlot)
	}
	activePart, err := hostinit.WaitForPartitionByLabel(activeLabel, 5*time.Second)
	if err != nil {
		return SeedActiveResult{}, fmt.Errorf("locate active slot %s: %w", activeLabel, err)
	}

	var fallbackUKI []byte
	ukiPath := p.store.UKIPath(runtime.GOARCH, status.OSVersion)
	if _, statErr := os.Stat(ukiPath); statErr != nil && strings.TrimSpace(status.BootEntryName) != "" {
		_ = hostinit.WithESP(func(espDir string) error {
			raw, rErr := os.ReadFile(filepath.Join(espDir, "EFI", "Linux", status.BootEntryName))
			if rErr == nil {
				fallbackUKI = raw
			}
			return rErr
		})
	}

	return SeedActiveRelease(p, SeedActiveOptions{
		Arch:              runtime.GOARCH,
		RunningVersion:    status.OSVersion,
		ActiveSlot:        status.ActiveSlot,
		RunningVerityRoot: status.VerityRootHash,
		SlotPath:          activePart.DevPath,
		UKIPath:           ukiPath,
		FallbackUKIBytes:  fallbackUKI,
		TrustedKeys:       trustedKeys,
	})
}
