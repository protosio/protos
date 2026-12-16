package runtime

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	SandboxKindOCI  = "oci"
	SandboxKindWasm = "wasm"

	DefaultRunscBin      = "/os/bin/runsc"
	DefaultRunscRoot     = "/run/runsc"
	DefaultRunscPlatform = "systrap"
	DefaultWasmtimeBin   = "/os/bin/wasmtime"
	DefaultRunnerBin     = "/os/bin/protos-runner"
	DefaultRunRoot       = "/run/sandboxes"
	DefaultCgroupRoot    = "/sys/fs/cgroup/protos-apps"
	DefaultMaxLogBytes   = 16 * 1024 * 1024

	RunnerStatusStarting = "starting"
	RunnerStatusRunning  = "running"
	RunnerStatusStopped  = "stopped"
	RunnerStatusFailed   = "failed"
)

// WasmDirMount maps a host directory into a WASI guest path.
type WasmDirMount struct {
	HostPath  string `json:"host_path"`
	GuestPath string `json:"guest_path"`
	ReadOnly  bool   `json:"read_only,omitempty"`
}

// ResourceLimits configures optional cgroup v2 caps enforced by protos-runner.
type ResourceLimits struct {
	MemoryMaxBytes int64 `json:"memory_max_bytes,omitempty"`
	CPUQuotaUS     int64 `json:"cpu_quota_us,omitempty"`
	CPUPeriodUS    int64 `json:"cpu_period_us,omitempty"`
	PidsMax        int64 `json:"pids_max,omitempty"`
}

// RunnerSpec is the immutable launch contract passed from protosd to detached protos-runner.
type RunnerSpec struct {
	AppID         string         `json:"app_id"`
	Name          string         `json:"name,omitempty"`
	Kind          string         `json:"kind"` // "oci" or "wasm"
	RunDir        string         `json:"run_dir"`
	BundleDir     string         `json:"bundle_dir,omitempty"`
	VolumeDir     string         `json:"volume_dir,omitempty"`
	RunscBin      string         `json:"runsc_bin,omitempty"`
	RunscRoot     string         `json:"runsc_root,omitempty"`
	RunscPlatform string         `json:"runsc_platform,omitempty"`
	WasmtimeBin   string         `json:"wasmtime_bin,omitempty"`
	WasmModule    string         `json:"wasm_module,omitempty"`
	WasmMode      string         `json:"wasm_mode,omitempty"` // "run" (default) or "serve"
	WasmServeAddr string         `json:"wasm_serve_addr,omitempty"`
	WasmArgs      []string       `json:"wasm_args,omitempty"`
	WasmEnv       []string       `json:"wasm_env,omitempty"`
	WasmDirMounts []WasmDirMount `json:"wasm_dir_mounts,omitempty"`
	NetNSPath     string         `json:"netns_path,omitempty"`
	LogPath       string         `json:"log_path"`
	MaxLogBytes   int64          `json:"max_log_bytes,omitempty"`
	CgroupRoot    string         `json:"cgroup_root,omitempty"`
	Limits        ResourceLimits `json:"limits,omitempty"`
}

// RunnerState is atomically persisted by protos-runner to <RunDir>/state.json so
// protosd can rediscover surviving workloads after a restart or crash.
type RunnerState struct {
	AppID      string    `json:"app_id"`
	Kind       string    `json:"kind"`
	Status     string    `json:"status"`
	RunnerPID  int       `json:"runner_pid"`
	ChildPID   int       `json:"child_pid"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
	ExitCode   int       `json:"exit_code"`
	Error      string    `json:"error,omitempty"`
}

func (s *RunnerSpec) ApplyDefaults() error {
	s.AppID = strings.TrimSpace(s.AppID)
	if s.AppID == "" {
		return fmt.Errorf("runner spec app_id is empty")
	}
	if s.Kind == "" {
		s.Kind = SandboxKindOCI
	}
	if s.Kind != SandboxKindOCI && s.Kind != SandboxKindWasm {
		return fmt.Errorf("unsupported runner kind %q", s.Kind)
	}
	if s.RunDir == "" {
		s.RunDir = filepath.Join(DefaultRunRoot, s.AppID)
	}
	if s.RunscBin == "" {
		s.RunscBin = DefaultRunscBin
	}
	if s.RunscRoot == "" {
		s.RunscRoot = DefaultRunscRoot
	}
	if s.RunscPlatform == "" {
		s.RunscPlatform = DefaultRunscPlatform
	}
	if s.WasmtimeBin == "" {
		s.WasmtimeBin = DefaultWasmtimeBin
	}
	if s.WasmMode == "" {
		s.WasmMode = "run"
	}
	if s.MaxLogBytes <= 0 {
		s.MaxLogBytes = DefaultMaxLogBytes
	}
	if s.CgroupRoot == "" {
		s.CgroupRoot = DefaultCgroupRoot
	}
	if s.LogPath == "" {
		s.LogPath = filepath.Join(s.RunDir, "app.log")
	}
	if s.Kind == SandboxKindOCI && strings.TrimSpace(s.BundleDir) == "" {
		return fmt.Errorf("oci runner spec requires bundle_dir")
	}
	if s.Kind == SandboxKindWasm && strings.TrimSpace(s.WasmModule) == "" {
		return fmt.Errorf("wasm runner spec requires wasm_module")
	}
	return nil
}

// WriteJSONAtomic writes v as indented JSON via a temporary sibling file and atomic rename.
func WriteJSONAtomic(path string, v any, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := fmt.Sprintf("%s.tmp.%d", path, os.Getpid())
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ReadRunnerState reads <runDir>/state.json.
func ReadRunnerState(runDir string) (RunnerState, error) {
	raw, err := os.ReadFile(filepath.Join(runDir, "state.json"))
	if err != nil {
		return RunnerState{}, err
	}
	var st RunnerState
	if err := json.Unmarshal(raw, &st); err != nil {
		return RunnerState{}, err
	}
	return st, nil
}
