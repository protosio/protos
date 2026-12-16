package runtime

import (
	"strings"
	"time"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	specs "github.com/opencontainers/runtime-spec/specs-go"
	"github.com/protosio/protos/internal/appnet"
)

// sandboxMeta is persisted at <stateRoot>/sandboxes/<appID>/meta.json so protosd
// restarts rediscover existing sandboxes and their WireGuard/bundle state cleanly.
type sandboxMeta struct {
	AppID         string            `json:"app_id"`
	Name          string            `json:"name"`
	ImageRef      string            `json:"image_ref"`
	Kind          string            `json:"kind"`
	Persistence   bool              `json:"persistence"`
	BundleDir     string            `json:"bundle_dir,omitempty"`
	VolumeDir     string            `json:"volume_dir,omitempty"`
	WasmModule    string            `json:"wasm_module,omitempty"`
	WasmMode      string            `json:"wasm_mode,omitempty"`
	WasmServeAddr string            `json:"wasm_serve_addr,omitempty"`
	Args          []string          `json:"args,omitempty"`
	Env           []string          `json:"env,omitempty"`
	Limits         ResourceLimits    `json:"limits,omitempty"`
	Network        appnet.AppNetwork `json:"network,omitempty"`
	ResolvConfPath string            `json:"resolv_conf_path,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
}

// BuildOCISpec constructs a hardened OCI runtime config.json for gVisor (runsc)
// wired strictly to the app's isolated Option-A network namespace (/run/protos/netns/app-<id>).
func BuildOCISpec(imgCfg ocispec.Image, meta sandboxMeta, netCfg appnet.AppNetwork) specs.Spec {
	args := make([]string, 0, len(imgCfg.Config.Entrypoint)+len(imgCfg.Config.Cmd)+len(meta.Args))
	if len(meta.Args) > 0 {
		args = append(args, meta.Args...)
	} else {
		args = append(args, imgCfg.Config.Entrypoint...)
		args = append(args, imgCfg.Config.Cmd...)
	}
	if len(args) == 0 {
		args = []string{"/bin/sh"}
	}

	cwd := strings.TrimSpace(imgCfg.Config.WorkingDir)
	if cwd == "" {
		cwd = "/"
	}

	env := make([]string, 0, len(imgCfg.Config.Env)+len(meta.Env)+4)
	env = append(env, "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	env = append(env, imgCfg.Config.Env...)
	env = append(env, "APPID="+meta.AppID)
	if netCfg.IPv6.IsValid() {
		env = append(env, "PROTOS_APP_IPV6="+netCfg.IPv6.String())
	}
	env = append(env, meta.Env...)

	hostname := meta.Name
	if strings.TrimSpace(hostname) == "" {
		hostname = meta.AppID
	}

	// Minimal non-privileged capabilities (strictly NO CAP_NET_ADMIN, CAP_SYS_ADMIN, or CAP_NET_RAW).
	minimalCaps := []string{
		"CAP_CHOWN",
		"CAP_DAC_OVERRIDE",
		"CAP_FSETID",
		"CAP_FOWNER",
		"CAP_SETGID",
		"CAP_SETUID",
		"CAP_NET_BIND_SERVICE",
	}

	mounts := []specs.Mount{
		{Destination: "/proc", Type: "proc", Source: "proc"},
		{Destination: "/dev", Type: "tmpfs", Source: "tmpfs", Options: []string{"nosuid", "strictatime", "mode=755", "size=65536k"}},
		{Destination: "/dev/pts", Type: "devpts", Source: "devpts", Options: []string{"nosuid", "noexec", "newinstance", "ptmxmode=0666", "mode=0620"}},
		{Destination: "/dev/shm", Type: "tmpfs", Source: "shm", Options: []string{"nosuid", "noexec", "nodev", "mode=1777", "size=65536k"}},
		{Destination: "/dev/mqueue", Type: "mqueue", Source: "mqueue", Options: []string{"nosuid", "noexec", "nodev"}},
		{Destination: "/sys", Type: "sysfs", Source: "sysfs", Options: []string{"nosuid", "noexec", "nodev", "ro"}},
	}
	if meta.Persistence && strings.TrimSpace(meta.VolumeDir) != "" {
		mounts = append(mounts, specs.Mount{
			Destination: "/data",
			Type:        "bind",
			Source:      meta.VolumeDir,
			Options:     []string{"rbind", "rw"},
		})
	}
	if strings.TrimSpace(meta.ResolvConfPath) != "" {
		mounts = append(mounts, specs.Mount{
			Destination: "/etc/resolv.conf",
			Type:        "bind",
			Source:      meta.ResolvConfPath,
			Options:     []string{"rbind", "ro"},
		})
	}

	netNS := specs.LinuxNamespace{Type: specs.NetworkNamespace}
	if strings.TrimSpace(netCfg.AppNetNSPath) != "" {
		netNS.Path = netCfg.AppNetNSPath
	}

	return specs.Spec{
		Version: specs.Version,
		Process: &specs.Process{
			Terminal: false,
			User:     specs.User{UID: 0, GID: 0},
			Args:     args,
			Env:      env,
			Cwd:      cwd,
			Capabilities: &specs.LinuxCapabilities{
				Bounding:    minimalCaps,
				Effective:   minimalCaps,
				Inheritable: minimalCaps,
				Permitted:   minimalCaps,
			},
			NoNewPrivileges: true,
		},
		Root: &specs.Root{
			Path:     "rootfs",
			Readonly: false,
		},
		Hostname: hostname,
		Mounts:   mounts,
		Linux: &specs.Linux{
			Namespaces: []specs.LinuxNamespace{
				{Type: specs.PIDNamespace},
				{Type: specs.IPCNamespace},
				{Type: specs.UTSNamespace},
				{Type: specs.MountNamespace},
				netNS,
			},
			MaskedPaths: []string{
				"/proc/acpi",
				"/proc/kcore",
				"/proc/keys",
				"/proc/latency_stats",
				"/proc/timer_list",
				"/proc/timer_stats",
				"/proc/sched_debug",
				"/proc/scsi",
				"/sys/firmware",
			},
			ReadonlyPaths: []string{
				"/proc/asound",
				"/proc/bus",
				"/proc/fs",
				"/proc/irq",
				"/proc/sys",
				"/proc/sysrq-trigger",
			},
		},
	}
}
