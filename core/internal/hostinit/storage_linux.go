//go:build linux

package hostinit

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const (
	StateMountPoint = "/state"
	ESPMountPoint   = "/run/protos-esp"
	EFIVarsDir      = "/sys/firmware/efi/efivars"
)

var btrfsMagic = []byte("_BHRfS_M")

// MountStatePartition locates PROTOSDATA, auto-grows it to fill enlarged disks,
// unlocks or formats LUKS2+TPM2 encryption when available, formats it as Btrfs
// if blank on first boot, mounts it at /state (expanding existing LUKS2 and
// Btrfs layers online when grown), and creates standard state subdirectories.
func MountStatePartition(stateEncryptMode string, logf func(string, ...any)) (encrypted bool, fsType string, err error) {
	part, err := WaitForPartitionByLabel("PROTOSDATA", 10*time.Second)
	if err != nil {
		return false, "", fmt.Errorf("locate PROTOSDATA: %w", err)
	}

	growRes, growErr := GrowStatePartition(part, logf)
	if growErr != nil {
		logf("warn: auto-grow %s skipped: %v", part.DevPath, growErr)
	}

	blockDev, isEncrypted, err := OpenOrFormatLUKSState(part.DevPath, stateEncryptMode, logf)
	if err != nil {
		return false, "", fmt.Errorf("prepare encrypted state on %s: %w", part.DevPath, err)
	}
	if isEncrypted && growRes.Grown && growRes.NewBytes > growRes.OldBytes {
		if rErr := ResizeLUKSState(logf); rErr != nil {
			logf("warn: LUKS2 online resize failed: %v", rErr)
		}
	}

	isBtrfs, err := hasBtrfsSuperblock(blockDev)
	if err != nil {
		return isEncrypted, "", fmt.Errorf("probe %s: %w", blockDev, err)
	}
	if !isBtrfs {
		logf("first boot: formatting %s as Btrfs (label PROTOSDATA, encrypted=%v)", blockDev, isEncrypted)
		mkfsBin := "/os/bin/mkfs.btrfs"
		cmd := exec.Command(mkfsBin, "-f", "-L", "PROTOSDATA", blockDev)
		if out, err := cmd.CombinedOutput(); err != nil {
			return isEncrypted, "", fmt.Errorf("mkfs.btrfs %s: %w (output: %s)", blockDev, err, string(out))
		}
	}

	if err := os.MkdirAll(StateMountPoint, 0755); err != nil {
		return isEncrypted, "", err
	}
	if err := unix.Mount(blockDev, StateMountPoint, "btrfs", unix.MS_NOATIME, "compress=zstd"); err != nil {
		// Retry without compress=zstd if zstd module wasn't built-in.
		if err2 := unix.Mount(blockDev, StateMountPoint, "btrfs", unix.MS_NOATIME, ""); err2 != nil {
			return isEncrypted, "", fmt.Errorf("mount %s at %s: %w (fallback: %v)", blockDev, StateMountPoint, err, err2)
		}
	}

	if isBtrfs && growRes.Grown && growRes.NewBytes > growRes.OldBytes {
		if rErr := resizeBtrfsMax(StateMountPoint, logf); rErr != nil {
			logf("warn: Btrfs online resize at %s failed: %v", StateMountPoint, rErr)
		}
	}

	for _, sub := range []string{
		"protos",
		"protos/tmp",
		"layers",
		"sandboxes",
		"volumes",
		"logs",
	} {
		if err := os.MkdirAll(filepath.Join(StateMountPoint, sub), 0755); err != nil {
			return isEncrypted, "", err
		}
	}

	var st unix.Statfs_t
	if err := unix.Statfs(StateMountPoint, &st); err == nil && st.Bsize > 0 {
		totalGiB := float64(st.Blocks) * float64(st.Bsize) / (1024 * 1024 * 1024)
		availGiB := float64(st.Bavail) * float64(st.Bsize) / (1024 * 1024 * 1024)
		logf("mounted persistent Btrfs state at %s (%s, encrypted=%v, total=%.2f GiB avail=%.2f GiB)", StateMountPoint, blockDev, isEncrypted, totalGiB, availGiB)
	} else {
		logf("mounted persistent Btrfs state at %s (%s, encrypted=%v)", StateMountPoint, blockDev, isEncrypted)
	}
	return isEncrypted, "btrfs", nil
}

func hasBtrfsSuperblock(devPath string) (bool, error) {
	f, err := os.Open(devPath)
	if err != nil {
		return false, err
	}
	defer f.Close()
	buf := make([]byte, len(btrfsMagic))
	if _, err := f.ReadAt(buf, 65536+64); err != nil {
		return false, err
	}
	return bytes.Equal(buf, btrfsMagic), nil
}

// WithESP mounts PROTOS-ESP temporarily with 0644 file permissions (required for
// systemd-boot FAT32 filename boot counting), runs fn(espRoot), syncs, and unmounts.
func WithESP(fn func(espDir string) error) error {
	part, err := WaitForPartitionByLabel("PROTOS-ESP", 5*time.Second)
	if err != nil {
		return fmt.Errorf("locate PROTOS-ESP: %w", err)
	}
	if err := os.MkdirAll(ESPMountPoint, 0700); err != nil {
		return err
	}
	// umask=0022 ensures files on vfat have write bits (0644) so UEFI firmware can rename them.
	if err := unix.Mount(part.DevPath, ESPMountPoint, "vfat", unix.MS_NOATIME, "umask=0022"); err != nil {
		return fmt.Errorf("mount ESP %s: %w", part.DevPath, err)
	}
	defer func() {
		unix.Sync()
		_ = unix.Unmount(ESPMountPoint, 0)
	}()
	return fn(ESPMountPoint)
}

// DetectBootEntry determines the active systemd-boot UKI entry from efivarfs
// (LoaderBootCountPath / LoaderEntrySelected) or falls back to scanning PROTOS-ESP.
func DetectBootEntry(logf func(string, ...any)) BootEntry {
	// Ensure efivarfs is mounted.
	if _, err := os.Stat(EFIVarsDir); err == nil {
		_ = unix.Mount("efivarfs", EFIVarsDir, "efivarfs", unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NOEXEC|unix.MS_NODEV, "")
	}

	if raw, err := os.ReadFile(filepath.Join(EFIVarsDir, LoaderBootCountPathVar)); err == nil {
		if pathStr, decErr := DecodeEFIVarUTF16(raw); decErr == nil && pathStr != "" {
			if entry, parseErr := ParseBootEntry(pathStr); parseErr == nil {
				logf("detected provisional boot from LoaderBootCountPath: %s (tries_left=%d tries_done=%d)",
					entry.FileName, entry.TriesLeft, entry.TriesDone)
				return entry
			}
		}
	}

	if raw, err := os.ReadFile(filepath.Join(EFIVarsDir, LoaderEntrySelectedVar)); err == nil {
		if entryStr, decErr := DecodeEFIVarUTF16(raw); decErr == nil && entryStr != "" {
			if entry, parseErr := ParseBootEntry(entryStr); parseErr == nil {
				logf("detected boot entry from LoaderEntrySelected: %s (provisional=%v)", entry.FileName, entry.Provisional)
				return entry
			}
		}
	}

	var fallback BootEntry
	_ = WithESP(func(espDir string) error {
		if found, ok, err := FindProvisionalEntry(filepath.Join(espDir, "EFI", "Linux")); err == nil && ok {
			fallback = found
			logf("detected provisional boot entry by scanning ESP: %s", found.FileName)
		}
		return nil
	})
	return fallback
}
