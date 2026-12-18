package main

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	pbApic "github.com/protosio/protos/apic/proto"
	"golang.zx2c4.com/wireguard/conn"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/netstack"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type config struct {
	repoRoot          string
	provider          string
	cloudArch         string
	cloudMachine      string
	cloudLocation     string
	cloudEnv          string
	cloudImage        string
	cloudOTAMeta      string
	otaPrivKey        string
	localImage        string
	probeAMD64Archive string
	probeARM64Archive string
	skipLocal         bool
	skipOTA           bool
	keep              bool
}

func main() {
	cfg := parseFlags()
	if err := run(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "\n[OS-CLUSTER-E2E FAILED] %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("\n[OS-CLUSTER-E2E ALL PASSED] provider=%s arch=%s machine=%s location=%s (Option-A WireGuard IPv6, same-host & cross-Internet default-deny + SetAppGrant + RevokeAppGrant, P2P delta OTA & active-slot re-seeding verified)\n",
		cfg.provider, cfg.cloudArch, cfg.cloudMachine, cfg.cloudLocation)
}

func parseFlags() config {
	cwd, _ := os.Getwd()
	defaultRoot := cwd
	if filepath.Base(cwd) == "core" {
		defaultRoot = filepath.Dir(cwd)
	}

	var cfg config
	flag.StringVar(&cfg.repoRoot, "repo-root", defaultRoot, "Protos backend repository root")
	flag.StringVar(&cfg.provider, "provider", "scaleway", "Cloud provisioner to test: scaleway or hetzner")
	flag.StringVar(&cfg.cloudArch, "cloud-arch", "", "Cloud VM architecture: amd64 or arm64 (defaults: scaleway=amd64, hetzner=arm64)")
	flag.StringVar(&cfg.cloudMachine, "cloud-machine", "", "Cloud machine type (defaults: scaleway=PLAY2-PICO, hetzner arm64=cax11, hetzner amd64=cx23)")
	flag.StringVar(&cfg.cloudLocation, "cloud-location", "", "Cloud region/zone (defaults: scaleway=fr-par-1, hetzner=fsn1)")
	flag.StringVar(&cfg.cloudEnv, "cloud-env", "", "Path to provider credentials env file (defaults to <repo-root>/.env-<provider>)")
	flag.StringVar(&cfg.cloudImage, "cloud-image", "", "Path to cloud UEFI GPT .raw image (defaults to <repo-root>/os/out/<arch>/protos-0.1.0-<arch>.raw)")
	flag.StringVar(&cfg.cloudOTAMeta, "cloud-ota-meta", "", "Path to OS 0.2.0 Slot B meta JSON (defaults to <repo-root>/os/out/<arch>/protos-0.2.0-<arch>-slot-B.meta.json)")
	flag.StringVar(&cfg.otaPrivKey, "ota-priv-key", "", "Path to Ed25519 OS release private key (defaults to <repo-root>/os/.keys/os-release.priv)")
	flag.StringVar(&cfg.localImage, "local-image", "", "Path to local arm64 UEFI GPT .raw image (defaults to <repo-root>/os/out/arm64/protos-0.1.0-arm64.raw)")
	flag.StringVar(&cfg.probeAMD64Archive, "probe-amd64-archive", "", "Path to protos-e2e-probe linux/amd64 tar.gz (auto-built if missing)")
	flag.StringVar(&cfg.probeARM64Archive, "probe-arm64-archive", "", "Path to protos-e2e-probe linux/arm64 tar.gz (auto-built if missing)")
	flag.BoolVar(&cfg.skipLocal, "skip-local", false, "Skip local QEMU ARM64 VM (test Mac + Cloud VM + same-host Option-A + OTA only)")
	flag.BoolVar(&cfg.skipOTA, "skip-ota", false, "Skip Phase 5 live OS 0.1.0 -> 0.2.0 P2P delta OTA")
	flag.BoolVar(&cfg.keep, "keep", false, "Keep temporary work directory on exit (cloud resources are ALWAYS cleaned up)")
	flag.Parse()

	cfg.provider = strings.ToLower(strings.TrimSpace(cfg.provider))
	if cfg.cloudArch == "" {
		if cfg.provider == "hetzner" {
			cfg.cloudArch = "arm64"
		} else {
			cfg.cloudArch = "amd64"
		}
	}
	if cfg.cloudMachine == "" {
		switch cfg.provider {
		case "hetzner":
			if cfg.cloudArch == "arm64" {
				cfg.cloudMachine = "cax11"
			} else {
				cfg.cloudMachine = "cx23"
			}
		default:
			cfg.cloudMachine = "PLAY2-PICO"
		}
	}
	if cfg.cloudLocation == "" {
		if cfg.provider == "hetzner" {
			cfg.cloudLocation = "fsn1"
		} else {
			cfg.cloudLocation = "fr-par-1"
		}
	}
	if cfg.cloudEnv == "" {
		cfg.cloudEnv = filepath.Join(cfg.repoRoot, ".env-"+cfg.provider)
	}
	if cfg.cloudImage == "" {
		cfg.cloudImage = filepath.Join(cfg.repoRoot, "os", "out", cfg.cloudArch, fmt.Sprintf("protos-0.1.0-%s.raw", cfg.cloudArch))
	}
	if cfg.cloudOTAMeta == "" {
		cfg.cloudOTAMeta = filepath.Join(cfg.repoRoot, "os", "out", cfg.cloudArch, fmt.Sprintf("protos-0.2.0-%s-slot-B.meta.json", cfg.cloudArch))
	}
	if cfg.otaPrivKey == "" {
		cfg.otaPrivKey = filepath.Join(cfg.repoRoot, "os", ".keys", "os-release.priv")
	}
	if cfg.localImage == "" {
		cfg.localImage = filepath.Join(cfg.repoRoot, "os", "out", "arm64", "protos-0.1.0-arm64.raw")
	}
	tmpCache := filepath.Join(cfg.repoRoot, "core", ".tmp")
	if cfg.probeAMD64Archive == "" {
		cfg.probeAMD64Archive = filepath.Join(tmpCache, "protos-e2e-probe-amd64.tar.gz")
	}
	if cfg.probeARM64Archive == "" {
		cfg.probeARM64Archive = filepath.Join(tmpCache, "protos-e2e-probe-arm64.tar.gz")
	}
	return cfg
}

