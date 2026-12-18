#!/usr/bin/env bash
set -euo pipefail

# Hermetic builder for Protos Linux Server (UEFI-only, non-systemd, non-FHS, EROFS + dm-verity + UKI).
# Runs completely unprivileged (no loop devices or mount syscalls required).

ARCH="${ARCH:-$(dpkg --print-architecture)}"
VERSION="${VERSION:-0.1.0}"
SLOT="${SLOT:-A}"
PROFILE="${PROFILE:-prod}"
BOOT_COMMIT_TIMEOUT="${BOOT_COMMIT_TIMEOUT:-90s}"
VERITY_MODE="${VERITY_MODE:-panic_on_corruption}"
PROTOSD_BIN="${PROTOSD_BIN:-/input/protosd}"
STAGE1_BIN="${STAGE1_BIN:-/input/protos-stage1}"
INIT_BIN="${INIT_BIN:-/input/protos-init}"
RUNNER_BIN="${RUNNER_BIN:-/input/protos-runner}"
RUNSC_BIN="${RUNSC_BIN:-/usr/local/bin/runsc}"
WASMTIME_BIN="${WASMTIME_BIN:-/usr/local/bin/wasmtime}"
TEST_ASSETS_DIR="${TEST_ASSETS_DIR:-}"
PROBE_MODE="${PROBE_MODE:-}"
CONSOLE_ARGS="${CONSOLE_ARGS:-}"
ESP_SIZE_MIB="${ESP_SIZE_MIB:-256}"
SLOT_SIZE_MIB="${SLOT_SIZE_MIB:-512}"
DISK_SIZE_GIB="${DISK_SIZE_GIB:-4}"
BUILD_DISK="${BUILD_DISK:-1}"
BUILD_VHDX="${BUILD_VHDX:-0}"
BOOT_TRIES="${BOOT_TRIES:-0}"
OUT_DIR="${OUT_DIR:-/output}"
KEYS_DIR="${KEYS_DIR:-/keys}"
OS_RELEASE_PUBKEY="${OS_RELEASE_PUBKEY:-}"

case "$ARCH" in
  arm64)
    EFI_ARCH_SHORT="aa64"
    EFI_BOOT_NAME="BOOTAA64.EFI"
    DEFAULT_CONSOLE="console=ttyAMA0,115200n8 console=hvc0"
    ;;
  amd64)
    EFI_ARCH_SHORT="x64"
    EFI_BOOT_NAME="BOOTX64.EFI"
    DEFAULT_CONSOLE="console=ttyS0,115200n8 console=tty0"
    ;;
  *)
    echo "Unsupported ARCH: $ARCH" >&2
    exit 1
    ;;
esac

if [ -z "$CONSOLE_ARGS" ]; then
  CONSOLE_ARGS="$DEFAULT_CONSOLE"
fi

for bin in "$STAGE1_BIN" "$INIT_BIN" "$PROTOSD_BIN" "$RUNNER_BIN" "$RUNSC_BIN" "$WASMTIME_BIN"; do
  if [ ! -f "$bin" ]; then
    echo "Missing required input binary: $bin" >&2
    exit 1
  fi
done

mkdir -p "$OUT_DIR" "$KEYS_DIR"
WORK="$(mktemp -d /tmp/protos-os-build.XXXXXX)"
trap 'rm -rf "$WORK"' EXIT

# Locate Debian Stable kernel and EFI binaries.
VMLINUZ="$(ls -1 /boot/vmlinuz-* | sort -V | tail -n1)"
KVER="${VMLINUZ#/boot/vmlinuz-}"
SDBOOT_EFI="/usr/lib/systemd/boot/efi/systemd-boot${EFI_ARCH_SHORT}.efi"
EFI_STUB="/usr/lib/systemd/boot/efi/linux${EFI_ARCH_SHORT}.efi.stub"

for f in "$VMLINUZ" "$SDBOOT_EFI" "$EFI_STUB"; do
  if [ ! -f "$f" ]; then
    echo "Required Debian artifact missing: $f" >&2
    exit 1
  fi
done

echo "==> Building Protos Linux Server v${VERSION} (${ARCH}, slot=${SLOT}, profile=${PROFILE}, kernel=${KVER})"

