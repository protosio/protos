//go:build linux

// protos-init is the minimal Go PID 1 for Protos Linux Server.
// It runs strictly offline (local Unix socket only, zero network listeners),
// mounts /state (Btrfs), brings up base networking and typed metadata,
// supervises protosd, enforces health-gated UEFI A/B boot commits, and
// owns clean reboot/rollback.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/protosio/protos/internal/hostinit"
	"golang.org/x/sys/unix"
)

var runtimeModules = []string{
	"crc32c_generic",
	"crc32c_intel",
	"xxhash_generic",
	"blake2b_generic",
	"zstd_compress",
	"zstd_decompress",
	"btrfs",
	"efivarfs",
	"vfat",
	"nls_cp437",
	"nls_iso8859_1",
	"nls_ascii",
	"nls_utf8",
	"iso9660",
	"virtio_net",
	"e1000",
	"e1000e",
	"igb",
	"r8169",
	"wireguard",
	"veth",
	"tun",
	"nf_tables",
	"nft_nat",
	"nft_ct",
	"nft_reject",
	"nft_reject_inet",
	"nft_reject_ipv4",
	"nft_reject_ipv6",
	"overlay",
	"cryptd",
	"aes_ti",
	"aes_ce_cipher",
	"aes_ce_blk",
	"aes_neon_blk",
	"sha256_arm64",
	"aesni_intel",
	"sha256_ssse3",
	"xts",
	"essiv",
	"algif_skcipher",
	"algif_hash",
	"algif_aead",
	"dm_crypt",
	"softdog",
	"iTCO_wdt",
	"evdev",
	"button",
	"gpio_keys",
	"tpm_tis",
	"tpm_crb",
	"kvm",
	"kvm_intel",
	"kvm_amd",
}

type initLogger struct {
	mu      sync.Mutex
	console io.Writer
	logFile *os.File
}

func (l *initLogger) printf(format string, args ...any) {
	msg := fmt.Sprintf("[protos-init] "+format+"\n", args...)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.console != nil {
		_, _ = io.WriteString(l.console, msg)
	}
	if l.logFile != nil {
		_, _ = l.logFile.WriteString(msg)
	}
}

func (l *initLogger) attachFile(path string) {
	_ = os.MkdirAll(filepath.Dir(path), 0755)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return
	}
	l.mu.Lock()
	l.logFile = f
	l.mu.Unlock()
}