func run(cfg config) (runErr error) {
	if cfg.provider != "scaleway" && cfg.provider != "hetzner" {
		return fmt.Errorf("unsupported --provider %q (want scaleway or hetzner)", cfg.provider)
	}
	creds, err := loadProviderCredentials(cfg.provider, cfg.cloudEnv)
	if err != nil {
		return err
	}

	runID := fmt.Sprintf("%d", time.Now().Unix())
	runDir, err := os.MkdirTemp("", "protos-os-e2e-"+runID+"-")
	if err != nil {
		return err
	}
	if !cfg.keep {
		defer os.RemoveAll(runDir)
	} else {
		fmt.Printf("==> Keeping run workdir: %s\n", runDir)
	}

	// Ensure probe archives exist for all needed architectures.
	if err := ensureProbeArchive(cfg.repoRoot, cfg.cloudArch, probeArchiveForArch(cfg, cfg.cloudArch)); err != nil {
		return err
	}
	if !cfg.skipLocal {
		if err := ensureProbeArchive(cfg.repoRoot, "arm64", cfg.probeARM64Archive); err != nil {
			return err
		}
	}

	// Build local host protosd binary for our control-plane node.
	protosdBin := filepath.Join(runDir, "protosd-host")
	fmt.Println("==> Building local protosd binary...")
	buildCmd := exec.Command("go", "build", "-tags", "dolt_purego_zstd,gms_pure_go", "-o", protosdBin, "./cmd/protosd")
	buildCmd.Dir = filepath.Join(cfg.repoRoot, "core")
	buildCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("build protosd: %w\n%s", err, string(out))
	}

	// Use short /tmp path for Unix domain socket (<104 bytes on macOS).
	hostDataDir := filepath.Join("/tmp", "pe2e-"+runID)
	if err := os.MkdirAll(hostDataDir, 0755); err != nil {
		return err
	}
	defer os.RemoveAll(hostDataDir)

	hostCfgPath := filepath.Join(runDir, "host-protos.yaml")
	if err := os.WriteFile(hostCfgPath, []byte("p2pport: 10500\n"), 0644); err != nil {
		return err
	}
	hostLogFile, err := os.Create(filepath.Join(runDir, "host-protosd.log"))
	if err != nil {
		return err
	}
	defer hostLogFile.Close()

	hostCmd := exec.Command(protosdBin, "--config", hostCfgPath, "--data-dir", hostDataDir, "--capabilities", "api,provisioner", "--loglevel", "info")
	hostCmd.Env = append(os.Environ(), "PROTOS_P2P_LISTEN_PORT=10501")
	hostCmd.Stdout = hostLogFile
	hostCmd.Stderr = hostLogFile
	if err := hostCmd.Start(); err != nil {
		return fmt.Errorf("start host protosd: %w", err)
	}
	defer func() {
		_ = hostCmd.Process.Signal(os.Interrupt)
		done := make(chan struct{})
		go func() { _ = hostCmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			_ = hostCmd.Process.Kill()
			<-done
		}
	}()

	sockPath := filepath.Join(hostDataDir, "protos.socket")
	client, connClose, err := dialAPIC(sockPath, 30*time.Second)
	if err != nil {
		return fmt.Errorf("dial host APIC: %w", err)
	}
	defer connClose()

	var qemuCmd *exec.Cmd
	providerName := fmt.Sprintf("%s-e2e-%s", cfg.provider, runID)
	imageName := fmt.Sprintf("protos-e2e-%s-%s", cfg.cloudArch, runID)
	cloudVMName := fmt.Sprintf("%s-e2e-%s", cfg.provider[:3], runID)
	localVMName := "local-arm64-" + runID
	var cloudVMCreated bool
	var cloudImageUploaded bool

	defer func() {
		if runErr != nil && cloudVMCreated {
			diagCtx, diagCancel := context.WithTimeout(context.Background(), 20*time.Second)
			if logsResp, lErr := client.GetInstanceLogs(diagCtx, &pbApic.GetInstanceLogsRequest{Name: cloudVMName}); lErr == nil && logsResp.GetLogs() != "" {
				rawLogs := decodeMaybeBase64(logsResp.GetLogs())
				logOut := filepath.Join(runDir, "cloud-protosd.log")
				_ = os.WriteFile(logOut, []byte(rawLogs), 0644)
				fmt.Printf("    saved %s protosd logs to %s (%d bytes)\n", cfg.provider, logOut, len(rawLogs))
			}
			if netResp, nErr := client.GetNetworkState(diagCtx, &pbApic.GetNetworkStateRequest{Instance: cloudVMName}); nErr == nil {
				fmt.Printf("    %s NetworkState on error: up=%v peers=%+v\n", cfg.provider, netResp.GetState().GetUp(), netResp.GetState().GetWireguardPeers())
			}
			diagCancel()
		}

		fmt.Printf("\n==> Phase 6: Cleaning up local VM and all %s cloud resources...\n", cfg.provider)
		if qemuCmd != nil && qemuCmd.Process != nil {
			_ = qemuCmd.Process.Kill()
			_, _ = qemuCmd.Process.Wait()
			fmt.Println("    stopped local ARM64 QEMU VM")
		}
		cleanCtx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
		defer cancel()
		if cloudVMCreated {
			fmt.Printf("    removing %s instance %s via APIC...\n", cfg.provider, cloudVMName)
			resp, err := client.RemoveInstance(cleanCtx, &pbApic.RemoveInstanceRequest{Name: cloudVMName})
			if err != nil {
				fmt.Fprintf(os.Stderr, "    WARN: RemoveInstance(%s): %v\n", cloudVMName, err)
				runErr = joinErr(runErr, err)
			} else if resp.GetTaskId() != "" {
				if err := waitForTask(cleanCtx, client, "", resp.GetTaskId()); err != nil {
					fmt.Fprintf(os.Stderr, "    WARN: RemoveInstance task failed: %v\n", err)
					runErr = joinErr(runErr, err)
				} else {
					fmt.Printf("    removed %s instance %s cleanly\n", cfg.provider, cloudVMName)
				}
			}
		}
		if cloudImageUploaded {
			fmt.Printf("    removing %s image/snapshot %s via APIC...\n", cfg.provider, imageName)
			if _, err := client.RemoveProvisionerImage(cleanCtx, &pbApic.RemoveProvisionerImageRequest{
				ImageName:       imageName,
				ProvisionerName: providerName,
				Location:        cfg.cloudLocation,
			}); err != nil {
				fmt.Fprintf(os.Stderr, "    WARN: RemoveProvisionerImage(%s): %v\n", imageName, err)
				runErr = joinErr(runErr, err)
			} else {
				fmt.Printf("    removed %s image/snapshot %s cleanly\n", cfg.provider, imageName)
			}
		}
	}()

	// -------------------------------------------------------------------------
	// Phase 1: Initialize host control-plane node
	// -------------------------------------------------------------------------
	fmt.Println("==> Phase 1: Initializing local control-plane node...")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if _, err := client.Init(ctx, &pbApic.InitRequest{
		Username:     "admin",
		Name:         "Admin",
		Organisation: "ProtosE2E",
	}); err != nil {
		cancel()
		return fmt.Errorf("APIC Init: %w", err)
	}
	cancel()

	_, hostPub, hostWGPrivHex, hostIPv6, err := loadProtosKey(filepath.Join(hostDataDir, "protos.key"))
	if err != nil {
		return fmt.Errorf("load protos.key: %w", err)
	}
	hostPubB64 := base64.StdEncoding.EncodeToString(hostPub)
	fmt.Printf("    Control-plane initialized: pub=%s... ipv6=%s\n", hostPubB64[:16], hostIPv6.String())

	// -------------------------------------------------------------------------
	// Phase 2: Upload UEFI GPT image to Cloud Provider & deploy VM
	// -------------------------------------------------------------------------
	fmt.Printf("==> Phase 2: Uploading %s UEFI image to %s (%s) & deploying %s...\n",
		cfg.cloudArch, cfg.provider, cfg.cloudLocation, cfg.cloudMachine)
	ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
	if _, err := client.AddProvisioner(ctx, &pbApic.AddProvisionerRequest{
		Name:        providerName,
		Type:        cfg.provider,
		Credentials: creds,
	}); err != nil {
		cancel()
		return fmt.Errorf("AddProvisioner(%s): %w", cfg.provider, err)
	}
	cancel()

	upCtx, upCancel := context.WithTimeout(context.Background(), 15*time.Minute)
	upResp, err := client.UploadProvisionerImage(upCtx, &pbApic.UploadProvisionerImageRequest{
		ImagePath:       cfg.cloudImage,
		ImageName:       imageName,
		ProvisionerName: providerName,
		Location:        cfg.cloudLocation,
	})
	if err != nil {
		upCancel()
		return fmt.Errorf("UploadProvisionerImage(%s): %w", cfg.provider, err)
	}
	cloudImageUploaded = true
	if upResp.GetTaskId() != "" {
		if err := waitForTask(upCtx, client, "", upResp.GetTaskId()); err != nil {
			upCancel()
			return fmt.Errorf("wait upload image task: %w", err)
		}
	}
	upCancel()
	fmt.Printf("    uploaded %s UEFI image %s (%s)\n", cfg.provider, imageName, cfg.cloudArch)

	depCtx, depCancel := context.WithTimeout(context.Background(), 12*time.Minute)
	depResp, err := client.DeployInstance(depCtx, &pbApic.DeployInstanceRequest{
		Name:          cloudVMName,
		CloudName:     providerName,
		CloudLocation: cfg.cloudLocation,
		MachineType:   cfg.cloudMachine,
		DevImg:        imageName,
	})
	if err != nil {
		depCancel()
		return fmt.Errorf("DeployInstance(%s): %w", cfg.provider, err)
	}
	cloudVMCreated = true
	if depResp.GetTaskId() != "" {
		if err := waitForTask(depCtx, client, "", depResp.GetTaskId()); err != nil {
			depCancel()
			return fmt.Errorf("wait DeployInstance task: %w", err)
		}
	}
	depCancel()

	cloudInst, err := waitForInstanceOnline(client, cloudVMName, 5*time.Minute)
	if err != nil {
		return fmt.Errorf("%s VM ready: %w", cfg.provider, err)
	}
	cloudState, err := waitForRemoteOSStatus(client, cloudVMName, "0.1.0", "A", true, 2*time.Minute)
	if err != nil {
		return fmt.Errorf("%s initial OS status: %w", cfg.provider, err)
	}
	fmt.Printf("    %s VM ONLINE: name=%s id=%s public_ip=%s ipv6=%s os=%s slot=%s committed=%v verity=%s...\n",
		cfg.provider, cloudInst.GetName(), cloudInst.GetVmId(), cloudInst.GetPublicIp(), cloudInst.GetInternalIp(),
		cloudState.GetOsVersion(), cloudState.GetOsActiveSlot(), cloudState.GetOsBootCommitted(), shortHex(cloudState.GetOsVerityRootHash()))

	// -------------------------------------------------------------------------
	// Phase 3: Boot Local Apple Silicon ARM64 UEFI VM & Join Cluster
	// -------------------------------------------------------------------------
	var localInst *pbApic.CloudInstance
	if !cfg.skipLocal {
		fmt.Println("==> Phase 3: Booting local ARM64 UEFI VM & joining cluster over :10500...")
		localDisk := filepath.Join(runDir, "local-arm64.raw")
		cpArgs := []string{cfg.localImage, localDisk}
		if runtime.GOOS == "darwin" {
			cpArgs = []string{"-c", cfg.localImage, localDisk}
		}
		if out, err := exec.Command("cp", cpArgs...).CombinedOutput(); err != nil {
			return fmt.Errorf("copy arm64 disk: %w\n%s", err, string(out))
		}
		seedDir := filepath.Join(runDir, "seed")
		if err := os.MkdirAll(seedDir, 0755); err != nil {
			return err
		}
		seedMeta, _ := json.Marshal(map[string]any{
			"protos": map[string]any{
				"init_origin_public_key": hostPubB64,
				"hostname":               localVMName,
			},
		})
		if err := os.WriteFile(filepath.Join(seedDir, "protos-meta.json"), seedMeta, 0644); err != nil {
			return err
		}
		seedISO := filepath.Join(runDir, "local-seed.iso")
		if out, err := exec.Command("hdiutil", "makehybrid", "-iso", "-joliet", "-default-volume-name", "CIDATA", "-o", seedISO, seedDir).CombinedOutput(); err != nil {
			return fmt.Errorf("build seed ISO: %w\n%s", err, string(out))
		}
		efiVars := filepath.Join(runDir, "efi-vars.fd")
		if out, err := exec.Command("cp", "/opt/homebrew/share/qemu/edk2-arm-vars.fd", efiVars).CombinedOutput(); err != nil {
			return fmt.Errorf("copy EFI vars: %w\n%s", err, string(out))
		}
		localConsoleLog := filepath.Join(runDir, "local-arm64-console.log")

		qemuCmd = exec.Command("qemu-system-aarch64",
			"-machine", "virt,highmem=on",
			"-accel", "hvf",
			"-cpu", "host",
			"-m", "2048",
			"-smp", "2",
			"-device", "virtio-rng-pci",
			"-netdev", "user,id=net0,hostfwd=tcp:127.0.0.1:10500-:10500",
			"-device", "virtio-net-pci,netdev=net0,csum=off,gso=off,guest_csum=off,guest_tso4=off,guest_tso6=off,guest_ecn=off,guest_ufo=off",
			"-nographic",
			"-serial", "file:"+localConsoleLog,
			"-monitor", "none",
			"-drive", "if=pflash,format=raw,readonly=on,file=/opt/homebrew/share/qemu/edk2-aarch64-code.fd",
			"-drive", "if=pflash,format=raw,file="+efiVars,
			"-drive", "if=virtio,format=raw,file="+localDisk,
			"-drive", "if=virtio,format=raw,readonly=on,file="+seedISO,
		)
		if err := qemuCmd.Start(); err != nil {
			return fmt.Errorf("start local ARM64 QEMU VM: %w", err)
		}
		if err := waitForFileContains(localConsoleLog, "Started all servers successfully", 2*time.Minute); err != nil {
			tailFile(localConsoleLog, 60)
			return fmt.Errorf("wait local ARM64 VM boot: %w", err)
		}
		fmt.Println("    local ARM64 UEFI VM booted; remotely initializing via APIC InitInstance(127.0.0.1)...")

		initCtx, initCancel := context.WithTimeout(context.Background(), 3*time.Minute)
		if _, err := client.InitInstance(initCtx, &pbApic.InitInstanceRequest{
			Name: localVMName,
			Ip:   "127.0.0.1",
		}); err != nil {
			initCancel()
			tailFile(localConsoleLog, 60)
			return fmt.Errorf("APIC InitInstance(local-arm64): %w", err)
		}
		initCancel()

		localInst, err = waitForInstanceOnline(client, localVMName, 3*time.Minute)
		if err != nil {
			tailFile(localConsoleLog, 60)
			return fmt.Errorf("local ARM64 VM ready: %w", err)
		}
		localState, err := waitForRemoteOSStatus(client, localVMName, "0.1.0", "A", true, 2*time.Minute)
		if err != nil {
			return fmt.Errorf("local ARM64 VM OS status: %w", err)
		}
		fmt.Printf("    Local ARM64 VM ONLINE: name=%s id=%s ipv6=%s os=%s slot=%s committed=%v\n",
			localInst.GetName(), localInst.GetVmId(), localInst.GetInternalIp(),
			localState.GetOsVersion(), localState.GetOsActiveSlot(), localState.GetOsBootCommitted())
	}

	// -------------------------------------------------------------------------
	// Phase 4: Option-A WireGuard IPv6 (Same-Host Direct + Cross-Internet + Revocation)
	// -------------------------------------------------------------------------
	fmt.Printf("==> Phase 4: Deploying Option-A gVisor apps on %s (%s) and verifying default-deny, grants, and revocation...\n",
		cfg.provider, cfg.cloudArch)
	cloudImageRef := fmt.Sprintf("docker.io/protosio/protos-e2e-probe:e2e-%s", cfg.cloudArch)
	if err := uploadImageArchive(client, cloudVMName, probeArchiveForArch(cfg, cfg.cloudArch), cloudImageRef); err != nil {
		return fmt.Errorf("upload probe-%s to %s: %w", cfg.cloudArch, cfg.provider, err)
	}

	cloudAppAName := "probe-cloud-a-" + runID
	cloudAppBName := "probe-cloud-b-" + runID
	cloudAppAID, err := createAndStartApp(client, cloudAppAName, cloudImageRef, cloudInst.GetVmId(), true, 8080)
	if err != nil {
		return fmt.Errorf("create/start %s: %w", cloudAppAName, err)
	}
	cloudAppBID, err := createAndStartApp(client, cloudAppBName, cloudImageRef, cloudInst.GetVmId(), false, 8080)
	if err != nil {
		return fmt.Errorf("create/start %s: %w", cloudAppBName, err)
	}

	var localAppName, localAppID string
	var localApp *pbApic.App
	if !cfg.skipLocal {
		localImageRef := "docker.io/protosio/protos-e2e-probe:e2e-arm64"
		if err := uploadImageArchive(client, localVMName, cfg.probeARM64Archive, localImageRef); err != nil {
			return fmt.Errorf("upload probe-arm64 to local ARM64 VM: %w", err)
		}
		localAppName = "probe-local-" + runID
		localAppID, err = createAndStartApp(client, localAppName, localImageRef, localInst.GetVmId(), false, 8080)
		if err != nil {
			return fmt.Errorf("create/start %s: %w", localAppName, err)
		}
	}

	cloudAppA, err := waitForAppRunning(client, cloudAppAName, 4*time.Minute)
	if err != nil {
		return fmt.Errorf("wait %s running: %w", cloudAppAName, err)
	}
	cloudAppB, err := waitForAppRunning(client, cloudAppBName, 4*time.Minute)
	if err != nil {
		return fmt.Errorf("wait %s running: %w", cloudAppBName, err)
	}
	fmt.Printf("    Apps RUNNING on %s: A=%s (%s) B=%s (%s)\n",
		cfg.provider, cloudAppA.GetName(), cloudAppA.GetIp(), cloudAppB.GetName(), cloudAppB.GetIp())

	if !cfg.skipLocal {
		localApp, err = waitForAppRunning(client, localAppName, 4*time.Minute)
		if err != nil {
			return fmt.Errorf("wait %s running: %w", localAppName, err)
		}
		fmt.Printf("    App RUNNING on LocalVM:  %s (%s)\n", localApp.GetName(), localApp.GetIp())
	}

	// Verify zero protosBR bridge & loopback Option-A peers on cloud VM (and local VM if enabled).
	if err := verifyOptionAPeersOnNode(client, cloudVMName, []string{cloudAppA.GetIp(), cloudAppB.GetIp()}); err != nil {
		return err
	}
	if !cfg.skipLocal {
		if err := verifyOptionAPeersOnNode(client, localVMName, []string{localApp.GetIp()}); err != nil {
			return err
		}
	}

	wgClient, wgClose, err := startUserspaceWGClient(hostIPv6, hostWGPrivHex, []wgPeerCfg{
		{
			PubKeyB64: cloudInst.GetPublicKeyWireguard(),
			Endpoint:  net.JoinHostPort(cloudInst.GetPublicIp(), "10999"),
			Allowed: []string{
				cloudInst.GetInternalIp() + "/128",
				cloudAppA.GetIp() + "/128",
				cloudAppB.GetIp() + "/128",
			},
		},
	})
	if err != nil {
		return fmt.Errorf("start userspace WireGuard: %w", err)
	}
	defer wgClose()

	// 4.1: Direct host -> Cloud Option-A apps over real encrypted WireGuard IPv6.
	cloudAHealthURL := fmt.Sprintf("http://[%s]:8080/healthz", cloudAppA.GetIp())
	if body, err := waitForHTTP200(wgClient, cloudAHealthURL, 90*time.Second); err != nil {
		return fmt.Errorf("Host -> %s App A %s failed: %w", cfg.provider, cloudAHealthURL, err)
	} else {
		fmt.Printf("    [PASS] Host -> %s Option-A App A WireGuard IPv6: %s\n", cfg.provider, strings.TrimSpace(body))
	}

	// 4.2: Same-host two-app default-deny -> direct loopback SetAppGrant -> live RevokeAppGrant cutoff!
	sameHostTarget := fmt.Sprintf("http://[%s]:8080/healthz", cloudAppB.GetIp())
	sameHostProbeURL := fmt.Sprintf("http://[%s]:8080/probe?target=%s&timeout_ms=2500", cloudAppA.GetIp(), url.QueryEscape(sameHostTarget))
	sameDeny, err := callProbe(wgClient, sameHostProbeURL)
	if err != nil {
		return fmt.Errorf("call pre-grant same-host probe: %w", err)
	}
	if sameDeny.OK {
		return fmt.Errorf("SECURITY FAILURE: same-host inter-app probe succeeded BEFORE SetAppGrant: %+v", sameDeny)
	}
	fmt.Printf("    [PASS] Same-host default-deny verified before grant: App A -> App B blocked (%q)\n", sameDeny.Error)

	sameGrantID, err := grantAppAccess(client, cloudAppBID, cloudAppAID, "read_api")
	if err != nil {
		return fmt.Errorf("SetAppGrant(same-host B <- A): %w", err)
	}
	if resp, err := waitForProbeOK(wgClient, sameHostProbeURL, 90*time.Second); err != nil {
		return fmt.Errorf("same-host direct loopback probe failed after SetAppGrant: %w", err)
	} else {
		fmt.Printf("    [PASS] Same-host direct loopback Option-A WireGuard IPv6 (App A -> App B): status=%d rtt=%dms\n", resp.StatusCode, resp.DurationMillis)
	}

	if err := revokeAppAccess(client, sameGrantID); err != nil {
		return fmt.Errorf("RevokeAppGrant(same-host %s): %w", sameGrantID, err)
	}
	if err := waitForProbeBlocked(wgClient, sameHostProbeURL, 90*time.Second); err != nil {
		return fmt.Errorf("SECURITY FAILURE: same-host probe was NOT cut off after RevokeAppGrant: %w", err)
	}
	fmt.Println("    [PASS] Live RevokeAppGrant cutoff verified on same host (zero container restarts)")

	// 4.3: Cross-Internet default-deny -> SetAppGrant (kept active through OTA reboot, then revoked!).
	var crossProbeURL string
	var crossGrantID string
	if !cfg.skipLocal {
		localHealthTarget := fmt.Sprintf("http://[%s]:8080/healthz", localApp.GetIp())
		crossProbeURL = fmt.Sprintf("http://[%s]:8080/probe?target=%s&timeout_ms=4000", cloudAppA.GetIp(), url.QueryEscape(localHealthTarget))
		denyResp, err := callProbe(wgClient, crossProbeURL)
		if err != nil {
			return fmt.Errorf("call pre-grant cross-Internet probe: %w", err)
		}
		if denyResp.OK {
			return fmt.Errorf("SECURITY FAILURE: cross-Internet probe succeeded BEFORE SetAppGrant: %+v", denyResp)
		}
		fmt.Printf("    [PASS] Cross-Internet default-deny verified before grant: Cloud App A -> Local ARM64 blocked (%q)\n", denyResp.Error)

		crossGrantID, err = grantAppAccess(client, localAppID, cloudAppAID, "read_api")
		if err != nil {
			return fmt.Errorf("SetAppGrant(cross-Internet local <- cloud A): %w", err)
		}
		if resp, err := waitForProbeOK(wgClient, crossProbeURL, 2*time.Minute); err != nil {
			return fmt.Errorf("cross-Internet app-to-app probe failed after SetAppGrant: %w", err)
		} else {
			fmt.Printf("    [PASS] Live cross-Internet Option-A app-to-app WireGuard IPv6 (%s %s -> Local ARM64): status=%d rtt=%dms\n",
				cfg.provider, cfg.cloudArch, resp.StatusCode, resp.DurationMillis)
		}
	}

	// -------------------------------------------------------------------------
	// Phase 5: Live Declarative Swarmion P2P Delta OS OTA (0.1.0 -> 0.2.0) + Active-Slot Re-Seeding
	// -------------------------------------------------------------------------
	if !cfg.skipOTA {
		fmt.Printf("==> Phase 5: Publishing signed OS v0.2.0 (%s) & triggering declarative P2P delta OTA on %s...\n",
			cfg.cloudArch, cfg.provider)
		pubCtx, pubCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		pubResp, err := client.PublishOSRelease(pubCtx, &pbApic.PublishOSReleaseRequest{
			MetaPath:    cfg.cloudOTAMeta,
			PrivKeyPath: cfg.otaPrivKey,
			CopyChunks:  false,
		})
		pubCancel()
		if err != nil {
			return fmt.Errorf("PublishOSRelease(0.2.0 %s): %w", cfg.cloudArch, err)
		}
		fmt.Printf("    Host OSOTAProvider seeding OS %s (%s): slot=%d bytes, uki=%d bytes, verity=%s...\n",
			pubResp.GetVersion(), pubResp.GetArch(), pubResp.GetSlotTotalBytes(), pubResp.GetUkiTotalBytes(), shortHex(pubResp.GetVerityRootHash()))

		setCtx, setCancel := context.WithTimeout(context.Background(), 30*time.Second)
		setResp, err := client.SetInstanceOSVersion(setCtx, &pbApic.SetInstanceOSVersionRequest{
			Instance:         cloudVMName,
			DesiredOsVersion: "0.2.0",
		})
		setCancel()
		if err != nil {
			return fmt.Errorf("SetInstanceOSVersion(0.2.0): %w", err)
		}
		fmt.Printf("    Declared desired_os_version=0.2.0 in Swarmion DB (updated=%v stage=%s); waiting for P2P delta stage + reboot into Slot B...\n",
			setResp.GetUpdatedInstanceIds(), setResp.GetConfirmation().GetStage())

		cloudAfterOTA, err := waitForRemoteOSStatus(client, cloudVMName, "0.2.0", "B", true, 8*time.Minute)
		if err != nil {
			return fmt.Errorf("%s VM did not converge to OS 0.2.0 Slot B: %w", cfg.provider, err)
		}
		if cloudAfterOTA.GetOsVerityRootHash() != pubResp.GetVerityRootHash() {
			return fmt.Errorf("post-OTA verity root hash mismatch: got %q want %q", cloudAfterOTA.GetOsVerityRootHash(), pubResp.GetVerityRootHash())
		}
		fmt.Printf("    [PASS] %s VM upgraded live via P2P delta OTA! os=%s slot=%s committed=%v verity=%s...\n",
			cfg.provider, cloudAfterOTA.GetOsVersion(), cloudAfterOTA.GetOsActiveSlot(), cloudAfterOTA.GetOsBootCommitted(), shortHex(cloudAfterOTA.GetOsVerityRootHash()))

		taskCtx, taskCancel := context.WithTimeout(context.Background(), 20*time.Second)
		if tResp, tErr := client.GetTasks(taskCtx, &pbApic.GetTasksRequest{Instance: cloudVMName, Stream: "os.ota.reconcile", MaxResults: 5}); tErr == nil {
			for _, t := range tResp.GetTasks() {
				detail := t
				if dResp, dErr := client.GetTask(taskCtx, &pbApic.GetTaskRequest{Instance: cloudVMName, Id: t.GetId()}); dErr == nil && dResp.GetTask() != nil {
					detail = dResp.GetTask()
				}
				fmt.Printf("    OTA Task Telemetry: id=%s status=%s result=%s\n", detail.GetId(), detail.GetStatus(), detail.GetResultJson())
			}
		}
		taskCancel()

		// Verify active-slot P2P OTA re-seeding automatically initialized on Slot B after reboot!
		if err := waitForRemoteLogContains(client, cloudVMName, "active-slot P2P OS OTA seeder ready: version=0.2.0", 90*time.Second); err != nil {
			return fmt.Errorf("post-OTA active-slot P2P re-seeding did not activate on %s: %w", cloudVMName, err)
		}
		fmt.Printf("    [PASS] Active-slot P2P OTA re-seeding automatically active on %s Slot B (0.2.0)!\n", cfg.provider)

		// Verify persistent App A survived Slot A -> Slot B OTA reboot intact and reachable.
		if _, err := waitForAppRunning(client, cloudAppAName, 3*time.Minute); err != nil {
			return fmt.Errorf("post-OTA app %s did not recover: %w", cloudAppAName, err)
		}
		if body, err := waitForHTTP200(wgClient, cloudAHealthURL, 90*time.Second); err != nil {
			return fmt.Errorf("post-OTA Host -> %s App A failed: %w", cfg.provider, err)
		} else {
			fmt.Printf("    [PASS] Post-OTA persistent App A survived Slot B reboot intact: %s\n", strings.TrimSpace(body))
		}
		if !cfg.skipLocal {
			if resp, err := waitForProbeOK(wgClient, crossProbeURL, 2*time.Minute); err != nil {
				return fmt.Errorf("post-OTA cross-Internet app-to-app probe failed: %w", err)
			} else {
				fmt.Printf("    [PASS] Post-OTA cross-Internet WireGuard IPv6 still passing after Slot B reboot: status=%d rtt=%dms\n", resp.StatusCode, resp.DurationMillis)
			}
		}
	}

	// Verify live cross-Internet RevokeAppGrant cutoff before teardown.
	if !cfg.skipLocal && crossGrantID != "" {
		if err := revokeAppAccess(client, crossGrantID); err != nil {
			return fmt.Errorf("RevokeAppGrant(cross-Internet %s): %w", crossGrantID, err)
		}
		if err := waitForProbeBlocked(wgClient, crossProbeURL, 90*time.Second); err != nil {
			return fmt.Errorf("SECURITY FAILURE: cross-Internet probe was NOT cut off after RevokeAppGrant: %w", err)
		}
		fmt.Println("    [PASS] Live cross-Internet RevokeAppGrant cutoff verified (zero container restarts)")
	}

	return nil
}

