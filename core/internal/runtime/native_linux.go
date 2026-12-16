//go:build linux

package runtime

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	stdruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/opencontainers/go-digest"
	"github.com/protosio/protos/internal/appnet"
	"github.com/protosio/protos/internal/config"
	"github.com/protosio/protos/internal/imageregistry"
	"github.com/protosio/protos/internal/network"
	"github.com/protosio/protos/internal/pcrypto"
	"github.com/protosio/protos/internal/util"
	"golang.org/x/sys/unix"
)

var log = util.GetLogger("platform")

// NativeOptions configures NativePlatform paths and binary locations.
// All fields have sensible Protos OS defaults.
type NativeOptions struct {
	StateRoot      string
	RunRoot        string
	LogsRoot       string
	NetNSRoot      string
	RunnerBin      string
	RunscBin       string
	RunscRoot      string
	RunscPlatform  string
	WasmtimeBin    string
	CgroupRoot     string
	NetworkManager *network.Manager
}

// SandboxOptions configures a native OCI (gVisor runsc) or Wasm (wasmtime) sandbox.
type SandboxOptions struct {
	Name          string
	AppID         string
	ImageRef      string
	Persistence   bool
	Key           *pcrypto.Key
	Peers         []appnet.PeerSpec
	ListenPort    int
	Args          []string
	Env           []string
	WasmMode      string // "run" or "serve"
	WasmServeAddr string
	Limits        ResourceLimits
}

// NativePlatform is the canonical containerd-free Btrfs OCI + Wasm runtime platform.
// It satisfies RuntimePlatform, ImageLoader, and p2p.ImageManager directly in protosd.
type NativePlatform struct {
	mu           sync.Mutex
	opts         NativeOptions
	store        *ContentStore
	appNet       *appnet.Manager
	sandboxesDir string
	volumesDir   string
	initialized  bool
}

var (
	defaultPlatformMu sync.Mutex
	defaultPlatform   *NativePlatform
)

func createNativeRuntimePlatform(networkManager *network.Manager, _ string) RuntimePlatform {
	defaultPlatformMu.Lock()
	defer defaultPlatformMu.Unlock()
	if defaultPlatform != nil {
		return defaultPlatform
	}
	cfg := config.Get()
	workDir := strings.TrimSpace(cfg.WorkDir)
	if workDir == "" {
		workDir = "/state/protos"
	}
	stateRoot := filepath.Join(workDir, "runtime")
	logsRoot := filepath.Join(workDir, "logs")
	if st, err := os.Stat("/state/logs"); err == nil && st.IsDir() {
		logsRoot = "/state/logs"
	}
	defaultPlatform = NewNativePlatform(NativeOptions{
		StateRoot:      stateRoot,
		RunRoot:        DefaultRunRoot,
		LogsRoot:       logsRoot,
		NetNSRoot:      appnet.DefaultNetNSRoot,
		RunnerBin:      DefaultRunnerBin,
		RunscBin:       DefaultRunscBin,
		RunscRoot:      DefaultRunscRoot,
		RunscPlatform:  DefaultRunscPlatform,
		WasmtimeBin:    DefaultWasmtimeBin,
		CgroupRoot:     DefaultCgroupRoot,
		NetworkManager: networkManager,
	})
	return defaultPlatform
}