func main() {
	console := openConsole()
	logger := &initLogger{console: console}

	// Protect PID 1 from OOM killer and route Ctrl-Alt-Del to SIGINT instead of hard reset.
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte("-1000"), 0644)
	_ = unix.Reboot(unix.LINUX_REBOOT_CMD_CAD_OFF)

	rootCtx, rootCancel := context.WithCancel(context.Background())
	defer rootCancel()

	logger.printf("Protos Linux Server PID 1 starting (pid=%d)", os.Getpid())

	if err := mountSystemFS(); err != nil {
		fatalReboot(logger, "mount system fs: %v", err)
	}
	applyRuntimeSysctls(logger.printf)
	loadRuntimeModules(logger.printf)
	startWatchdog(logger.printf)

	rawCmdline, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		fatalReboot(logger, "read /proc/cmdline: %v", err)
	}
	params, err := hostinit.ParseCmdline(string(rawCmdline))
	if err != nil {
		fatalReboot(logger, "parse /proc/cmdline: %v", err)
	}

	manifest, err := hostinit.ReadManifest("")
	if err != nil {
		logger.printf("warn: read %s: %v", hostinit.ManifestPath, err)
	}
	logger.printf("OS version=%q arch=%q profile=%q slot=%s",
		manifest.Version, manifest.Arch, params.Profile, params.Slot)

	stateEncrypted, stateFS, err := hostinit.MountStatePartition(params.StateEncrypt, logger.printf)
	if err != nil {
		fatalReboot(logger, "mount persistent state: %v", err)
	}
	logger.attachFile("/state/logs/protos-init.log")
	logger.printf("detecting UEFI boot entry")

	bootEntry := hostinit.DetectBootEntry(logger.printf)
	bootCommitted := !bootEntry.Provisional
	logger.printf("boot entry=%q provisional=%v", bootEntry.FileName, bootEntry.Provisional)

	logger.printf("ingesting early local metadata")
	meta := hostinit.IngestLocalMetadata(logger.printf)
	logger.printf("bootstrapping base network")
	if err := hostinit.BootstrapNetwork(rootCtx, meta.Network, logger.printf); err != nil {
		logger.printf("warn: base network bootstrap: %v", err)
	}
	// If local CD-ROM didn't carry metadata, query cloud IMDS now that base networking is up.
	if meta.InitOriginPublicKey == "" && meta.Hostname == "" {
		logger.printf("querying cloud IMDS metadata")
		meta = hostinit.IngestCloudMetadata(logger.printf)
	}

	// Best-effort initial SNTP time sync (bounded to 4s so offline boots stay fast) + 30m periodic loop.
	sntpInitCtx, sntpInitCancel := context.WithTimeout(rootCtx, 4*time.Second)
	if _, err := hostinit.SyncClockOnce(sntpInitCtx, nil, logger.printf); err != nil {
		logger.printf("note: initial SNTP sync skipped: %v", err)
	}
	sntpInitCancel()
	hostinit.StartSNTPLoop(rootCtx, nil, 30*time.Minute, logger.printf)

	supervisor := hostinit.NewSupervisor(logger.printf, console)

	var rollbackTimer *time.Timer
	var timerMu sync.Mutex
	var powerOnce sync.Once

	triggerPowerAction := func(mode string, reason string) {
		powerOnce.Do(func() {
			logger.printf("initiating %s (reason=%q)", mode, reason)
			rootCancel()
			supervisor.StopAll(8 * time.Second)
			unix.Sync()
			_ = unix.Unmount(hostinit.StateMountPoint, 0)
			hostinit.CloseLUKSState(logger.printf)
			unix.Sync()
			cmd := unix.LINUX_REBOOT_CMD_RESTART
			if mode == "poweroff" {
				cmd = unix.LINUX_REBOOT_CMD_POWER_OFF
			}
			_ = unix.Reboot(cmd)
			for {
				time.Sleep(time.Hour)
			}
		})
	}

	hostinit.WatchPowerButton(rootCtx, triggerPowerAction, logger.printf)

	rtState := &hostinit.RuntimeState{
		BootParams:      params,
		Manifest:        manifest,
		BootEntry:       bootEntry,
		BootCommitted:   bootCommitted,
		StartedAt:       time.Now(),
		TPM2Available:   fileExists("/dev/tpmrm0"),
		KVMAvailable:    fileExists("/dev/kvm"),
		StateEncrypted:  stateEncrypted,
		StateFilesystem: stateFS,
		OnCommit: func() {
			timerMu.Lock()
			if rollbackTimer != nil {
				rollbackTimer.Stop()
				rollbackTimer = nil
			}
			timerMu.Unlock()
		},
		OnReboot: triggerPowerAction,
	}

	grpcSrv := hostinit.NewServer(rtState, supervisor, logger.printf)
	g, err := grpcSrv.ListenAndServe(hostinit.DefaultSocketPath)
	if err != nil {
		fatalReboot(logger, "start HostInit gRPC server: %v", err)
	}
	defer g.Stop()

	// Start rollback deadline timer if this boot is provisional (+tries-done).
	if !bootCommitted {
		timeout := params.BootCommitTimeout
		logger.printf("provisional boot %s detected (tries_left=%d tries_done=%d): arming %s commit deadline",
			bootEntry.FileName, bootEntry.TriesLeft, bootEntry.TriesDone, timeout)
		timerMu.Lock()
		rollbackTimer = time.AfterFunc(timeout, func() {
			logger.printf("BOOT COMMIT TIMEOUT (%s) expired without CommitBoot(); rebooting for automatic A/B rollback", timeout)
			triggerPowerAction("reboot", "boot_commit_timeout")
		})
		timerMu.Unlock()
	}

	// Supervise /os/bin/protosd.
	protosdPath := "/os/bin/protosd"
	if fileExists(protosdPath) {
		supervisor.StartService(hostinit.ServiceSpec{
			Name:    "protosd",
			Binary:  protosdPath,
			Args:    []string{"--data-dir", "/state/protos", "--loglevel", "debug"},
			WorkDir: "/state/protos",
			LogPath: "/state/logs/protosd.log",
			Env: []string{
				"PATH=/os/bin",
				"HOME=/state/protos",
				"TMPDIR=/state/protos/tmp",
				"PROTOS_HOSTINIT_SOCKET=" + hostinit.DefaultSocketPath,
				"PROTOS_NETWORK_MODULE=wireguard",
				"PROTOS_CAPABILITIES=api,network,app-runtime",
				"SSL_CERT_FILE=/os/certs/ca-certificates.crt",
			},
		})
	} else {
		logger.printf("warn: %s not found in image", protosdPath)
	}

	// Wait for shutdown/reboot signals (e.g., Ctrl-Alt-Del / ACPI power button).
	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGPWR)
	sig := <-sigCh
	mode := "reboot"
	if sig == syscall.SIGPWR || sig == syscall.SIGTERM {
		mode = "poweroff"
	}
	triggerPowerAction(mode, "signal:"+sig.String())
}