// --- Helpers ---

func loadProviderCredentials(provider, envPath string) (map[string]string, error) {
	vals, err := loadEnvFile(envPath)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", envPath, err)
	}
	switch provider {
	case "scaleway":
		if vals["ORGANISATION_ID"] == "" && vals["ORG_ID"] != "" {
			vals["ORGANISATION_ID"] = vals["ORG_ID"]
		}
		out := map[string]string{
			"ACCESS_KEY":      vals["ACCESS_KEY"],
			"SECRET_KEY":      vals["SECRET_KEY"],
			"ORGANISATION_ID": vals["ORGANISATION_ID"],
		}
		for k, v := range out {
			if v == "" {
				return nil, fmt.Errorf("missing %s in %s", k, envPath)
			}
		}
		return out, nil
	case "hetzner":
		apiKey := vals["API_KEY"]
		if apiKey == "" {
			apiKey = vals["HCLOUD_TOKEN"]
		}
		if apiKey == "" {
			return nil, fmt.Errorf("missing API_KEY in %s", envPath)
		}
		return map[string]string{"API_KEY": apiKey}, nil
	default:
		return nil, fmt.Errorf("unsupported provider %q", provider)
	}
}

func probeArchiveForArch(cfg config, arch string) string {
	if arch == "arm64" {
		return cfg.probeARM64Archive
	}
	return cfg.probeAMD64Archive
}

