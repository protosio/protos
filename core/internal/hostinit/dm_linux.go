//go:build linux

package hostinit

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	dmIoctlSize        = 312
	dmTargetSpecSize   = 40
	dmVersionMajor     = 4
	dmVersionMinor     = 0
	dmVersionPatch     = 0
	dmReadOnlyFlag     = 1 << 0
	dmIoctlBase        = 0xc138fd00
	dmDevCreateIoctl   = dmIoctlBase | 3
	dmDevRemoveIoctl   = dmIoctlBase | 4
	dmDevSuspendIoctl  = dmIoctlBase | 6
	dmTableLoadIoctl   = dmIoctlBase | 9
	dmControlPath      = "/dev/mapper/control"
	dmControlSysfsPath = "/sys/class/misc/device-mapper/dev"
)

// CreateVerityDevice activates a read-only dm-verity block device named dmName backed by
// backingDevPath (containing data + appended hash tree with no superblock) and returns
// the resulting /dev/dm-N block device path.
func CreateVerityDevice(dmName string, backingDevPath string, params BootParams) (string, error) {
	if err := params.ValidateForVerity(); err != nil {
		return "", err
	}
	if err := ensureDMControlNode(); err != nil {
		return "", err
	}

	var st unix.Stat_t
	if err := unix.Stat(backingDevPath, &st); err != nil {
		return "", fmt.Errorf("stat backing device %s: %w", backingDevPath, err)
	}
	devMajorMinor := fmt.Sprintf("%d:%d", unix.Major(uint64(st.Rdev)), unix.Minor(uint64(st.Rdev)))

	ctrlFD, err := unix.Open(dmControlPath, unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", fmt.Errorf("open %s: %w", dmControlPath, err)
	}
	defer unix.Close(ctrlFD)

	// 1. DM_DEV_CREATE
	createBuf := make([]byte, dmIoctlSize)
	initDMHeader(createBuf, dmName, dmReadOnlyFlag, 0)
	if err := dmIoctl(ctrlFD, dmDevCreateIoctl, createBuf); err != nil {
		return "", fmt.Errorf("DM_DEV_CREATE(%s): %w", dmName, err)
	}

	// 2. DM_TABLE_LOAD with verity target
	verityArgs := buildVerityTableArgs(devMajorMinor, params)
	sectors := (params.VerityDataBlocks * uint64(params.VerityDataBlockSize)) / 512

	paramBytes := append([]byte(verityArgs), 0)
	paddedLen := align8(dmTargetSpecSize + len(paramBytes))
	loadBuf := make([]byte, dmIoctlSize+paddedLen)
	initDMHeader(loadBuf, dmName, dmReadOnlyFlag, 1)

	spec := loadBuf[dmIoctlSize:]
	binary.LittleEndian.PutUint64(spec[0:8], 0)        // sector_start
	binary.LittleEndian.PutUint64(spec[8:16], sectors) // length in 512B sectors
	binary.LittleEndian.PutUint32(spec[16:20], 0)      // status
	binary.LittleEndian.PutUint32(spec[20:24], 0)      // next
	copy(spec[24:40], "verity")
	copy(spec[40:], paramBytes)

	if err := dmIoctl(ctrlFD, dmTableLoadIoctl, loadBuf); err != nil {
		_ = removeDMDevice(ctrlFD, dmName)
		return "", fmt.Errorf("DM_TABLE_LOAD(%s): %w (args=%q)", dmName, err, verityArgs)
	}

	// 3. DM_DEV_SUSPEND without DM_SUSPEND_FLAG => RESUME (activate loaded table)
	resumeBuf := make([]byte, dmIoctlSize)
	initDMHeader(resumeBuf, dmName, dmReadOnlyFlag, 0)
	if err := dmIoctl(ctrlFD, dmDevSuspendIoctl, resumeBuf); err != nil {
		_ = removeDMDevice(ctrlFD, dmName)
		return "", fmt.Errorf("DM_DEV_SUSPEND/resume(%s): %w", dmName, err)
	}

	dmDevNum := binary.LittleEndian.Uint64(resumeBuf[40:48])
	dmMajor := unix.Major(dmDevNum)
	dmMinor := unix.Minor(dmDevNum)

	devPath := fmt.Sprintf("/dev/dm-%d", dmMinor)
	if err := ensureBlockDevNode(devPath, dmMajor, dmMinor); err != nil {
		return "", err
	}

	// Wait briefly for sysfs/device node readiness.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(devPath); err == nil {
			return devPath, nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	return devPath, nil
}

