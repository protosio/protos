# Protos Linux Server OS (`os/`)

UEFI-only, non-systemd, non-FHS, immutable Linux server OS builder for Protos.

## Architecture

- **Bootloader**: Standalone `systemd-boot` EFI binary (`/EFI/BOOT/BOOT{AA64,X64}.EFI`) extracted from Debian Stable (`systemd-boot-efi`) with filename-based Automatic Boot Assessment (`+3-0` tries) and `editor no`. Zero `systemd` in Linux userspace.
- **Kernel & Integrity**: Debian Stable LTS kernel (`linux-image-arm64` / `linux-image-amd64`) packaged as a signed Unified Kernel Image (UKI) with Runtime KSPP cmdline flags, pure-Go initramfs (`protos-stage1`), and read-only `EROFS` + `dm-verity` A/B slots (`PROTOS-OS-A` / `PROTOS-OS-B`).
- **PID 1**: Tiny offline Go `protos-init` supervising `protosd` and exposing a local `0600` Unix-socket gRPC API (`/run/protos-init.sock`).
- **Persistent State**: Dedicated `PROTOSDATA` Btrfs partition mounted at `/state`, completely untouched by A/B OS upgrades.

## Common Commands

```sh
task -t os/Taskfile.yml contracts
task -t os/Taskfile.yml build:arm64
task -t os/Taskfile.yml build:amd64
task -t os/Taskfile.yml test:ab ARCH=arm64
```