func mountSystemFS() error {
	mounts := []struct {
		src    string
		target string
		fstype string
		flags  uintptr
		data   string
	}{
		{"tmpfs", "/run", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=0755,size=128m"},
		{"tmpfs", "/tmp", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=1777,size=256m"},
		{"cgroup2", "/sys/fs/cgroup", "cgroup2", unix.MS_NOSUID | unix.MS_NOEXEC | unix.MS_NODEV, ""},
		{"devpts", "/dev/pts", "devpts", unix.MS_NOSUID | unix.MS_NOEXEC, "gid=5,mode=620,ptmxmode=0666"},
		{"tmpfs", "/dev/shm", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV, "mode=1777"},
	}
	for _, m := range mounts {
		_ = os.MkdirAll(m.target, 0755)
		if err := unix.Mount(m.src, m.target, m.fstype, m.flags, m.data); err != nil && err != unix.EBUSY {
			return fmt.Errorf("mount %s (%s): %w", m.target, m.fstype, err)
		}
	}
	// Ensure /run/resolv.conf exists so /etc/resolv.conf symlink always resolves.
	if !fileExists("/run/resolv.conf") {
		_ = os.WriteFile("/run/resolv.conf", []byte("nameserver 1.1.1.1\nnameserver 9.9.9.9\n"), 0644)
	}
	return nil
}

func applyRuntimeSysctls(logf func(string, ...any)) {
	sysctls := map[string]string{
		"/proc/sys/net/ipv4/ip_forward":                 "1",
		"/proc/sys/net/ipv6/conf/all/forwarding":        "1",
		"/proc/sys/net/ipv6/conf/default/forwarding":    "1",
		"/proc/sys/kernel/kptr_restrict":                "2",
		"/proc/sys/kernel/dmesg_restrict":               "1",
		"/proc/sys/kernel/unprivileged_bpf_disabled":    "1",
		"/proc/sys/kernel/kexec_load_disabled":          "1",
		"/proc/sys/fs/protected_hardlinks":              "1",
		"/proc/sys/fs/protected_symlinks":               "1",
		"/proc/sys/fs/protected_fifos":                  "2",
		"/proc/sys/fs/protected_regular":                "2",
		"/proc/sys/kernel/panic":                        "1",
		"/proc/sys/kernel/panic_on_oops":                "1",
		"/proc/sys/vm/panic_on_oom":                     "0",
	}
	for path, val := range sysctls {
		if err := os.WriteFile(path, []byte(val), 0644); err != nil && !os.IsNotExist(err) {
			logf("note: sysctl %s=%s skipped: %v", strings.TrimPrefix(path, "/proc/sys/"), val, err)
		}
	}
}

func loadRuntimeModules(logf func(string, ...any)) {
	ml, err := hostinit.NewModuleLoader("/os/kernel/modules")
	if err != nil {
		ml, err = hostinit.NewModuleLoader("/lib/modules")
		if err != nil {
			logf("note: runtime module loader skipped (%v)", err)
			return
		}
	}
	for _, mod := range runtimeModules {
		if err := ml.Load(mod); err != nil {
			logf("warn: module %s failed: %v", mod, err)
		}
	}
}

func startWatchdog(logf func(string, ...any)) {
	f, err := os.OpenFile("/dev/watchdog", os.O_WRONLY, 0)
	if err != nil {
		return
	}
	logf("armed hardware/software watchdog /dev/watchdog")
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			_, _ = f.Write([]byte("1"))
		}
	}()
}

type bestEffortConsole struct {
	writers []io.Writer
}

func (c bestEffortConsole) Write(p []byte) (int, error) {
	for _, w := range c.writers {
		_, _ = w.Write(p)
	}
	return len(p), nil
}

func openConsole() io.Writer {
	var writers []io.Writer
	for _, path := range []string{"/dev/hvc0", "/dev/ttyAMA0", "/dev/ttyS0"} {
		if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
			writers = append(writers, f)
		}
	}
	if len(writers) == 0 {
		if f, err := os.OpenFile("/dev/console", os.O_WRONLY, 0); err == nil {
			return bestEffortConsole{writers: []io.Writer{f}}
		}
		return os.Stdout
	}
	return bestEffortConsole{writers: writers}
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func fatalReboot(logger *initLogger, format string, args ...any) {
	logger.printf("FATAL: "+format, args...)
	logger.printf("rebooting in 2s so UEFI boot-counting can recover")
	unix.Sync()
	time.Sleep(2 * time.Second)
	_ = unix.Reboot(unix.LINUX_REBOOT_CMD_RESTART)
	for {
		time.Sleep(time.Hour)
	}
}