# Generate ephemeral dev/test Secure Boot signing key if none mounted in /keys.
if [ ! -f "$KEYS_DIR/db.key" ] || [ ! -f "$KEYS_DIR/db.crt" ]; then
  openssl req -new -x509 -newkey rsa:2048 -sha256 -days 3650 -nodes \
    -subj "/CN=Protos OS Dev Secure Boot Key/" \
    -keyout "$KEYS_DIR/db.key" -out "$KEYS_DIR/db.crt" >/dev/null 2>&1
fi

# Helper: extract selected kernel modules + transitive deps from Debian modules.dep and decompress to raw signed .ko.
extract_modules() {
  local dest_root="$1"
  shift
  local mod_list=("$@")
  local src_mod_dir="/lib/modules/${KVER}"
  local dst_mod_dir="${dest_root}/lib/modules/${KVER}"
  mkdir -p "$dst_mod_dir"

  python3 - "$src_mod_dir" "$dst_mod_dir" "${mod_list[@]}" <<'PY'
import os, sys, shutil, subprocess

src_dir = sys.argv[1]
dst_dir = sys.argv[2]
wanted = [m.replace("-", "_") for m in sys.argv[3:]]

dep_file = os.path.join(src_dir, "modules.dep")
deps = {}
by_name = {}
with open(dep_file, "r") as f:
    for line in f:
        line = line.strip()
        if not line or ":" not in line:
            continue
        target, rest = line.split(":", 1)
        target = target.strip()
        dlist = rest.strip().split()
        deps[target] = dlist
        base = os.path.basename(target)
        for suf in (".ko.zst", ".ko.xz", ".ko.gz", ".ko"):
            if base.endswith(suf):
                base = base[:-len(suf)]
                break
        by_name[base.replace("-", "_")] = target

selected = set()
def visit(rel):
    if rel in selected:
        return
    selected.add(rel)
    for d in deps.get(rel, []):
        visit(d)

for w in wanted:
    if w in by_name:
        visit(by_name[w])

# Copy and decompress each module to uncompressed .ko (preserving kernel module signature!).
out_deps = []
def strip_comp(p):
    for suf in (".xz", ".zst", ".gz"):
        if p.endswith(suf):
            return p[:-len(suf)]
    return p

for rel in sorted(selected):
    src = os.path.join(src_dir, rel)
    out_rel = strip_comp(rel)
    dst = os.path.join(dst_dir, out_rel)
    os.makedirs(os.path.dirname(dst), exist_ok=True)
    if rel.endswith(".xz"):
        with open(dst, "wb") as out_f:
            subprocess.check_call(["xz", "-dc", src], stdout=out_f)
    elif rel.endswith(".zst"):
        with open(dst, "wb") as out_f:
            subprocess.check_call(["zstd", "-dc", src], stdout=out_f)
    elif rel.endswith(".gz"):
        with open(dst, "wb") as out_f:
            subprocess.check_call(["gzip", "-dc", src], stdout=out_f)
    else:
        shutil.copy2(src, dst)
    dlist = [strip_comp(d) for d in deps.get(rel, [])]
    out_deps.append(f"{out_rel}: {' '.join(dlist)}\n")

with open(os.path.join(dst_dir, "modules.dep"), "w") as f:
    f.writelines(out_deps)
print(f"    extracted {len(selected)} uncompressed signed kernel modules into {dst_dir}")
PY
}

# 1. Build minimal Go initramfs (protos-stage1 + early storage/verity/erofs modules).
INITRD_ROOT="$WORK/initrd"
mkdir -p "$INITRD_ROOT/dev" "$INITRD_ROOT/proc" "$INITRD_ROOT/sys" "$INITRD_ROOT/newroot"
install -m 0755 "$STAGE1_BIN" "$INITRD_ROOT/init"

EARLY_MODS=(
  virtio virtio_ring virtio_pci virtio_mmio virtio_blk virtio_scsi virtio_console
  nvme_core nvme libata ahci scsi_mod sd_mod
  dm_mod dm_bufio sha256_generic dm_verity
  crc32c_generic crc32c_intel lz4_decompress zstd_decompress erofs softdog
)
extract_modules "$INITRD_ROOT" "${EARLY_MODS[@]}"

