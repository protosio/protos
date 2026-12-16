//go:build linux

// protos-runner is the tiny detached per-sandbox supervisor spawned by protosd.
// It owns one app's cgroup v2 slice, capped persistent log writer, and child
// lifecycle (either gVisor runsc for OCI containers or wasmtime for WASI 0.2
// workloads) with zero stdio pipes connected back to protosd so running apps
// survive protosd crashes and restarts without interruption.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	appruntime "github.com/protosio/protos/internal/runtime"
	"golang.org/x/sys/unix"
)

const (
	nobodyUID        = 65534
	nobodyGID        = 65534
	stopGraceTimeout = 8 * time.Second
)

func main() {
	specPath := flag.String("spec", "", "path to runner.json spec file")
	flag.Parse()

	if strings.TrimSpace(*specPath) == "" {
		fmt.Fprintln(os.Stderr, "protos-runner: --spec is required")
		os.Exit(2)
	}

	raw, err := os.ReadFile(*specPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "protos-runner: read spec %s: %v\n", *specPath, err)
		os.Exit(2)
	}
	var spec appruntime.RunnerSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		fmt.Fprintf(os.Stderr, "protos-runner: parse spec %s: %v\n", *specPath, err)
		os.Exit(2)
	}
	if err := spec.ApplyDefaults(); err != nil {
		fmt.Fprintf(os.Stderr, "protos-runner: invalid spec: %v\n", err)
		os.Exit(2)
	}

	if err := os.MkdirAll(spec.RunDir, 0755); err != nil {
		fmt.Fprintf(os.Stderr, "protos-runner: mkdir %s: %v\n", spec.RunDir, err)
		os.Exit(1)
	}
	_ = os.WriteFile(filepath.Join(spec.RunDir, "runner.pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0644)

	logWriter, err := newCappedLogWriter(spec.LogPath, spec.MaxLogBytes)
	if err != nil {
		fmt.Fprintf(os.Stderr, "protos-runner: open log %s: %v\n", spec.LogPath, err)
		os.Exit(1)
	}
	defer logWriter.Close()

	state := appruntime.RunnerState{
		AppID:     spec.AppID,
		Kind:      spec.Kind,
		Status:    appruntime.RunnerStatusStarting,
		RunnerPID: os.Getpid(),
		StartedAt: time.Now().UTC(),
	}
	writeState := func() {
		_ = appruntime.WriteJSONAtomic(filepath.Join(spec.RunDir, "state.json"), state, 0644)
	}
	writeState()

	if err := joinCgroup(spec.CgroupRoot, spec.AppID, spec.Limits); err != nil {
		fmt.Fprintf(logWriter, "[protos-runner] note: cgroup setup skipped: %v\n", err)
	}

	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)

	var exitCode int
	var runErr error

	switch spec.Kind {
	case appruntime.SandboxKindOCI:
		exitCode, runErr = runOCI(spec, logWriter, sigCh, func(childPID int) {
			state.Status = appruntime.RunnerStatusRunning
			state.ChildPID = childPID
			writeState()
		})
	case appruntime.SandboxKindWasm:
		exitCode, runErr = runWasm(spec, logWriter, sigCh, func(childPID int) {
			state.Status = appruntime.RunnerStatusRunning
			state.ChildPID = childPID
			writeState()
		})
	default:
		exitCode = 1
		runErr = fmt.Errorf("unsupported sandbox kind %q", spec.Kind)
	}

	state.FinishedAt = time.Now().UTC()
	state.ExitCode = exitCode
	if runErr != nil {
		state.Error = runErr.Error()
		state.Status = appruntime.RunnerStatusFailed
		fmt.Fprintf(logWriter, "[protos-runner] exited with error (code=%d): %v\n", exitCode, runErr)
	} else {
		state.Status = appruntime.RunnerStatusStopped
	}
	writeState()
	_ = appruntime.WriteJSONAtomic(filepath.Join(spec.RunDir, "exit.json"), state, 0644)
	os.Exit(exitCode)
}

func runOCI(spec appruntime.RunnerSpec, logWriter io.Writer, sigCh <-chan os.Signal, onStarted func(int)) (int, error) {
	if err := os.MkdirAll(spec.RunscRoot, 0700); err != nil {
		return 1, fmt.Errorf("mkdir runsc root %s: %w", spec.RunscRoot, err)
	}

	// Best-effort cleanup of any stale runsc state from an unclean crash/poweroff.
	cleanupRunsc(spec)

	args := []string{
		"--root", spec.RunscRoot,
		"--platform", spec.RunscPlatform,
		"--network=sandbox",
		"--ignore-cgroups",
		"run",
		"--bundle", spec.BundleDir,
		spec.AppID,
	}
	cmd := exec.Command(spec.RunscBin, args...)
	cmd.Dir = spec.BundleDir
	cmd.Stdout = logWriter
	cmd.Stderr = logWriter
	cmd.Stdin = nil
	cmd.Env = []string{
		"PATH=/os/bin:/usr/bin:/bin",
		"HOME=/run",
		"TMPDIR=/tmp",
	}

	if err := cmd.Start(); err != nil {
		return 1, fmt.Errorf("start runsc: %w", err)
	}
	onStarted(cmd.Process.Pid)

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	var terminatedBySignal bool
	select {
	case waitErr = <-waitCh:
	case sig := <-sigCh:
		terminatedBySignal = true
		fmt.Fprintf(logWriter, "[protos-runner] received %s; stopping OCI sandbox %s\n", sig, spec.AppID)
		_ = runscKill(spec, "SIGTERM")
		select {
		case waitErr = <-waitCh:
		case <-time.After(stopGraceTimeout):
			fmt.Fprintf(logWriter, "[protos-runner] grace period elapsed; killing OCI sandbox %s\n", spec.AppID)
			_ = runscKill(spec, "SIGKILL")
			_ = cmd.Process.Kill()
			waitErr = <-waitCh
		}
	}

	cleanupRunsc(spec)
	return extractExitResult(waitErr, terminatedBySignal)
}