// NewNativePlatform creates an isolated native Btrfs/gVisor/Wasmtime runtime platform.
func NewNativePlatform(opts NativeOptions) *NativePlatform {
	if strings.TrimSpace(opts.StateRoot) == "" {
		opts.StateRoot = "/state/runtime"
	}
	if strings.TrimSpace(opts.RunRoot) == "" {
		opts.RunRoot = DefaultRunRoot
	}
	if strings.TrimSpace(opts.LogsRoot) == "" {
		opts.LogsRoot = filepath.Join(opts.StateRoot, "logs")
	}
	if strings.TrimSpace(opts.NetNSRoot) == "" {
		opts.NetNSRoot = appnet.DefaultNetNSRoot
	}
	if strings.TrimSpace(opts.RunnerBin) == "" {
		opts.RunnerBin = DefaultRunnerBin
	}
	if strings.TrimSpace(opts.RunscBin) == "" {
		opts.RunscBin = DefaultRunscBin
	}
	if strings.TrimSpace(opts.RunscRoot) == "" {
		opts.RunscRoot = DefaultRunscRoot
	}
	if strings.TrimSpace(opts.RunscPlatform) == "" {
		opts.RunscPlatform = DefaultRunscPlatform
	}
	if strings.TrimSpace(opts.WasmtimeBin) == "" {
		opts.WasmtimeBin = DefaultWasmtimeBin
	}
	if strings.TrimSpace(opts.CgroupRoot) == "" {
		opts.CgroupRoot = DefaultCgroupRoot
	}
	return &NativePlatform{
		opts:         opts,
		appNet:       appnet.NewManager(opts.NetNSRoot),
		sandboxesDir: filepath.Join(opts.StateRoot, "sandboxes"),
		volumesDir:   filepath.Join(opts.StateRoot, "volumes"),
	}
}

func (p *NativePlatform) Init() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.initialized {
		return nil
	}
	for _, dir := range []string{p.opts.StateRoot, p.opts.RunRoot, p.opts.LogsRoot, p.sandboxesDir, p.volumesDir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("init native runtime dir %s: %w", dir, err)
		}
	}
	store, err := NewContentStore(p.opts.StateRoot)
	if err != nil {
		return fmt.Errorf("init OCI content store: %w", err)
	}
	p.store = store
	p.initialized = true
	log.Infof("Initialized native Protos runtime (state=%s run=%s btrfs=%v)", p.opts.StateRoot, p.opts.RunRoot, isBtrfsPath(p.opts.StateRoot))
	return nil
}

func (p *NativePlatform) ensureInit() error {
	if p.initialized {
		return nil
	}
	return p.Init()
}

func (p *NativePlatform) Store() *ContentStore { return p.store }
func (p *NativePlatform) AppNet() *appnet.Manager { return p.appNet }

func (p *NativePlatform) GetHWStats() (HardwareStats, error) {
	return getHWStatus()
}

// --- Image Management (RuntimePlatform + ImageLoader + p2p.ImageManager) ---

func (p *NativePlatform) GetImage(imageRef string) (PlatformImage, error) {
	if err := p.ensureInit(); err != nil {
		return nil, err
	}
	rec, ok, err := p.store.GetImage(imageRef)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("image %q not found", imageRef)
	}
	return &platformImage{
		id:       rec.Ref,
		localID:  rec.Target.Digest.String(),
		repoTags: []string{rec.Ref},
		labels:   copyStringMap(rec.Labels),
	}, nil
}

func (p *NativePlatform) ImageExistsLocally(imageRef string) (bool, error) {
	if err := p.ensureInit(); err != nil {
		return false, err
	}
	rec, ok, err := p.store.GetImage(imageRef)
	if err != nil || !ok {
		return false, err
	}
	descs, err := p.store.WalkDescriptors(rec.Target, "linux", stdruntime.GOARCH)
	if err != nil {
		return false, nil
	}
	for _, d := range descs {
		ociD, err := descriptorToOCI(d)
		if err != nil || !p.store.HasBlob(ociD.Digest, ociD.Size) {
			return false, nil
		}
	}
	return true, nil
}

func (p *NativePlatform) GetAllImages() (map[string]PlatformImage, error) {
	if err := p.ensureInit(); err != nil {
		return nil, err
	}
	recs, err := p.store.ListImages()
	if err != nil {
		return nil, err
	}
	out := make(map[string]PlatformImage, len(recs))
	for _, rec := range recs {
		out[rec.Ref] = &platformImage{
			id:       rec.Ref,
			localID:  rec.Target.Digest.String(),
			repoTags: []string{rec.Ref},
			labels:   copyStringMap(rec.Labels),
		}
	}
	return out, nil
}