(
  cd "$INITRD_ROOT"
  find . -print0 | LC_ALL=C sort -z | cpio --null -o -H newc --owner=0:0 2>/dev/null | zstd -19 -T0 -o "$WORK/initramfs.cpio.zst"
)
echo "    initramfs size: $(du -h "$WORK/initramfs.cpio.zst" | awk '{print $1}')"

# 2. Assemble non-FHS read-only /os/ rootfs tree.
ROOTFS="$WORK/rootfs"
mkdir -p \
  "$ROOTFS/os/bin" \
  "$ROOTFS/os/lib" \
  "$ROOTFS/os/kernel" \
  "$ROOTFS/os/certs" \
  "$ROOTFS/dev" \
  "$ROOTFS/proc" \
  "$ROOTFS/sys" \
  "$ROOTFS/run" \
  "$ROOTFS/tmp" \
  "$ROOTFS/state" \
  "$ROOTFS/lib" \
  "$ROOTFS/etc/ssl/certs"

install -m 0755 "$INIT_BIN" "$ROOTFS/os/bin/protos-init"
install -m 0755 "$PROTOSD_BIN" "$ROOTFS/os/bin/protosd"
install -m 0755 "$RUNNER_BIN" "$ROOTFS/os/bin/protos-runner"
install -m 0755 "$RUNSC_BIN" "$ROOTFS/os/bin/runsc"
if [ -d "/usr/local/bin/gvisor-bin" ]; then
  mkdir -p "$ROOTFS/os/bin/gvisor-bin"
  cp -a /usr/local/bin/gvisor-bin/. "$ROOTFS/os/bin/gvisor-bin/"
fi
install -m 0755 "$WASMTIME_BIN" "$ROOTFS/os/bin/wasmtime"

# Bundle mkfs.btrfs + btrfs + cryptsetup and any dynamic ELF loaders/libs needed by runtimes inside /os/lib via patchelf (no /usr tree!).
install -m 0755 "$(command -v mkfs.btrfs)" "$ROOTFS/os/bin/mkfs.btrfs"
install -m 0755 "$(command -v btrfs)" "$ROOTFS/os/bin/btrfs"
install -m 0755 "$(command -v cryptsetup)" "$ROOTFS/os/bin/cryptsetup"

declare -A COPIED_INTERP=()
for bin in "$ROOTFS/os/bin/mkfs.btrfs" "$ROOTFS/os/bin/btrfs" "$ROOTFS/os/bin/cryptsetup" "$ROOTFS/os/bin/runsc" "$ROOTFS/os/bin/wasmtime"; do
  interp="$(patchelf --print-interpreter "$bin" 2>/dev/null || true)"
  if [ -z "$interp" ]; then
    continue
  fi
  ld_name="$(basename "$interp")"
  if [ -f "$interp" ]; then
    cp -L "$interp" "$ROOTFS/os/lib/$ld_name"
    chmod 0755 "$ROOTFS/os/lib/$ld_name"
    COPIED_INTERP["$ld_name"]=1
  fi
  ldd "$bin" 2>/dev/null | awk '/=> \// {print $3}' | while IFS= read -r lib; do
    if [ -f "$lib" ]; then
      cp -L "$lib" "$ROOTFS/os/lib/$(basename "$lib")"
      chmod 0755 "$ROOTFS/os/lib/$(basename "$lib")"
    fi
  done
  patchelf --set-interpreter "/os/lib/$ld_name" --force-rpath --set-rpath "/os/lib" "$bin"
done
for lib in "$ROOTFS/os/lib/"*.so*; do
  [ -f "$lib" ] || continue
  base="$(basename "$lib")"
  if [ -z "${COPIED_INTERP[$base]:-}" ]; then
    patchelf --force-rpath --set-rpath "/os/lib" "$lib" 2>/dev/null || true
  fi
done

# Optional test-only assets (used exclusively by test:runtime, never in prod images).
if [ -n "$TEST_ASSETS_DIR" ] && [ -d "$TEST_ASSETS_DIR" ]; then
  mkdir -p "$ROOTFS/os/test-assets"
  cp -a "$TEST_ASSETS_DIR/." "$ROOTFS/os/test-assets/"
fi