func runscKill(spec appruntime.RunnerSpec, signalName string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, spec.RunscBin, "--root", spec.RunscRoot, "kill", spec.AppID, signalName)
	return cmd.Run()
}

func cleanupRunsc(spec appruntime.RunnerSpec) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, spec.RunscBin, "--root", spec.RunscRoot, "delete", "--force", spec.AppID)
	_ = cmd.Run()

	// Remove stale gVisor overlay filestore files left behind on persistent Btrfs
	// mounts after a reboot or unclean poweroff so runsc run can mount cleanly.
	var dirs []string
	if strings.TrimSpace(spec.BundleDir) != "" {
		dirs = append(dirs, filepath.Join(spec.BundleDir, "rootfs"))
	}
	if strings.TrimSpace(spec.VolumeDir) != "" {
		dirs = append(dirs, spec.VolumeDir)
	}
	cleanStaleGVisorFilestores(dirs...)
}

func cleanStaleGVisorFilestores(dirs ...string) {
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".gvisor.filestore.") {
				_ = os.Remove(filepath.Join(dir, entry.Name()))
			}
		}
	}
}

func runWasm(spec appruntime.RunnerSpec, logWriter io.Writer, sigCh <-chan os.Signal, onStarted func(int)) (int, error) {
	// Ensure mounted host volume directories exist and are accessible to unprivileged wasmtime (nobody).
	for _, m := range spec.WasmDirMounts {
		if strings.TrimSpace(m.HostPath) == "" {
			continue
		}
		if err := os.MkdirAll(m.HostPath, 0755); err != nil {
			return 1, fmt.Errorf("prepare wasm mount %s: %w", m.HostPath, err)
		}
		if !m.ReadOnly {
			_ = os.Chown(m.HostPath, nobodyUID, nobodyGID)
		}
	}

	args := buildWasmtimeArgs(spec)
	env := []string{
		"PATH=/os/bin",
		"HOME=/tmp",
		"TMPDIR=/tmp",
		"XDG_CACHE_HOME=/tmp",
	}
	env = append(env, spec.WasmEnv...)

	type startRes struct {
		cmd *exec.Cmd
		err error
	}
	startCh := make(chan startRes, 1)

	// Start wasmtime on a dedicated locked OS thread entered into app-<appID> netns
	// so the caller's threads remain unaffected and wasmtime ONLY sees lo + prts0.
	go func() {
		runtime.LockOSThread()
		// Intentionally do not unlock: Go destroys this OS thread when the goroutine exits.
		if strings.TrimSpace(spec.NetNSPath) != "" {
			fd, err := unix.Open(spec.NetNSPath, unix.O_RDONLY|unix.O_CLOEXEC, 0)
			if err != nil {
				startCh <- startRes{err: fmt.Errorf("open netns %s: %w", spec.NetNSPath, err)}
				return
			}
			if err := unix.Setns(fd, unix.CLONE_NEWNET); err != nil {
				_ = unix.Close(fd)
				startCh <- startRes{err: fmt.Errorf("setns %s: %w", spec.NetNSPath, err)}
				return
			}
			_ = unix.Close(fd)
		}

		cmd := exec.Command(spec.WasmtimeBin, args...)
		cmd.Stdout = logWriter
		cmd.Stderr = logWriter
		cmd.Stdin = nil
		cmd.Env = env
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Cloneflags: syscall.CLONE_NEWUTS | syscall.CLONE_NEWIPC,
			Credential: &syscall.Credential{
				Uid: nobodyUID,
				Gid: nobodyGID,
			},
			Setpgid: true,
		}
		if err := cmd.Start(); err != nil {
			startCh <- startRes{err: fmt.Errorf("start wasmtime: %w", err)}
			return
		}
		startCh <- startRes{cmd: cmd}
	}()

	res := <-startCh
	if res.err != nil {
		return 1, res.err
	}
	cmd := res.cmd
	onStarted(cmd.Process.Pid)

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	var terminatedBySignal bool
	select {
	case waitErr = <-waitCh:
	case sig := <-sigCh:
		terminatedBySignal = true
		fmt.Fprintf(logWriter, "[protos-runner] received %s; stopping Wasm sandbox %s\n", sig, spec.AppID)
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case waitErr = <-waitCh:
		case <-time.After(stopGraceTimeout):
			fmt.Fprintf(logWriter, "[protos-runner] grace period elapsed; killing Wasm sandbox %s\n", spec.AppID)
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			waitErr = <-waitCh
		}
	}

	return extractExitResult(waitErr, terminatedBySignal)
}

