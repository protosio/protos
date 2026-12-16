//go:build linux

package hostinit

import (
	"context"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	inputEventSize = 24 // 64-bit Linux struct input_event: sec(8)+usec(8)+type(2)+code(2)+value(4)
	evKey          = 1
	keyPower       = 116
	keyPower2      = 356
	keyRestart     = 408
)

// WatchPowerButton monitors Linux input event devices (/dev/input/event*) for
// ACPI/GPIO KEY_POWER and KEY_RESTART presses and invokes onPowerAction once.
func WatchPowerButton(ctx context.Context, onPowerAction func(mode string, reason string), logf func(string, ...any)) {
	var once sync.Once
	trigger := func(mode, reason string) {
		once.Do(func() {
			if onPowerAction != nil {
				onPowerAction(mode, reason)
			}
		})
	}

	watched := make(map[string]bool)
	scan := func() int {
		entries, err := os.ReadDir("/sys/class/input")
		if err != nil {
			return 0
		}
		added := 0
		for _, de := range entries {
			name := de.Name()
			if !strings.HasPrefix(name, "event") || watched[name] {
				continue
			}
			devPath, devLabel, ok := resolveInputEventDev(name)
			if !ok {
				continue
			}
			f, err := os.OpenFile(devPath, os.O_RDONLY, 0)
			if err != nil {
				continue
			}
			watched[name] = true
			added++
			go watchInputEventFile(ctx, f, devPath, devLabel, trigger, logf)
		}
		return added
	}

	count := scan()
	if logf != nil {
		logf("watching %d input event device(s) for ACPI power button", count)
	}

	// Re-scan once after 2s in case ACPI/GPIO input devices finish probing late.
	go func() {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if extra := scan(); extra > 0 && logf != nil {
				logf("attached %d additional input event device(s) for ACPI power button", extra)
			}
		}
	}()
}

func resolveInputEventDev(eventName string) (devPath string, label string, ok bool) {
	sysDir := filepath.Join("/sys/class/input", eventName)
	kv, err := readKeyValueFile(filepath.Join(sysDir, "uevent"))
	if err != nil {
		return "", "", false
	}
	maj, err1 := strconv.ParseUint(kv["MAJOR"], 10, 32)
	min, err2 := strconv.ParseUint(kv["MINOR"], 10, 32)
	if err1 != nil || err2 != nil {
		return "", "", false
	}
	rel := kv["DEVNAME"]
	if rel == "" {
		rel = filepath.Join("input", eventName)
	}
	devPath = filepath.Join("/dev", rel)
	if err := ensureCharDevNode(devPath, uint32(maj), uint32(min)); err != nil {
		return "", "", false
	}
	if b, err := os.ReadFile(filepath.Join(sysDir, "device", "name")); err == nil {
		label = strings.TrimSpace(string(b))
	}
	return devPath, label, true
}

func ensureCharDevNode(path string, major, minor uint32) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	dev := int(unix.Mkdev(major, minor))
	if err := unix.Mknod(path, unix.S_IFCHR|0600, dev); err != nil && err != unix.EEXIST {
		return err
	}
	return nil
}

func watchInputEventFile(ctx context.Context, f *os.File, devPath, devLabel string, trigger func(mode, reason string), logf func(string, ...any)) {
	defer f.Close()
	go func() {
		<-ctx.Done()
		_ = f.Close()
	}()

	var ev [inputEventSize]byte
	for {
		if _, err := io.ReadFull(f, ev[:]); err != nil {
			return
		}
		evType := binary.LittleEndian.Uint16(ev[16:18])
		evCode := binary.LittleEndian.Uint16(ev[18:20])
		evVal := int32(binary.LittleEndian.Uint32(ev[20:24]))
		if evType != evKey || evVal != 1 {
			continue
		}
		switch evCode {
		case keyPower, keyPower2:
			if logf != nil {
				logf("received ACPI power button event on %s (device=%q)", devPath, devLabel)
			}
			trigger("poweroff", "acpi:KEY_POWER")
			return
		case keyRestart:
			if logf != nil {
				logf("received ACPI restart button event on %s (device=%q)", devPath, devLabel)
			}
			trigger("reboot", "acpi:KEY_RESTART")
			return
		}
	}
}