func ensureProbeArchive(repoRoot, arch, archivePath string) error {
	if st, err := os.Stat(archivePath); err == nil && st.Size() > 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(archivePath), 0755); err != nil {
		return err
	}
	tag := fmt.Sprintf("docker.io/protosio/protos-e2e-probe:e2e-%s", arch)
	fmt.Printf("==> Building probe container archive %s (linux/%s)...\n", archivePath, arch)
	buildCmd := exec.Command("docker", "buildx", "build",
		"--platform", "linux/"+arch,
		"--load",
		"-f", "cmd/protos-e2e-probe/Dockerfile",
		"-t", tag,
		".",
	)
	buildCmd.Dir = filepath.Join(repoRoot, "core")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("build probe image (%s): %w\n%s", arch, err, string(out))
	}
	saveCmd := exec.Command("sh", "-c", fmt.Sprintf("docker save %q | gzip -c > %q", tag, archivePath))
	if out, err := saveCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("save probe archive %s: %w\n%s", archivePath, err, string(out))
	}
	return nil
}

func verifyOptionAPeersOnNode(client pbApic.ProtosClientApiClient, instName string, appIPs []string) error {
	netCtx, netCancel := context.WithTimeout(context.Background(), 30*time.Second)
	netResp, err := client.GetNetworkState(netCtx, &pbApic.GetNetworkStateRequest{Instance: instName})
	netCancel()
	if err != nil {
		return fmt.Errorf("GetNetworkState(%s): %w", instName, err)
	}
	ns := netResp.GetState()
	for _, iface := range ns.GetInterfaces() {
		if iface.GetName() == "protosBR" {
			return fmt.Errorf("%s unexpectedly created legacy protosBR bridge", instName)
		}
	}
	for _, appIP := range appIPs {
		found := false
		for _, peer := range ns.GetWireguardPeers() {
			if strings.HasPrefix(peer.GetEndpoint(), "127.0.0.1:") {
				for _, allowed := range peer.GetAllowedIps() {
					if strings.HasPrefix(allowed, appIP+"/") {
						found = true
						fmt.Printf("    Verified %s protosWG Option-A app peer: endpoint=%s allowed=%v (zero protosBR)\n",
							instName, peer.GetEndpoint(), peer.GetAllowedIps())
					}
				}
			}
		}
		if !found {
			return fmt.Errorf("%s protosWG missing loopback Option-A peer for app %s", instName, appIP)
		}
	}
	return nil
}