func buildWasmtimeArgs(spec appruntime.RunnerSpec) []string {
	mode := strings.ToLower(strings.TrimSpace(spec.WasmMode))
	if mode == "" {
		mode = "run"
	}

	args := []string{mode}
	if mode == "serve" {
		addr := strings.TrimSpace(spec.WasmServeAddr)
		if addr == "" {
			addr = "[::]:8080"
		}
		args = append(args, "--addr", addr)
	}

	// Disable disk cache writes (rootfs is read-only and child runs as nobody)
	// and grant WASI 0.2 CLI + HTTP + network access inside the already-isolated app-<appID> netns.
	args = append(args, "-C", "cache=n", "-S", "cli=y", "-S", "inherit-network=y", "-S", "http=y")

	for _, m := range spec.WasmDirMounts {
		hostPath := strings.TrimSpace(m.HostPath)
		guestPath := strings.TrimSpace(m.GuestPath)
		if hostPath == "" {
			continue
		}
		if guestPath == "" {
			guestPath = "/data"
		}
		args = append(args, "--dir", hostPath+"::"+guestPath)
	}

	for _, kv := range spec.WasmEnv {
		if strings.TrimSpace(kv) != "" {
			args = append(args, "--env", kv)
		}
	}

	args = append(args, spec.WasmModule)
	if mode == "run" && len(spec.WasmArgs) > 0 {
		args = append(args, spec.WasmArgs...)
	}
	return args
}

func extractExitResult(waitErr error, terminatedBySignal bool) (int, error) {
	if waitErr == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		code := exitErr.ExitCode()
		if terminatedBySignal {
			return 0, nil
		}
		if code < 0 {
			code = 1
		}
		return code, waitErr
	}
	if terminatedBySignal {
		return 0, nil
	}
	return 1, waitErr
}

func joinCgroup(cgroupRoot, appID string, limits appruntime.ResourceLimits) error {
	if strings.TrimSpace(cgroupRoot) == "" {
		return nil
	}
	parent := filepath.Dir(cgroupRoot)
	// Best-effort enable controllers down the cgroup v2 hierarchy.
	for _, ctrlDir := range []string{parent, cgroupRoot} {
		_ = os.MkdirAll(ctrlDir, 0755)
		for _, ctrl := range []string{"+memory", "+cpu", "+pids"} {
			_ = os.WriteFile(filepath.Join(ctrlDir, "cgroup.subtree_control"), []byte(ctrl), 0644)
		}
	}
	appDir := filepath.Join(cgroupRoot, sanitizeToken(appID))
	if err := os.MkdirAll(appDir, 0755); err != nil {
		return err
	}
	if limits.MemoryMaxBytes > 0 {
		_ = os.WriteFile(filepath.Join(appDir, "memory.max"), []byte(strconv.FormatInt(limits.MemoryMaxBytes, 10)), 0644)
	}
	if limits.CPUQuotaUS > 0 {
		period := limits.CPUPeriodUS
		if period <= 0 {
			period = 100000
		}
		_ = os.WriteFile(filepath.Join(appDir, "cpu.max"), []byte(fmt.Sprintf("%d %d", limits.CPUQuotaUS, period)), 0644)
	}
	if limits.PidsMax > 0 {
		_ = os.WriteFile(filepath.Join(appDir, "pids.max"), []byte(strconv.FormatInt(limits.PidsMax, 10)), 0644)
	}
	return os.WriteFile(filepath.Join(appDir, "cgroup.procs"), []byte(strconv.Itoa(os.Getpid())), 0644)
}

func sanitizeToken(in string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(in) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "app"
	}
	return b.String()
}

type cappedLogWriter struct {
	mu      sync.Mutex
	path    string
	maxSize int64
	written int64
	file    *os.File
}

func newCappedLogWriter(path string, maxSize int64) (*cappedLogWriter, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, err
	}
	var current int64
	if st, err := f.Stat(); err == nil {
		current = st.Size()
	}
	if maxSize <= 0 {
		maxSize = appruntime.DefaultMaxLogBytes
	}
	return &cappedLogWriter{
		path:    path,
		maxSize: maxSize,
		written: current,
		file:    f,
	}, nil
}

func (w *cappedLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return len(p), nil
	}
	if w.written+int64(len(p)) > w.maxSize {
		_ = w.file.Close()
		_ = os.Rename(w.path, w.path+".1")
		f, err := os.OpenFile(w.path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			w.file = nil
			return len(p), nil
		}
		w.file = f
		w.written = 0
	}
	n, err := w.file.Write(p)
	w.written += int64(n)
	return n, err
}

func (w *cappedLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}
