# Protos Linux Server OS (`os/`)

UEFI-only, non-systemd, non-FHS, `containerd`-free, immutable Linux server OS builder for Protos.

## Architecture

- **Bootloader**: Standalone `systemd-boot` EFI binary (`/EFI/BOOT/BOOT{AA64,X64}.EFI`) extracted from Debian Stable (`systemd-boot-efi`) with filename-based Automatic Boot Assessment (`+3-0` tries) and `editor no`. Zero `systemd` in Linux userspace.
- **Kernel & Integrity**: Debian Stable LTS kernel (`linux-image-arm64` / `linux-image-amd64`) packaged as a signed Unified Kernel Image (UKI) with Runtime KSPP cmdline flags, pure-Go initramfs (`protos-stage1`), and read-only `EROFS` + `dm-verity` A/B slots (`PROTOS-OS-A` / `PROTOS-OS-B`).
- **PID 1**: Tiny offline Go `protos-init` supervising `protosd` and exposing a local `0600` Unix-socket gRPC API (`/run/protos-init.sock`).
- **Native Runtime (`containerd`-free)**: `protosd` manages content-addressed OCI & Wasm images directly on Btrfs CoW subvolumes and launches detached per-app `protos-runner` processes wrapping `runsc` (gVisor `--platform=systrap --network=sandbox`) for containers and `wasmtime` (WASI 0.2) for WebAssembly components.
- **Per-App Networking (Option A)**: Each app receives an isolated WireGuard router netns (`wg-<app>`) linked via point-to-point `veth` to its sandbox netns (`app-<app>`) carrying its Yggdrasil-derived `02xx::` IPv6 address—zero shared bridge and zero WireGuard key exposure inside apps.
- **P2P Delta OTA (`core/internal/osota`)**: Ed25519-signed OS release manifests (`protos-os-release`) indexed with SwarmFS-identical FastCDC + BLAKE3 chunks and synchronized over `protosd`'s shared Noise-encrypted `go-libp2p` host (`/protos/os-ota/0.0.1`), reusing unchanged active-slot blocks locally via `HostInit.StageOSUpdate` `CopyFromActive`.
- **Persistent State**: Dedicated `PROTOSDATA` Btrfs partition mounted at `/state`, completely untouched by A/B OS upgrades.

## Common Commands

```sh
task -t os/Taskfile.yml contracts
task -t os/Taskfile.yml build:arm64
task -t os/Taskfile.yml build:amd64
task -t os/Taskfile.yml build:vhdx ARCH=amd64   # Windows Hyper-V Gen 2 VHDX
task -t os/Taskfile.yml test:ab ARCH=arm64      # UEFI A/B rollback & dm-verity tamper tests
task -t os/Taskfile.yml test:runtime ARCH=arm64 # gVisor + Wasmtime + WireGuard + SIGKILL survival
task -t os/Taskfile.yml test:ota ARCH=arm64     # 2-node libp2p BLAKE3 delta OTA (<20% wire)
```

## Booting Across Platforms (Identical GPT `.raw` Artifact)

- **macOS (Apple Silicon)**: `VZEFIBootLoader` via `core/provisioners/local_macos` using `os/out/arm64/protos-<ver>-arm64.raw`.
- **Linux (QEMU/KVM + OVMF)**:
  ```sh
  qemu-system-x86_64 -enable-kvm -machine q35 -cpu host -m 2048 -smp 2 \
    -drive if=pflash,format=raw,readonly=on,file=/usr/share/OVMF/OVMF_CODE.fd \
    -drive if=pflash,format=raw,file=./efi-vars.fd \
    -drive if=virtio,format=raw,file=os/out/amd64/protos-0.1.0-amd64.raw
  ```
- **Windows (Hyper-V Gen 2)**: Build with `task -t os/Taskfile.yml build:vhdx ARCH=amd64` and attach `os/out/amd64/protos-<ver>-amd64.vhdx` to a Generation 2 VM (UEFI).
- **Cloud (Scaleway & Hetzner UEFI)**: Upload `os/out/amd64/protos-<ver>-amd64.raw` (or `arm64` on ARM instances) through Protos provisioners using strictly typed JSON metadata (`{"protos":{"init_origin_public_key":"..."}}`).
