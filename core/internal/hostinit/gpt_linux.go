//go:build linux

package hostinit

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// PartitionInfo identifies a discovered block partition from sysfs.
type PartitionInfo struct {
	DevName  string // e.g. "vda2", "nvme0n1p2"
	DevPath  string // e.g. "/dev/vda2"
	PartName string // GPT PARTNAME, e.g. "PROTOS-OS-A"
	Major    uint32
	Minor    uint32
}

// FindPartitionByLabel scans /sys/class/block/*/uevent for a GPT partition with PARTNAME == label.
func FindPartitionByLabel(label string) (PartitionInfo, bool, error) {
	entries, err := os.ReadDir("/sys/class/block")
	if err != nil {
		return PartitionInfo{}, false, err
	}
	for _, de := range entries {
		ueventPath := filepath.Join("/sys/class/block", de.Name(), "uevent")
		kv, err := readKeyValueFile(ueventPath)
		if err != nil {
			continue
		}
		if kv["PARTNAME"] != label {
			continue
		}
		maj, err1 := strconv.ParseUint(kv["MAJOR"], 10, 32)
		min, err2 := strconv.ParseUint(kv["MINOR"], 10, 32)
		if err1 != nil || err2 != nil {
			continue
		}
		devName := kv["DEVNAME"]
		if devName == "" {
			devName = de.Name()
		}
		devPath := filepath.Join("/dev", devName)
		if err := ensureBlockDevNode(devPath, uint32(maj), uint32(min)); err != nil {
			return PartitionInfo{}, false, err
		}
		return PartitionInfo{
			DevName:  devName,
			DevPath:  devPath,
			PartName: label,
			Major:    uint32(maj),
			Minor:    uint32(min),
		}, true, nil
	}
	return PartitionInfo{}, false, nil
}

// WaitForPartitionByLabel polls sysfs until the named GPT partition appears or timeout expires.
func WaitForPartitionByLabel(label string, timeout time.Duration) (PartitionInfo, error) {
	deadline := time.Now().Add(timeout)
	for {
		info, ok, err := FindPartitionByLabel(label)
		if err == nil && ok {
			return info, nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return PartitionInfo{}, fmt.Errorf("partition %q not found within %s: %w", label, timeout, err)
			}
			return PartitionInfo{}, fmt.Errorf("partition %q not found within %s", label, timeout)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func readKeyValueFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	res := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if ok {
			res[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return res, sc.Err()
}