# Copy CA certificates, pinned OS release Ed25519 public key(s), and compatibility symlinks.
cp -L /etc/ssl/certs/ca-certificates.crt "$ROOTFS/os/certs/ca-certificates.crt"
if [ -n "$OS_RELEASE_PUBKEY" ]; then
  printf '%s\n' "$OS_RELEASE_PUBKEY" > "$ROOTFS/os/certs/os-release.pub"
  chmod 0644 "$ROOTFS/os/certs/os-release.pub"
elif [ -f "$KEYS_DIR/os-release.pub" ]; then
  install -m 0644 "$KEYS_DIR/os-release.pub" "$ROOTFS/os/certs/os-release.pub"
fi
ln -s /os/certs/ca-certificates.crt "$ROOTFS/etc/ssl/certs/ca-certificates.crt"
ln -s /run/resolv.conf "$ROOTFS/etc/resolv.conf"
ln -s /os/kernel/modules "$ROOTFS/lib/modules"

# Extract runtime kernel modules (Btrfs, FAT32 ESP, ISO9660, WireGuard, nftables, dm-crypt, NICs, TPM2, KVM).
RUNTIME_MODS=(
  crc32c_generic crc32c_intel xxhash_generic blake2b_generic zstd_compress zstd_decompress
  btrfs efivarfs vfat nls_cp437 nls_iso8859_1 nls_ascii nls_utf8 iso9660 overlay
  cryptd aes_ti aes_ce_cipher aes_ce_blk aes_neon_blk sha256_arm64 aesni_intel sha256_ssse3
  xts essiv algif_skcipher algif_hash algif_aead dm-crypt
  virtio_net e1000 e1000e igb ixgbe r8169
  wireguard veth tun tap nf_tables nft_nat nft_ct nft_reject nft_reject_inet nft_reject_ipv4 nft_reject_ipv6 ip_tables ip6_tables
  softdog iTCO_wdt tpm_tis tpm_crb kvm kvm_intel kvm_amd
  evdev button gpio_keys
  virtio_rng virtio_balloon virtio_vsock vmw_vsock_virtio_transport
)
extract_modules "$WORK/rtmods" "${RUNTIME_MODS[@]}"
mv "$WORK/rtmods/lib/modules" "$ROOTFS/os/kernel/modules"

# Write immutable /os/manifest.json.
BUILD_TIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
RUNSC_VER="$("$RUNSC_BIN" --version 2>/dev/null | head -n1 || echo unknown)"
WASMTIME_VER="$("$WASMTIME_BIN" --version 2>/dev/null | head -n1 || echo unknown)"
jq -n \
  --arg version "$VERSION" \
  --arg arch "$ARCH" \
  --arg profile "$PROFILE" \
  --arg kernel "$KVER" \
  --arg build_time "$BUILD_TIME" \
  --arg probe_mode "$PROBE_MODE" \
  --arg runsc_version "$RUNSC_VER" \
  --arg wasmtime_version "$WASMTIME_VER" \
  '{
    version: $version,
    arch: $arch,
    profile: $profile,
    kernel_version: $kernel,
    build_time: $build_time,
    components: ({
      runsc: $runsc_version,
      wasmtime: $wasmtime_version
    } + (if $probe_mode != "" then {probe_mode: $probe_mode} else {} end))
  }' > "$ROOTFS/os/manifest.json"

# 3. Pack deterministic read-only EROFS image and append dm-verity v1 SHA-256 hash tree (--no-superblock).
SLOT_IMG="$OUT_DIR/protos-${VERSION}-${ARCH}-slot-${SLOT}.img"
rm -f "$SLOT_IMG"
mkfs.erofs -zlz4hc -b 4096 --all-root -T 0 "$SLOT_IMG" "$ROOTFS" >/dev/null

# Pad EROFS image to a 4096-byte multiple.
DATA_BYTES="$(stat -c %s "$SLOT_IMG")"
PAD_BYTES=$(( ( (DATA_BYTES + 4095) / 4096 ) * 4096 ))
truncate -s "$PAD_BYTES" "$SLOT_IMG"
DATA_BLOCKS=$(( PAD_BYTES / 4096 ))

# Deterministic salt derived from version + arch + slot (64 hex chars = 32 bytes).
VERITY_SALT="$(printf 'protos-os:%s:%s:%s' "$VERSION" "$ARCH" "$SLOT" | sha256sum | awk '{print $1}')"