func (p *NativePlatform) PullImage(imageRef string) error {
	if err := p.ensureInit(); err != nil {
		return err
	}
	rec, err := p.store.Pull(context.Background(), imageRef)
	if err != nil {
		return fmt.Errorf("pull image %q: %w", imageRef, err)
	}
	if rec.Kind == SandboxKindOCI {
		resolved, err := p.store.ResolveImage(rec, "linux", stdruntime.GOARCH)
		if err != nil {
			return err
		}
		if _, err := p.store.EnsureImageRootfs(resolved); err != nil {
			return fmt.Errorf("unpack pulled image %q: %w", imageRef, err)
		}
	}
	return nil
}

func (p *NativePlatform) RemoveImage(id string) error {
	if err := p.ensureInit(); err != nil {
		return err
	}
	return p.store.DeleteImage(id)
}

func (p *NativePlatform) LoadImageArchive(ctx context.Context, archivePath string, imageRef string) (imageregistry.LoadedImage, error) {
	if err := p.ensureInit(); err != nil {
		return imageregistry.LoadedImage{}, err
	}
	rec, err := p.store.LoadArchive(archivePath, imageRef)
	if err != nil {
		return imageregistry.LoadedImage{}, err
	}
	if rec.Kind == SandboxKindOCI {
		resolved, err := p.store.ResolveImage(rec, "linux", stdruntime.GOARCH)
		if err != nil {
			return imageregistry.LoadedImage{}, err
		}
		if _, err := p.store.EnsureImageRootfs(resolved); err != nil {
			return imageregistry.LoadedImage{}, fmt.Errorf("unpack image archive %s: %w", archivePath, err)
		}
	}
	plat := "linux/" + stdruntime.GOARCH
	if rec.Kind == SandboxKindWasm {
		plat = "wasi/wasm"
	}
	return imageregistry.LoadedImage{
		ImageRef:     rec.Ref,
		TargetDigest: rec.Target.Digest.String(),
		Platform:     plat,
	}, nil
}

func (p *NativePlatform) DescribeImage(_ context.Context, imageRef string) (string, string, string, map[string]string, bool, error) {
	if err := p.ensureInit(); err != nil {
		return "", "", "", nil, false, err
	}
	rec, ok, err := p.store.GetImage(imageRef)
	if err != nil || !ok {
		return "", "", "", nil, false, err
	}
	plat := "linux/" + stdruntime.GOARCH
	if rec.Kind == SandboxKindWasm {
		plat = "wasi/wasm"
	}
	return rec.Ref, rec.Target.Digest.String(), plat, copyStringMap(rec.Labels), true, nil
}

func (p *NativePlatform) GetImageContent(_ context.Context, imageRef string) (imageregistry.ImageContent, bool, error) {
	if err := p.ensureInit(); err != nil {
		return imageregistry.ImageContent{}, false, err
	}
	rec, ok, err := p.store.GetImage(imageRef)
	if err != nil || !ok {
		return imageregistry.ImageContent{}, false, err
	}
	descs, err := p.store.WalkDescriptors(rec.Target, "linux", stdruntime.GOARCH)
	if err != nil {
		return imageregistry.ImageContent{}, false, err
	}
	plat := "linux/" + stdruntime.GOARCH
	if rec.Kind == SandboxKindWasm {
		plat = "wasi/wasm"
	}
	return imageregistry.ImageContent{
		ImageRef:    rec.Ref,
		Target:      descriptorFromOCI(rec.Target),
		Platform:    plat,
		Labels:      copyStringMap(rec.Labels),
		Descriptors: descs,
	}, true, nil
}

