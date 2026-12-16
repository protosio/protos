//go:build linux

package hostinit

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	ioctlBLKGETSIZE64       = 0x80081272
	ioctlBLKSSZGET          = 0x1268
	ioctlBLKPG              = 0x1269
	blkpgResizePartition    = 3
	ioctlBTRFSResize        = 0x50009403 // _IOW(0x94, 3, struct btrfs_ioctl_vol_args)
	btrfsVolArgsNameMaxSize = 4088
)

type blkpgIoctlArg struct {
	op      int32
	flags   int32
	datalen int32
	_pad    int32
	data    uintptr
}

type blkpgPartition struct {
	start   int64
	length  int64
	pno     int32
	devname [64]byte
	volname [64]byte
}

type btrfsIoctlVolArgs struct {
	fd   int64
	name [btrfsVolArgsNameMaxSize]byte
}

// GrowStatePartition checks whether the whole disk holding part ("PROTOSDATA") has
// unallocated capacity past partition 4, relocates the backup GPT header, extends the
// partition entry to the end of the disk, and notifies the kernel via BLKPG_RESIZE_PARTITION.
func GrowStatePartition(part PartitionInfo, logf func(string, ...any)) (GPTGrowResult, error) {
	parentDevPath, err := resolveParentDiskDev(part.DevName)
	if err != nil {
		return GPTGrowResult{}, fmt.Errorf("resolve parent disk for %s: %w", part.DevName, err)
	}

	diskFile, err := os.OpenFile(parentDevPath, os.O_RDWR, 0)
	if err != nil {
		return GPTGrowResult{}, fmt.Errorf("open parent disk %s: %w", parentDevPath, err)
	}
	defer diskFile.Close()

	var diskBytes uint64
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, diskFile.Fd(), ioctlBLKGETSIZE64, uintptr(unsafe.Pointer(&diskBytes))); errno != 0 {
		return GPTGrowResult{}, fmt.Errorf("BLKGETSIZE64(%s): %w", parentDevPath, errno)
	}
	var sectorSize int32
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, diskFile.Fd(), ioctlBLKSSZGET, uintptr(unsafe.Pointer(&sectorSize))); errno != 0 || sectorSize < 512 {
		sectorSize = 512
	}

	res, err := GrowGPTPartition(diskFile, diskBytes, uint64(sectorSize), part.PartName)
	if err != nil {
		return GPTGrowResult{}, err
	}
	if !res.Grown {
		return res, nil
	}
	if err := diskFile.Sync(); err != nil {
		return GPTGrowResult{}, fmt.Errorf("sync parent disk %s: %w", parentDevPath, err)
	}

	if res.NewBytes > res.OldBytes {
		p := blkpgPartition{
			start:  int64(res.StartBytes),
			length: int64(res.NewBytes),
			pno:    int32(res.PartNum),
		}
		arg := blkpgIoctlArg{
			op:      blkpgResizePartition,
			datalen: int32(unsafe.Sizeof(p)),
			data:    uintptr(unsafe.Pointer(&p)),
		}
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, diskFile.Fd(), ioctlBLKPG, uintptr(unsafe.Pointer(&arg))); errno != 0 {
			return res, fmt.Errorf("BLKPG_RESIZE_PARTITION(%s part %d): %w", parentDevPath, res.PartNum, errno)
		}
		logf("auto-grew GPT partition %s (%s) from %.2f GiB to %.2f GiB (disk=%.2f GiB)",
			part.PartName, part.DevPath,
			float64(res.OldBytes)/(1024*1024*1024),
			float64(res.NewBytes)/(1024*1024*1024),
			float64(res.DiskBytes)/(1024*1024*1024))
	} else {
		logf("relocated backup GPT header on %s to end of %.2f GiB disk",
			parentDevPath, float64(res.DiskBytes)/(1024*1024*1024))
	}
	return res, nil
}

func resolveParentDiskDev(partDevName string) (string, error) {
	realPartDir, err := filepath.EvalSymlinks(filepath.Join("/sys/class/block", partDevName))
	if err != nil {
		return "", err
	}
	parentDir := filepath.Dir(realPartDir)
	kv, err := readKeyValueFile(filepath.Join(parentDir, "uevent"))
	if err != nil {
		return "", err
	}
	if kv["DEVTYPE"] != "disk" {
		return "", fmt.Errorf("parent of %s has DEVTYPE=%q (want disk)", partDevName, kv["DEVTYPE"])
	}
	maj, err1 := strconv.ParseUint(kv["MAJOR"], 10, 32)
	min, err2 := strconv.ParseUint(kv["MINOR"], 10, 32)
	if err1 != nil || err2 != nil {
		return "", fmt.Errorf("invalid parent MAJOR/MINOR for %s", partDevName)
	}
	devName := kv["DEVNAME"]
	if devName == "" {
		devName = filepath.Base(parentDir)
	}
	devPath := filepath.Join("/dev", devName)
	if err := ensureBlockDevNode(devPath, uint32(maj), uint32(min)); err != nil {
		return "", err
	}
	return devPath, nil
}

// resizeBtrfsMax expands a mounted Btrfs filesystem to fill its underlying block device
// using the kernel BTRFS_IOC_RESIZE ioctl (no external btrfs CLI binary required).
func resizeBtrfsMax(mountPoint string, logf func(string, ...any)) error {
	f, err := os.Open(mountPoint)
	if err != nil {
		return err
	}
	defer f.Close()

	var args btrfsIoctlVolArgs
	copy(args.name[:], "max")
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, f.Fd(), ioctlBTRFSResize, uintptr(unsafe.Pointer(&args))); errno != 0 {
		return fmt.Errorf("BTRFS_IOC_RESIZE(%s, max): %w", mountPoint, errno)
	}
	logf("expanded Btrfs filesystem at %s to fill grown partition", mountPoint)
	return nil
}