VERITY_OUT="$WORK/verity.txt"
veritysetup format \
  --format=1 \
  --no-superblock \
  --hash=sha256 \
  --data-block-size=4096 \
  --hash-block-size=4096 \
  --salt="$VERITY_SALT" \
  --data-blocks="$DATA_BLOCKS" \
  --hash-offset="$PAD_BYTES" \
  "$SLOT_IMG" "$SLOT_IMG" > "$VERITY_OUT"

VERITY_ROOT="$(awk '/Root hash:/ {print $3}' "$VERITY_OUT")"
TOTAL_SLOT_BYTES="$(stat -c %s "$SLOT_IMG")"
MAX_SLOT_BYTES=$(( SLOT_SIZE_MIB * 1024 * 1024 ))
if [ "$TOTAL_SLOT_BYTES" -gt "$MAX_SLOT_BYTES" ]; then
  echo "Slot image ($TOTAL_SLOT_BYTES bytes) exceeds partition size ($MAX_SLOT_BYTES bytes)" >&2
  exit 1
fi
echo "    EROFS+verity slot image: $(( TOTAL_SLOT_BYTES / 1024 / 1024 )) MiB (data_blocks=${DATA_BLOCKS}, root=${VERITY_ROOT})"

# 4. Build signed Unified Kernel Image (UKI) embedding Runtime KSPP + dm-verity parameters.
CMDLINE="${CONSOLE_ARGS} panic=1 lockdown=integrity init_on_alloc=1 init_on_free=1 slab_nomerge page_alloc.shuffle=1 randomize_kstack_offset=on vsyscall=none debugfs=off quiet protos.slot=${SLOT} protos.verity_root=${VERITY_ROOT} protos.verity_data_blocks=${DATA_BLOCKS} protos.verity_data_block_size=4096 protos.verity_hash_block_size=4096 protos.verity_hash_start_block=${DATA_BLOCKS} protos.verity_salt=${VERITY_SALT} protos.verity_mode=${VERITY_MODE} protos.profile=${PROFILE} protos.boot_commit_timeout=${BOOT_COMMIT_TIMEOUT}"

cat > "$WORK/os-release" <<EOF
NAME="Protos Linux Server"
ID=protos
PRETTY_NAME="Protos Linux Server ${VERSION}"
VERSION_ID="${VERSION}"
EOF

if [ "$BOOT_TRIES" -gt 0 ]; then
  UKI_NAME="protos-${VERSION}+${BOOT_TRIES}-0.efi"
else
  UKI_NAME="protos-${VERSION}.efi"
fi
UKI_PATH="$OUT_DIR/${UKI_NAME}"

ukify build \
  --linux="$VMLINUZ" \
  --initrd="$WORK/initramfs.cpio.zst" \
  --cmdline="$CMDLINE" \
  --os-release="@$WORK/os-release" \
  --stub="$EFI_STUB" \
  --secureboot-private-key="$KEYS_DIR/db.key" \
  --secureboot-certificate="$KEYS_DIR/db.crt" \
  --signtool=sbsign \
  --output="$UKI_PATH" >/dev/null

echo "    signed UKI: $UKI_PATH ($(du -h "$UKI_PATH" | awk '{print $1}'))"

# Emit machine-readable slot/UKI metadata JSON for OTA staging and test harnesses.
META_PATH="$OUT_DIR/protos-${VERSION}-${ARCH}-slot-${SLOT}.meta.json"
jq -n \
  --arg version "$VERSION" \
  --arg arch "$ARCH" \
  --arg slot "$SLOT" \
  --arg profile "$PROFILE" \
  --arg kernel "$KVER" \
  --arg slot_img "$(basename "$SLOT_IMG")" \
  --arg uki_name "$UKI_NAME" \
  --arg verity_root "$VERITY_ROOT" \
  --arg verity_salt "$VERITY_SALT" \
  --argjson data_blocks "$DATA_BLOCKS" \
  --argjson total_bytes "$TOTAL_SLOT_BYTES" \
  --arg cmdline "$CMDLINE" \
  '{
    version: $version,
    arch: $arch,
    slot: $slot,
    profile: $profile,
    kernel_version: $kernel,
    slot_image: $slot_img,
    uki_name: $uki_name,
    verity_root_hash: $verity_root,
    verity_salt: $verity_salt,
    verity_data_blocks: $data_blocks,
    verity_data_block_size: 4096,
    verity_hash_block_size: 4096,
    rootfs_total_bytes: $total_bytes,
    cmdline: $cmdline
  }' > "$META_PATH"