func (p *NativePlatform) OpenImageBlob(_ context.Context, dgstStr string) (imageregistry.ImageBlobReader, error) {
	if err := p.ensureInit(); err != nil {
		return nil, err
	}
	dgst, err := digest.Parse(strings.TrimSpace(dgstStr))
	if err != nil {
		return nil, err
	}
	return p.store.OpenBlob(dgst)
}

func (p *NativePlatform) MissingImageContent(_ context.Context, descriptors []imageregistry.Descriptor) ([]imageregistry.Descriptor, error) {
	if err := p.ensureInit(); err != nil {
		return nil, err
	}
	missing := make([]imageregistry.Descriptor, 0)
	seen := map[string]struct{}{}
	for _, d := range descriptors {
		ociD, err := descriptorToOCI(d)
		if err != nil {
			return nil, err
		}
		key := ociD.Digest.String()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		if !p.store.HasBlob(ociD.Digest, ociD.Size) {
			missing = append(missing, d)
		}
	}
	return missing, nil
}

func (p *NativePlatform) EnsureImageContent(_ context.Context, req imageregistry.ImageContentImport, progress func(int, string, any) error) error {
	if err := p.ensureInit(); err != nil {
		return err
	}
	imageRef := strings.TrimSpace(req.ImageRef)
	if imageRef == "" {
		return fmt.Errorf("image ref is empty")
	}
	targetDesc, err := descriptorToOCI(req.Target)
	if err != nil {
		return err
	}

	for i, blob := range req.Blobs {
		ociD, err := descriptorToOCI(blob.Descriptor)
		if err != nil {
			return err
		}
		if p.store.HasBlob(ociD.Digest, ociD.Size) {
			continue
		}
		f, err := os.Open(blob.Path)
		if err != nil {
			return fmt.Errorf("open downloaded blob %s: %w", ociD.Digest, err)
		}
		_, _, wErr := p.store.WriteBlob(f, ociD.Digest, ociD.Size)
		_ = f.Close()
		if wErr != nil {
			return fmt.Errorf("import blob %s: %w", ociD.Digest, wErr)
		}
		if progress != nil {
			_ = progress(64+((i+1)*8)/max(1, len(req.Blobs)), "imported image blob", map[string]any{
				"image":  imageRef,
				"digest": ociD.Digest.String(),
			})
		}
	}

	if missing, err := p.MissingImageContent(context.Background(), req.Descriptors); err != nil {
		return err
	} else if len(missing) > 0 {
		return fmt.Errorf("image content import for %s missing %d blob(s), first=%s", imageRef, len(missing), missing[0].Digest)
	}

	rec := ImageRecord{
		Ref:       imageRef,
		Target:    targetDesc,
		Labels:    copyStringMap(req.Labels),
		CreatedAt: time.Now().UTC(),
	}
	resolved, err := p.store.ResolveImage(rec, "linux", stdruntime.GOARCH)
	if err != nil {
		return err
	}
	rec.Kind = resolved.Kind
	if resolved.WasmDigest != "" {
		rec.WasmDigest = resolved.WasmDigest.String()
	}
	if rec.Kind == SandboxKindOCI {
		if _, err := p.store.EnsureImageRootfs(resolved); err != nil {
			return fmt.Errorf("unpack imported image %s: %w", imageRef, err)
		}
	}
	return p.store.PutImage(rec)
}

// --- Sandbox Management (RuntimePlatform + Option-A WireGuard + Crash Survival) ---

func (p *NativePlatform) NewSandbox(name string, appID string, imageID string, persistence bool) (RuntimeSandbox, error) {
	return p.NewSandboxWithOptions(SandboxOptions{
		Name:        name,
		AppID:       appID,
		ImageRef:    imageID,
		Persistence: persistence,
	})
}