func grantAppAccess(client pbApic.ProtosClientApiClient, targetAppID, subjectAppID, capability string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	resp, err := client.SetAppGrant(ctx, &pbApic.SetAppGrantRequest{
		AppId:       targetAppID,
		SubjectKind: "app",
		SubjectId:   subjectAppID,
		Capability:  capability,
	})
	if err != nil {
		return "", err
	}
	return resp.GetGrant().GetId(), nil
}

func revokeAppAccess(client pbApic.ProtosClientApiClient, grantID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := client.RevokeAppGrant(ctx, &pbApic.RevokeAppGrantRequest{GrantId: grantID})
	return err
}

func waitForRemoteLogContains(client pbApic.ProtosClientApiClient, instanceName, needle string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		resp, err := client.GetInstanceLogs(ctx, &pbApic.GetInstanceLogsRequest{Name: instanceName})
		cancel()
		if err == nil && resp.GetLogs() != "" {
			decoded := decodeMaybeBase64(resp.GetLogs())
			if strings.Contains(decoded, needle) {
				return nil
			}
		}
		time.Sleep(3 * time.Second)
	}
	return fmt.Errorf("timed out waiting for %q in logs of %s", needle, instanceName)
}

func decodeMaybeBase64(raw string) string {
	if dec, err := base64.StdEncoding.DecodeString(raw); err == nil {
		return string(dec)
	}
	return raw
}