if [ "$BUILD_DISK" != "1" ]; then
  echo "==> Slot-only build complete."
  exit 0
fi

# 5. Build standalone UEFI GPT raw disk image completely unprivileged (sfdisk + mkfs.vfat + mtools + dd).
DISK_IMG="$OUT_DIR/protos-${VERSION}-${ARCH}.raw"
rm -f "$DISK_IMG"
truncate -s "${DISK_SIZE_GIB}G" "$DISK_IMG"

# Partition offsets in 512-byte sectors (1 MiB aligned = 2048 sectors).
ESP_START=2048
ESP_SECTORS=$(( ESP_SIZE_MIB * 2048 ))
SLOTA_START=$(( ESP_START + ESP_SECTORS ))
SLOT_SECTORS=$(( SLOT_SIZE_MIB * 2048 ))
SLOTB_START=$(( SLOTA_START + SLOT_SECTORS ))
DATA_START=$(( SLOTB_START + SLOT_SECTORS ))

sfdisk --quiet "$DISK_IMG" <<EOF
label: gpt
unit: sectors
first-lba: 2048

start=${ESP_START}, size=${ESP_SECTORS}, type=C12A7328-F81F-11D2-BA4B-00A0C93EC93B, name="PROTOS-ESP"
start=${SLOTA_START}, size=${SLOT_SECTORS}, type=0FC63DAF-8483-4772-8E79-3D69D8477DE4, name="PROTOS-OS-A"
start=${SLOTB_START}, size=${SLOT_SECTORS}, type=0FC63DAF-8483-4772-8E79-3D69D8477DE4, name="PROTOS-OS-B"
start=${DATA_START}, type=0FC63DAF-8483-4772-8E79-3D69D8477DE4, name="PROTOSDATA"
EOF

# Build FAT32 ESP image and populate systemd-boot + loader.conf + signed UKI via mtools.
ESP_IMG="$WORK/esp.img"
truncate -s "${ESP_SIZE_MIB}M" "$ESP_IMG"
mkfs.vfat -F 32 -n "PROTOS-ESP" "$ESP_IMG" >/dev/null

# Sign systemd-boot EFI binary with the same key.
sbsign --key "$KEYS_DIR/db.key" --cert "$KEYS_DIR/db.crt" \
  --output "$WORK/sdboot-signed.efi" "$SDBOOT_EFI" >/dev/null

cat > "$WORK/loader.conf" <<'EOF'
timeout 0
console-mode auto
editor no
EOF

mmd -i "$ESP_IMG" ::/EFI ::/EFI/BOOT ::/EFI/Linux ::/loader
mcopy -i "$ESP_IMG" "$WORK/sdboot-signed.efi" "::/EFI/BOOT/${EFI_BOOT_NAME}"
mcopy -i "$ESP_IMG" "$WORK/loader.conf" ::/loader/loader.conf
mcopy -i "$ESP_IMG" "$UKI_PATH" "::/EFI/Linux/${UKI_NAME}"

# Write ESP and active slot partition into GPT raw disk.
dd if="$ESP_IMG" of="$DISK_IMG" bs=512 seek="$ESP_START" conv=notrunc status=none
if [ "$SLOT" = "A" ]; then
  dd if="$SLOT_IMG" of="$DISK_IMG" bs=512 seek="$SLOTA_START" conv=notrunc status=none
else
  dd if="$SLOT_IMG" of="$DISK_IMG" bs=512 seek="$SLOTB_START" conv=notrunc status=none
fi

echo "==> Built UEFI GPT disk image: $DISK_IMG (${DISK_SIZE_GIB} GiB sparse)"

if [ "$BUILD_VHDX" = "1" ]; then
  VHDX_IMG="$OUT_DIR/protos-${VERSION}-${ARCH}.vhdx"
  qemu-img convert -f raw -O vhdx "$DISK_IMG" "$VHDX_IMG"
  echo "==> Built Hyper-V Gen 2 VHDX: $VHDX_IMG"
fi