func (p *NativePlatform) NewSandboxWithOptions(opts SandboxOptions) (*NativeSandbox, error) {
	if err := p.ensureInit(); err != nil {
		return nil, err
	}
	appID := strings.TrimSpace(opts.AppID)
	if appID == "" {
		return nil, fmt.Errorf("appID is empty")
	}
	rec, ok, err := p.store.GetImage(opts.ImageRef)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("image %q not found in native store", opts.ImageRef)
	}
	resolved, err := p.store.ResolveImage(rec, "linux", stdruntime.GOARCH)
	if err != nil {
		return nil, fmt.Errorf("resolve image %q: %w", opts.ImageRef, err)
	}

	sandboxDir := filepath.Join(p.sandboxesDir, appID)
	if err := os.MkdirAll(sandboxDir, 0755); err != nil {
		return nil, err
	}

	meta := sandboxMeta{
		AppID:         appID,
		Name:          opts.Name,
		ImageRef:      opts.ImageRef,
		Kind:          resolved.Kind,
		Persistence:   opts.Persistence,
		WasmMode:      opts.WasmMode,
		WasmServeAddr: opts.WasmServeAddr,
		Args:          append([]string(nil), opts.Args...),
		Env:           append([]string(nil), opts.Env...),
		Limits:        opts.Limits,
		CreatedAt:     time.Now().UTC(),
	}

	if opts.Persistence {
		volDir := filepath.Join(p.volumesDir, appID)
		if err := ensureSubvolOrDir(volDir); err != nil {
			return nil, fmt.Errorf("prepare persistent volume %s: %w", volDir, err)
		}
		meta.VolumeDir = volDir
	}

	if resolved.Kind == SandboxKindOCI {
		layerDir, err := p.store.EnsureImageRootfs(resolved)
		if err != nil {
			return nil, fmt.Errorf("ensure image rootfs %q: %w", opts.ImageRef, err)
		}
		bundleDir := filepath.Join(sandboxDir, "bundle")
		rootfsDir := filepath.Join(bundleDir, "rootfs")
		if err := os.MkdirAll(bundleDir, 0755); err != nil {
			return nil, err
		}
		_ = deleteSubvolOrDir(rootfsDir)
		if err := snapshotSubvolOrCopy(layerDir, rootfsDir, false); err != nil {
			return nil, fmt.Errorf("create CoW rootfs snapshot for %s: %w", appID, err)
		}
		meta.BundleDir = bundleDir
	} else {
		wasmPath, err := p.store.BlobPath(resolved.WasmDigest)
		if err != nil {
			return nil, fmt.Errorf("locate wasm blob for %q: %w", opts.ImageRef, err)
		}
		meta.WasmModule = wasmPath
		if meta.WasmMode == "" {
			meta.WasmMode = "run"
		}
	}

	sb := &NativeSandbox{
		p:          p,
		appID:      appID,
		sandboxDir: sandboxDir,
		runDir:     filepath.Join(p.opts.RunRoot, appID),
		meta:       meta,
		key:        opts.Key,
		peers:      append([]appnet.PeerSpec(nil), opts.Peers...),
		listenPort: opts.ListenPort,
	}

	// If key was provided up front, provision the Option-A WireGuard network immediately.
	if opts.Key != nil {
		if _, err := sb.ConfigureNetwork(opts.Key, opts.Peers); err != nil {
			return nil, err
		}
	} else {
		if err := sb.saveMeta(); err != nil {
			return nil, err
		}
	}

	return sb, nil
}

func (p *NativePlatform) GetSandbox(id string) (RuntimeSandbox, error) {
	return p.GetNativeSandbox(id)
}

func (p *NativePlatform) GetNativeSandbox(id string) (*NativeSandbox, error) {
	if err := p.ensureInit(); err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrSandboxNotFound
	}
	sandboxDir := filepath.Join(p.sandboxesDir, id)
	raw, err := os.ReadFile(filepath.Join(sandboxDir, "meta.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrSandboxNotFound
		}
		return nil, err
	}
	var meta sandboxMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, err
	}
	return &NativeSandbox{
		p:          p,
		appID:      id,
		sandboxDir: sandboxDir,
		runDir:     filepath.Join(p.opts.RunRoot, id),
		meta:       meta,
	}, nil
}