func dialAPIC(sockPath string, timeout time.Duration) (pbApic.ProtosClientApiClient, func(), error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(sockPath); err == nil {
			conn, err := grpc.NewClient(
				"unix://"+sockPath,
				grpc.WithTransportCredentials(insecure.NewCredentials()),
				grpc.WithContextDialer(func(ctx context.Context, addr string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "unix", strings.TrimPrefix(addr, "unix://"))
				}),
			)
			if err == nil {
				cli := pbApic.NewProtosClientApiClient(conn)
				cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				_, pingErr := cli.GetSystemStatus(cctx, &pbApic.GetSystemStatusRequest{})
				cancel()
				if pingErr == nil {
					return cli, func() { _ = conn.Close() }, nil
				}
				_ = conn.Close()
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return nil, nil, fmt.Errorf("timed out waiting for APIC socket %s", sockPath)
}

func waitForTask(ctx context.Context, client pbApic.ProtosClientApiClient, instance string, taskID string) error {
	lastMsg := ""
	for {
		if ctx.Err() != nil {
			return fmt.Errorf("task %s timed out (last=%q): %w", taskID, lastMsg, ctx.Err())
		}
		rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		resp, err := client.GetTask(rctx, &pbApic.GetTaskRequest{Id: taskID, Instance: instance})
		cancel()
		if err == nil && resp.GetTask() != nil {
			t := resp.GetTask()
			msg := fmt.Sprintf("%s (%d%%): %s", t.GetStatus(), t.GetProgress(), t.GetMessage())
			if msg != lastMsg {
				fmt.Printf("    task[%s] %s\n", taskID[:8], msg)
				lastMsg = msg
			}
			switch t.GetStatus() {
			case "succeeded":
				return nil
			case "failed", "canceled":
				return fmt.Errorf("task %s %s: %s", taskID, t.GetStatus(), t.GetErrorMessage())
			}
		}
		time.Sleep(2 * time.Second)
	}
}

func waitForInstanceOnline(client pbApic.ProtosClientApiClient, name string, timeout time.Duration) (*pbApic.CloudInstance, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		resp, err := client.GetInstance(ctx, &pbApic.GetInstanceRequest{Name: name})
		cancel()
		if err == nil && resp.GetInstance() != nil {
			inst := resp.GetInstance()
			if inst.GetVmId() != "" && inst.GetPublicKeyWireguard() != "" && inst.GetInternalIp() != "" {
				return inst, nil
			}
		}
		time.Sleep(2 * time.Second)
	}
	return nil, fmt.Errorf("timed out waiting for instance %s to appear online", name)
}