func buildVerityTableArgs(devMajorMinor string, p BootParams) string {
	base := fmt.Sprintf(
		"1 %s %s %d %d %d %d sha256 %s %s",
		devMajorMinor,
		devMajorMinor,
		p.VerityDataBlockSize,
		p.VerityHashBlockSize,
		p.VerityDataBlocks,
		p.VerityHashStartBlock,
		p.VerityRoot,
		p.VeritySalt,
	)
	switch p.VerityMode {
	case "restart_on_corruption":
		return base + " 1 restart_on_corruption"
	case "panic_on_corruption":
		return base + " 1 panic_on_corruption"
	case "ignore_corruption":
		return base + " 1 ignore_corruption"
	default:
		return base
	}
}

func initDMHeader(buf []byte, name string, flags uint32, targetCount uint32) {
	binary.LittleEndian.PutUint32(buf[0:4], dmVersionMajor)
	binary.LittleEndian.PutUint32(buf[4:8], dmVersionMinor)
	binary.LittleEndian.PutUint32(buf[8:12], dmVersionPatch)
	binary.LittleEndian.PutUint32(buf[12:16], uint32(len(buf)))
	binary.LittleEndian.PutUint32(buf[16:20], dmIoctlSize)
	binary.LittleEndian.PutUint32(buf[20:24], targetCount)
	binary.LittleEndian.PutUint32(buf[28:32], flags)
	copy(buf[48:175], name) // leave byte 175 as NUL terminator
}

func dmIoctl(fd int, req uintptr, buf []byte) error {
	_, _, errno := unix.Syscall(
		unix.SYS_IOCTL,
		uintptr(fd),
		req,
		uintptr(unsafe.Pointer(&buf[0])),
	)
	if errno != 0 {
		return errno
	}
	return nil
}

func removeDMDevice(ctrlFD int, name string) error {
	buf := make([]byte, dmIoctlSize)
	initDMHeader(buf, name, 0, 0)
	return dmIoctl(ctrlFD, dmDevRemoveIoctl, buf)
}

func ensureDMControlNode() error {
	if _, err := os.Stat(dmControlPath); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dmControlPath), 0755); err != nil {
		return err
	}
	major, minor, err := readSysfsDevMajorMinor(dmControlSysfsPath)
	if err != nil {
		return fmt.Errorf("device-mapper control sysfs %s unavailable (is dm_mod loaded?): %w", dmControlSysfsPath, err)
	}
	dev := unix.Mkdev(major, minor)
	if err := unix.Mknod(dmControlPath, unix.S_IFCHR|0600, int(dev)); err != nil && err != unix.EEXIST {
		return fmt.Errorf("mknod %s (%d:%d): %w", dmControlPath, major, minor, err)
	}
	return nil
}

func ensureBlockDevNode(path string, major, minor uint32) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	dev := unix.Mkdev(major, minor)
	if err := unix.Mknod(path, unix.S_IFBLK|0600, int(dev)); err != nil && err != unix.EEXIST {
		return fmt.Errorf("mknod %s (%d:%d): %w", path, major, minor, err)
	}
	return nil
}

func readSysfsDevMajorMinor(path string) (uint32, uint32, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, err
	}
	majStr, minStr, ok := strings.Cut(strings.TrimSpace(string(raw)), ":")
	if !ok {
		return 0, 0, fmt.Errorf("invalid dev string %q", string(raw))
	}
	maj, err := strconv.ParseUint(majStr, 10, 32)
	if err != nil {
		return 0, 0, err
	}
	min, err := strconv.ParseUint(minStr, 10, 32)
	if err != nil {
		return 0, 0, err
	}
	return uint32(maj), uint32(min), nil
}

func align8(n int) int {
	return (n + 7) &^ 7
}