func (p *NativePlatform) GetAllSandboxes() (map[string]RuntimeSandbox, error) {
	if err := p.ensureInit(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(p.sandboxesDir)
	if err != nil {
		return nil, err
	}
	out := make(map[string]RuntimeSandbox, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sb, err := p.GetNativeSandbox(e.Name())
		if err != nil {
			continue
		}
		out[e.Name()] = sb
	}
	return out, nil
}

// NativeSandbox represents one app sandbox running under detached protos-runner
// (either gVisor runsc or wasmtime) inside its dedicated Option-A WireGuard netns.
var _ OptionANetworkedSandbox = (*NativeSandbox)(nil)

type NativeSandbox struct {
	mu         sync.Mutex
	p          *NativePlatform
	appID      string
	sandboxDir string
	runDir     string
	meta       sandboxMeta
	key        *pcrypto.Key
	peers      []appnet.PeerSpec
	listenPort int
}

func (s *NativeSandbox) saveMeta() error {
	return WriteJSONAtomic(filepath.Join(s.sandboxDir, "meta.json"), s.meta, 0644)
}

func (s *NativeSandbox) Network() appnet.AppNetwork {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta.Network
}

func (s *NativeSandbox) ConfigureNetwork(key *pcrypto.Key, peers []appnet.PeerSpec) (appnet.AppNetwork, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if key == nil {
		var err error
		key, err = s.loadOrGenerateLocalKey()
		if err != nil {
			return appnet.AppNetwork{}, err
		}
	}
	s.key = key
	if peers != nil {
		s.peers = append([]appnet.PeerSpec(nil), peers...)
	}

	netCfg, err := s.p.appNet.EnsureAppNetwork(s.appID, key, s.listenPort)
	if err != nil {
		return appnet.AppNetwork{}, fmt.Errorf("ensure Option-A app network for %s: %w", s.appID, err)
	}
	if peers != nil {
		if err := s.p.appNet.ConfigurePeers(s.appID, s.peers); err != nil {
			return appnet.AppNetwork{}, fmt.Errorf("configure wireguard peers for %s: %w", s.appID, err)
		}
	}
	s.meta.Network = netCfg
	if err := s.saveMeta(); err != nil {
		return appnet.AppNetwork{}, err
	}
	return netCfg, nil
}

func (s *NativeSandbox) UpdatePeers(peers []appnet.PeerSpec) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.peers = append([]appnet.PeerSpec(nil), peers...)
	return s.p.appNet.ConfigurePeers(s.appID, s.peers)
}

func (s *NativeSandbox) InspectNetwork() (appnet.NetworkStats, error) {
	return s.p.appNet.InspectAppNetwork(s.appID)
}

func (s *NativeSandbox) RunnerState() (RunnerState, error) {
	return ReadRunnerState(s.runDir)
}