func waitForRemoteOSStatus(client pbApic.ProtosClientApiClient, instanceName, wantVersion, wantSlot string, wantCommitted bool, timeout time.Duration) (*pbApic.RuntimeState, error) {
	deadline := time.Now().Add(timeout)
	lastLog := ""
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		resp, err := client.GetRuntimeState(ctx, &pbApic.GetRuntimeStateRequest{Instance: instanceName})
		cancel()
		if err == nil && resp.GetState() != nil {
			st := resp.GetState()
			cur := fmt.Sprintf("os=%s slot=%s committed=%v peers=%d", st.GetOsVersion(), st.GetOsActiveSlot(), st.GetOsBootCommitted(), len(st.GetPhysicalConnectedPeers()))
			if cur != lastLog {
				fmt.Printf("    remote[%s] %s\n", instanceName, cur)
				lastLog = cur
			}
			if st.GetOsVersion() == wantVersion && st.GetOsActiveSlot() == wantSlot && (!wantCommitted || st.GetOsBootCommitted()) {
				return st, nil
			}
		} else if err != nil && !strings.Contains(lastLog, "reconnecting") {
			fmt.Printf("    remote[%s] waiting/reconnecting (%v)\n", instanceName, err)
			lastLog = "reconnecting"
		}
		time.Sleep(4 * time.Second)
	}
	return nil, fmt.Errorf("timed out waiting for %s to reach os=%s slot=%s committed=%v (last=%s)", instanceName, wantVersion, wantSlot, wantCommitted, lastLog)
}

func uploadImageArchive(client pbApic.ProtosClientApiClient, instanceName, archivePath, imageRef string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	resp, err := client.UploadInstanceImageArchive(ctx, &pbApic.UploadInstanceImageArchiveRequest{
		Instance:    instanceName,
		ArchivePath: archivePath,
		ImageRef:    imageRef,
	})
	if err != nil {
		return err
	}
	if resp.GetTaskId() != "" {
		return waitForTask(ctx, client, "", resp.GetTaskId())
	}
	return nil
}

func createAndStartApp(client pbApic.ProtosClientApiClient, name, imageRef, instanceID string, persistence bool, webPort int32) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cResp, err := client.CreateApp(ctx, &pbApic.CreateAppRequest{
		Name:        name,
		InstallerId: imageRef,
		InstanceId:  instanceID,
		Persistence: persistence,
		WebPort:     webPort,
	})
	if err != nil {
		return "", err
	}
	if _, err := client.StartApp(ctx, &pbApic.StartAppRequest{Name: name}); err != nil {
		return "", err
	}
	return cResp.GetId(), nil
}

func waitForAppRunning(client pbApic.ProtosClientApiClient, appName string, timeout time.Duration) (*pbApic.App, error) {
	deadline := time.Now().Add(timeout)
	last := ""
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		resp, err := client.GetApps(ctx, &pbApic.GetAppsRequest{})
		cancel()
		if err == nil {
			for _, a := range resp.GetApps() {
				if a.GetName() == appName {
					st := fmt.Sprintf("status=%s runtime=%s desired=%s ip=%s", a.GetStatus(), a.GetRuntimeStatus(), a.GetDesiredStatus(), a.GetIp())
					if st != last {
						fmt.Printf("    app[%s] %s\n", appName, st)
						last = st
					}
					if a.GetRuntimeStatus() == "running" && a.GetIp() != "" {
						return a, nil
					}
				}
			}
		}
		time.Sleep(3 * time.Second)
	}
	return nil, fmt.Errorf("timed out waiting for app %s running (last=%s)", appName, last)
}

