//go:build linux

// protos-stage1 is the tiny pure-Go initramfs (/init) for Protos Linux Server.
// It loads minimal storage/verity modules, verifies the active OS slot via kernel
// dm-verity, mounts the read-only EROFS root at /newroot, and switch_roots into
// /os/bin/protos-init.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/protosio/protos/internal/hostinit"
	"golang.org/x/sys/unix"
)

const (
	newRoot      = "/newroot"
	stage2Binary = "/os/bin/protos-init"
)

var earlyModules = []string{
	"virtio",
	"virtio_ring",
	"virtio_pci",
	"virtio_mmio",
	"virtio_blk",
	"virtio_scsi",
	"virtio_console",
	"nvme_core",
	"nvme",
	"libata",
	"ahci",
	"scsi_mod",
	"sd_mod",
	"dm_mod",
	"dm_bufio",
	"sha256_generic",
	"dm_verity",
	"crc32c_generic",
	"crc32c_intel",
	"lz4_decompress",
	"zstd_decompress",
	"erofs",
	"softdog",
}

func main() {
	if err := run(); err != nil {
		logf("FATAL: %v", err)
		logf("rebooting in 2s so UEFI boot-counting can recover/rollback")
		unix.Sync()
		time.Sleep(2 * time.Second)
		_ = unix.Reboot(unix.LINUX_REBOOT_CMD_RESTART)
		for {
			time.Sleep(time.Hour)
		}
	}
}

func run() error {
	if err := mountEarlyVirtualFS(); err != nil {
		return err
	}
	logf("starting initramfs (PID %d)", os.Getpid())

	rawCmdline, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return fmt.Errorf("read /proc/cmdline: %w", err)
	}
	params, err := hostinit.ParseCmdline(string(rawCmdline))
	if err != nil {
		return fmt.Errorf("parse /proc/cmdline: %w", err)
	}
	if err := params.ValidateForVerity(); err != nil {
		return fmt.Errorf("invalid verity boot parameters: %w", err)
	}
	logf("active slot=%s part=%s data_blocks=%d verity_root=%s mode=%s",
		params.Slot, params.SlotPartLabel(), params.VerityDataBlocks, params.VerityRoot[:16]+"...", params.VerityMode)

	loadEarlyModules()

	slotPart, err := hostinit.WaitForPartitionByLabel(params.SlotPartLabel(), 15*time.Second)
	if err != nil {
		return err
	}
	logf("found slot %s at %s (%d:%d)", params.Slot, slotPart.DevPath, slotPart.Major, slotPart.Minor)

	dmDev, err := hostinit.CreateVerityDevice("protos-root", slotPart.DevPath, params)
	if err != nil {
		return fmt.Errorf("activate dm-verity root: %w", err)
	}
	logf("activated dm-verity root device %s", dmDev)

	if err := os.MkdirAll(newRoot, 0755); err != nil {
		return fmt.Errorf("mkdir %s: %w", newRoot, err)
	}
	if err := unix.Mount(dmDev, newRoot, "erofs", unix.MS_RDONLY, ""); err != nil {
		return fmt.Errorf("mount EROFS root %s -> %s: %w", dmDev, newRoot, err)
	}
	logf("mounted verified read-only EROFS root at %s", newRoot)

	return switchRoot(newRoot, stage2Binary)
}

func mountEarlyVirtualFS() error {
	mounts := []struct {
		src    string
		target string
		fstype string
		flags  uintptr
		data   string
	}{
		{"proc", "/proc", "proc", unix.MS_NOSUID | unix.MS_NOEXEC | unix.MS_NODEV, ""},
		{"sysfs", "/sys", "sysfs", unix.MS_NOSUID | unix.MS_NOEXEC | unix.MS_NODEV, ""},
		{"devtmpfs", "/dev", "devtmpfs", unix.MS_NOSUID, "mode=0755"},
	}
	for _, m := range mounts {
		_ = os.MkdirAll(m.target, 0755)
		if err := unix.Mount(m.src, m.target, m.fstype, m.flags, m.data); err != nil && err != unix.EBUSY {
			return fmt.Errorf("mount %s (%s): %w", m.target, m.fstype, err)
		}
	}
	return nil
}

func loadEarlyModules() {
	ml, err := hostinit.NewModuleLoader("/lib/modules")
	if err != nil {
		logf("note: module loader skipped (%v)", err)
		return
	}
	for _, mod := range earlyModules {
		if err := ml.Load(mod); err != nil {
			logf("warn: module %s failed to load: %v", mod, err)
		}
	}
}

func switchRoot(root string, initPath string) error {
	for _, dir := range []string{"/dev", "/proc", "/sys"} {
		dst := filepath.Join(root, dir)
		if err := unix.Mount(dir, dst, "", unix.MS_MOVE, ""); err != nil {
			return fmt.Errorf("move mount %s -> %s: %w", dir, dst, err)
		}
	}

	// Best-effort cleanup of initramfs files on the old rootfs without crossing mount boundaries.
	var oldRootStat unix.Stat_t
	if err := unix.Stat("/", &oldRootStat); err == nil {
		cleanInitramfsDir("/", oldRootStat.Dev)
	}

	if err := unix.Chdir(root); err != nil {
		return fmt.Errorf("chdir %s: %w", root, err)
	}
	if err := unix.Mount(root, "/", "", unix.MS_MOVE, ""); err != nil {
		return fmt.Errorf("MS_MOVE %s -> /: %w", root, err)
	}
	if err := unix.Chroot("."); err != nil {
		return fmt.Errorf("chroot .: %w", err)
	}
	if err := unix.Chdir("/"); err != nil {
		return fmt.Errorf("chdir /: %w", err)
	}

	logf("switching to PID 1 %s", initPath)
	env := []string{
		"PATH=/os/bin",
		"HOME=/run",
		"TMPDIR=/tmp",
	}
	return unix.Exec(initPath, []string{initPath}, env)
}

func cleanInitramfsDir(dir string, rootDev uint64) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, de := range entries {
		name := de.Name()
		if dir == "/" && (name == "newroot" || name == "dev" || name == "proc" || name == "sys") {
			continue
		}
		p := filepath.Join(dir, name)
		var st unix.Stat_t
		if err := unix.Lstat(p, &st); err != nil || st.Dev != rootDev {
			continue
		}
		if st.Mode&unix.S_IFMT == unix.S_IFDIR {
			cleanInitramfsDir(p, rootDev)
			_ = os.Remove(p)
		} else {
			_ = os.Remove(p)
		}
	}
}

func logf(format string, args ...any) {
	msg := fmt.Sprintf("[protos-stage1] "+format+"\n", args...)
	if f, err := os.OpenFile("/dev/kmsg", os.O_WRONLY, 0); err == nil {
		_, _ = f.WriteString("<6>" + msg)
		_ = f.Close()
	}
	// Also write to console/stdout so QEMU & VZ serial logs always capture it.
	if !strings.HasSuffix(msg, "\n") {
		msg += "\n"
	}
	_, _ = os.Stdout.WriteString(msg)
}