func (s *NativeSandbox) loadOrGenerateLocalKey() (*pcrypto.Key, error) {
	keyPath := filepath.Join(s.sandboxDir, "app.ed25519")
	if raw, err := os.ReadFile(keyPath); err == nil && len(raw) == ed25519.SeedSize {
		priv := ed25519.NewKeyFromSeed(raw)
		pub := priv.Public().(ed25519.PublicKey)
		return &pcrypto.Key{Pub: pub, Priv: priv}, nil
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(keyPath, priv.Seed(), 0600); err != nil {
		return nil, err
	}
	return &pcrypto.Key{Pub: pub, Priv: priv}, nil
}

// Start launches (or confirms already-running) the sandbox under a detached protos-runner process.
func (s *NativeSandbox) Start(_ net.IP) error {
	if s.GetStatus() == "running" {
		return nil
	}

	// Ensure Option-A WireGuard network namespaces exist before starting the workload.
	if s.meta.Network.AppNetNSPath == "" || !fileExistsPath(s.meta.Network.AppNetNSPath) {
		if _, err := s.ConfigureNetwork(s.key, s.peers); err != nil {
			return err
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.MkdirAll(s.runDir, 0755); err != nil {
		return err
	}

	logPath := filepath.Join(s.p.opts.LogsRoot, fmt.Sprintf("app-%s.log", s.appID))
	spec := RunnerSpec{
		AppID:         s.appID,
		Name:          s.meta.Name,
		Kind:          s.meta.Kind,
		RunDir:        s.runDir,
		BundleDir:     s.meta.BundleDir,
		VolumeDir:     s.meta.VolumeDir,
		RunscBin:      s.p.opts.RunscBin,
		RunscRoot:     s.p.opts.RunscRoot,
		RunscPlatform: s.p.opts.RunscPlatform,
		WasmtimeBin:   s.p.opts.WasmtimeBin,
		WasmModule:    s.meta.WasmModule,
		WasmMode:      s.meta.WasmMode,
		WasmServeAddr: s.meta.WasmServeAddr,
		WasmArgs:      s.meta.Args,
		WasmEnv:       s.buildAppEnv(nil),
		NetNSPath:     s.meta.Network.AppNetNSPath,
		LogPath:       logPath,
		CgroupRoot:    s.p.opts.CgroupRoot,
		Limits:        s.meta.Limits,
	}
	if s.meta.Kind == SandboxKindWasm && s.meta.VolumeDir != "" {
		spec.WasmDirMounts = []WasmDirMount{{
			HostPath:  s.meta.VolumeDir,
			GuestPath: "/data",
		}}
	}

	if s.meta.Kind == SandboxKindOCI {
		rec, ok, err := s.p.store.GetImage(s.meta.ImageRef)
		if err != nil || !ok {
			return fmt.Errorf("image %q missing when generating OCI config.json", s.meta.ImageRef)
		}
		resolved, err := s.p.store.ResolveImage(rec, "linux", stdruntime.GOARCH)
		if err != nil {
			return err
		}
		if s.p.opts.NetworkManager != nil {
			if dnsIP := s.p.opts.NetworkManager.LocalIPv6(); dnsIP.IsValid() {
				resolvPath := filepath.Join(s.meta.BundleDir, "resolv.conf")
				domain := strings.TrimSpace(s.p.opts.NetworkManager.Domain())
				content := fmt.Sprintf("nameserver %s\n", dnsIP.String())
				if domain != "" {
					content += fmt.Sprintf("search %s\n", domain)
				}
				if err := os.WriteFile(resolvPath, []byte(content), 0644); err != nil {
					return fmt.Errorf("write container resolv.conf: %w", err)
				}
				s.meta.ResolvConfPath = resolvPath
				_ = s.saveMeta()
			}
		}
		ociSpec := BuildOCISpec(resolved.Config, s.meta, s.meta.Network)
		if err := WriteJSONAtomic(filepath.Join(s.meta.BundleDir, "config.json"), ociSpec, 0644); err != nil {
			return fmt.Errorf("write OCI config.json: %w", err)
		}
	}

	specPath := filepath.Join(s.runDir, "runner.json")
	if err := WriteJSONAtomic(specPath, spec, 0644); err != nil {
		return fmt.Errorf("write runner.json: %w", err)
	}
	// Clear stale exit marker before launch.
	_ = os.Remove(filepath.Join(s.runDir, "exit.json"))
	_ = os.Remove(filepath.Join(s.runDir, "state.json"))

	// Launch protos-runner fully detached (Setsid, zero inherited stdio pipes)
	// so killing or restarting protosd never disturbs running workloads.
	cmd := exec.Command(s.p.opts.RunnerBin, "--spec", specPath)
	cmd.Stdin = nil
	cmd.Stdout = nil
	cmd.Stderr = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("spawn detached protos-runner for %s: %w", s.appID, err)
	}
	// Release handle immediately; PID 1 (protos-init) reaps protos-runner if it exits after protosd crashes.
	go func() { _ = cmd.Wait() }()

	// Wait briefly until protos-runner reports running (or early failure).
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st, err := ReadRunnerState(s.runDir)
		if err == nil {
			switch st.Status {
			case RunnerStatusRunning:
				return nil
			case RunnerStatusFailed:
				return fmt.Errorf("sandbox %s failed to start (code=%d): %s", s.appID, st.ExitCode, st.Error)
			case RunnerStatusStopped:
				// Short-lived one-shot container/wasm already exited cleanly.
				return nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("timed out waiting for protos-runner state for %s", s.appID)
}

func (s *NativeSandbox) buildAppEnv(imageEnv []string) []string {
	env := make([]string, 0, len(imageEnv)+len(s.meta.Env)+4)
	env = append(env, "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	env = append(env, imageEnv...)
	env = append(env, "APPID="+s.appID)
	if s.meta.Network.IPv6.IsValid() {
		env = append(env, "PROTOS_APP_IPV6="+s.meta.Network.IPv6.String())
	}
	env = append(env, s.meta.Env...)
	return env
}

func (s *NativeSandbox) Stop() error {
	st, err := ReadRunnerState(s.runDir)
	if err != nil {
		return nil
	}
	if st.RunnerPID > 0 && isProcessAlive(st.RunnerPID) {
		_ = unix.Kill(st.RunnerPID, unix.SIGTERM)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if !isProcessAlive(st.RunnerPID) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if isProcessAlive(st.RunnerPID) {
			_ = unix.Kill(st.RunnerPID, unix.SIGKILL)
		}
	}
	return nil
}

func (s *NativeSandbox) Update() error { return nil }

func (s *NativeSandbox) Remove() error {
	if err := s.Stop(); err != nil {
		return err
	}
	_ = s.p.appNet.TeardownAppNetwork(s.appID)
	if s.meta.BundleDir != "" {
		_ = deleteSubvolOrDir(filepath.Join(s.meta.BundleDir, "rootfs"))
	}
	_ = os.RemoveAll(s.sandboxDir)
	_ = os.RemoveAll(s.runDir)
	if s.meta.VolumeDir != "" {
		_ = deleteSubvolOrDir(s.meta.VolumeDir)
	}
	_ = os.Remove(filepath.Join(s.p.opts.LogsRoot, fmt.Sprintf("app-%s.log", s.appID)))
	return nil
}

func (s *NativeSandbox) GetID() string { return s.appID }

func (s *NativeSandbox) GetStatus() string {
	st, err := ReadRunnerState(s.runDir)
	if err != nil {
		return "stopped"
	}
	if (st.Status == RunnerStatusRunning || st.Status == RunnerStatusStarting) && isProcessAlive(st.RunnerPID) {
		return "running"
	}
	if st.Status == RunnerStatusFailed {
		return "failed"
	}
	return "stopped"
}

func (s *NativeSandbox) GetLogs() ([]byte, error) {
	logPath := filepath.Join(s.p.opts.LogsRoot, fmt.Sprintf("app-%s.log", s.appID))
	raw, err := os.ReadFile(logPath)
	if err != nil {
		return nil, fmt.Errorf("read logs for sandbox %s: %w", s.appID, err)
	}
	return raw, nil
}

func (s *NativeSandbox) GetExitCode() int {
	st, err := ReadRunnerState(s.runDir)
	if err != nil {
		return 0
	}
	return st.ExitCode
}

func isProcessAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	if err := unix.Kill(pid, 0); err != nil {
		return false
	}
	statBytes, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	// Format: "<pid> (<comm>) <state> ..."
	if idx := strings.LastIndex(string(statBytes), ")"); idx != -1 && idx+2 < len(statBytes) {
		state := statBytes[idx+2]
		if state == 'Z' || state == 'X' {
			return false
		}
	}
	return true
}

func fileExistsPath(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