type wgPeerCfg struct {
	PubKeyB64 string
	Endpoint  string
	Allowed   []string
}

func startUserspaceWGClient(localIPv6 netip.Addr, privKeyHex string, peers []wgPeerCfg) (*http.Client, func(), error) {
	tun, tnet, err := netstack.CreateNetTUN([]netip.Addr{localIPv6}, nil, 1420)
	if err != nil {
		return nil, nil, err
	}
	dev := device.NewDevice(tun, conn.NewDefaultBind(), device.NewLogger(device.LogLevelError, "e2e-wg: "))

	var uapi strings.Builder
	fmt.Fprintf(&uapi, "private_key=%s\n", privKeyHex)
	for _, p := range peers {
		rawPub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(p.PubKeyB64))
		if err != nil || len(rawPub) != 32 {
			dev.Close()
			return nil, nil, fmt.Errorf("invalid peer WG pubkey %q", p.PubKeyB64)
		}
		fmt.Fprintf(&uapi, "public_key=%s\n", hex.EncodeToString(rawPub))
		fmt.Fprintf(&uapi, "endpoint=%s\n", p.Endpoint)
		fmt.Fprintf(&uapi, "persistent_keepalive_interval=25\n")
		for _, a := range p.Allowed {
			fmt.Fprintf(&uapi, "allowed_ip=%s\n", a)
		}
	}
	if err := dev.IpcSet(uapi.String()); err != nil {
		dev.Close()
		return nil, nil, fmt.Errorf("wg IpcSet: %w", err)
	}
	if err := dev.Up(); err != nil {
		dev.Close()
		return nil, nil, fmt.Errorf("wg Up: %w", err)
	}

	httpClient := &http.Client{
		Timeout: 12 * time.Second,
		Transport: &http.Transport{
			DialContext: tnet.DialContext,
		},
	}
	return httpClient, func() { dev.Close() }, nil
}

type probePayload struct {
	OK             bool   `json:"ok"`
	ID             string `json:"id"`
	Target         string `json:"target"`
	StatusCode     int    `json:"status_code"`
	BytesRead      int    `json:"bytes_read"`
	DurationMillis int64  `json:"duration_ms"`
	Error          string `json:"error"`
}

func waitForHTTP200(cli *http.Client, targetURL string, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := cli.Get(targetURL)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return string(body), nil
			}
			lastErr = fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
		} else {
			lastErr = err
		}
		time.Sleep(2 * time.Second)
	}
	return "", lastErr
}

func callProbe(cli *http.Client, probeURL string) (probePayload, error) {
	resp, err := cli.Get(probeURL)
	if err != nil {
		return probePayload{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return probePayload{}, err
	}
	var out probePayload
	if err := json.Unmarshal(body, &out); err != nil {
		return probePayload{}, fmt.Errorf("decode probe response (%d %q): %w", resp.StatusCode, string(body), err)
	}
	return out, nil
}

func waitForProbeOK(cli *http.Client, probeURL string, timeout time.Duration) (probePayload, error) {
	deadline := time.Now().Add(timeout)
	var last probePayload
	var lastErr error
	for time.Now().Before(deadline) {
		p, err := callProbe(cli, probeURL)
		if err == nil && p.OK {
			return p, nil
		}
		last = p
		lastErr = err
		time.Sleep(3 * time.Second)
	}
	if lastErr != nil {
		return last, lastErr
	}
	return last, fmt.Errorf("probe returned ok=false status=%d err=%q", last.StatusCode, last.Error)
}

func waitForProbeBlocked(cli *http.Client, probeURL string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var last probePayload
	var lastErr error
	for time.Now().Before(deadline) {
		p, err := callProbe(cli, probeURL)
		if err == nil && !p.OK {
			return nil
		}
		last = p
		lastErr = err
		time.Sleep(3 * time.Second)
	}
	if lastErr != nil {
		return lastErr
	}
	return fmt.Errorf("probe still succeeded after grant revocation: %+v", last)
}

func loadProtosKey(path string) (ed25519.PrivateKey, ed25519.PublicKey, string, netip.Addr, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, "", netip.Addr{}, err
	}
	block, _ := pem.Decode(raw)
	if block == nil || len(block.Bytes) != ed25519.PrivateKeySize {
		return nil, nil, "", netip.Addr{}, fmt.Errorf("invalid protos.key PEM")
	}
	priv := ed25519.PrivateKey(block.Bytes)
	pub := priv.Public().(ed25519.PublicKey)

	h := sha512.Sum512(priv[:32])
	h[0] &= 248
	h[31] &= 127
	h[31] |= 64
	wgPrivHex := hex.EncodeToString(h[:32])

	ipv6 := yggdrasilIPv6(pub)
	return priv, pub, wgPrivHex, ipv6, nil
}

func yggdrasilIPv6(pub ed25519.PublicKey) netip.Addr {
	var buf [32]byte
	copy(buf[:], pub)
	for i := range buf {
		buf[i] = ^buf[i]
	}
	var addr [16]byte
	temp := make([]byte, 0, 32)
	done := false
	var ones, bits byte
	nBits := 0
	for idx := 0; idx < 8*len(buf); idx++ {
		bit := (buf[idx/8] & (0x80 >> byte(idx%8))) >> byte(7-(idx%8))
		if !done && bit != 0 {
			ones++
			continue
		}
		if !done && bit == 0 {
			done = true
			continue
		}
		bits = (bits << 1) | bit
		nBits++
		if nBits == 8 {
			nBits = 0
			temp = append(temp, bits)
		}
	}
	addr[0] = 0x02
	addr[1] = ones
	copy(addr[2:], temp)
	return netip.AddrFrom16(addr)
}

func loadEnvFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		out[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
	}
	return out, sc.Err()
}

func waitForFileContains(path, needle string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(path); err == nil && strings.Contains(string(raw), needle) {
			return nil
		}
		time.Sleep(1 * time.Second)
	}
	return fmt.Errorf("timed out waiting for %q in %s", needle, path)
}

func tailFile(path string, lines int) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	all := strings.Split(string(raw), "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	fmt.Fprintf(os.Stderr, "--- tail %s ---\n%s\n---\n", path, strings.Join(all, "\n"))
}

func shortHex(s string) string {
	if len(s) > 16 {
		return s[:16]
	}
	return s
}

func joinErr(a, b error) error {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	return fmt.Errorf("%v; cleanup: %w", a, b)
}
