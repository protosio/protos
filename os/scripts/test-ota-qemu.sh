#!/usr/bin/env bash
set -euo pipefail

# End-to-end Milestone 3 live 2-node P2P delta OTA verification on UEFI QEMU:
#   1. Builds OS v0.1.0 (Slot A) and OS v0.2.0 (Slot B) with genuinely distinct protosd binaries
#      (same Debian kernel, gVisor runsc, Wasmtime, protos-runner, and modules).
#   2. Generates an Ed25519 OS release signing key, signs & FastCDC/BLAKE3-indexes v0.2.0,
#      and launches Node 1 (real Noise-encrypted go-libp2p /protos/os-ota/0.0.1 seeder).
#   3. Boots Node 2 (UEFI QEMU VM on Slot A v0.1.0), which creates a persistent Btrfs volume,
#      rejects untrusted release signatures, diffs its live active PROTOS-OS-A partition via
#      SwarmFS FastCDC+BLAKE3, downloads ONLY missing chunks over libp2p (<20% of full slot),
#      stages Slot B + provisional UKI through protos-init (verifying dm-verity root hash),
#      reboots into Slot B v0.2.0, commits boot, reboots permanently on Slot B, and proves
#      all Btrfs persistent state survived intact.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OS_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
CORE_DIR="$(cd "$OS_DIR/../core" && pwd)"
ARCH="${ARCH:-arm64}"
OUT_DIR="${OUT_DIR:-$OS_DIR/out}"
KEYS_DIR="${KEYS_DIR:-$OS_DIR/.keys}"
TEST_DIR="$OUT_DIR/test-ota-${ARCH}"
SEED_PORT="${SEED_PORT:-19417}"

rm -rf "$TEST_DIR"
mkdir -p "$TEST_DIR/bin-v1" "$TEST_DIR/bin-v2" "$TEST_DIR/v1" "$TEST_DIR/v2" "$TEST_DIR/assets-v1" "$TEST_DIR/seeder-store" "$KEYS_DIR"

TEST_ABS="$(cd "$TEST_DIR" && pwd)"
KEYS_ABS="$(cd "$KEYS_DIR" && pwd)"

case "$ARCH" in
  arm64)
    QEMU_BIN="qemu-system-aarch64"
    EFI_CODE="/opt/homebrew/share/qemu/edk2-aarch64-code.fd"
    EFI_VARS_SRC="/opt/homebrew/share/qemu/edk2-arm-vars.fd"
    QEMU_MACHINE=(-machine virt,highmem=on)
    if [ "$(uname -s)" = "Darwin" ] && [ "$(uname -m)" = "arm64" ]; then
      QEMU_ACCEL=(-accel hvf -cpu host)
    else
      QEMU_ACCEL=(-cpu cortex-a72)
    fi
    ;;
  amd64)
    QEMU_BIN="qemu-system-x86_64"
    EFI_CODE="/opt/homebrew/share/qemu/edk2-x86_64-code.fd"
    EFI_VARS_SRC="/opt/homebrew/share/qemu/edk2-i386-vars.fd"
    QEMU_MACHINE=(-machine q35)
    QEMU_ACCEL=(-cpu max)
    ;;
  *)
    echo "Unsupported ARCH=$ARCH" >&2
    exit 1
    ;;
esac

echo "=== 1. Building protos-os-release (host) and v0.1.0 / v0.2.0 Linux binaries (${ARCH}) ==="
(
  cd "$CORE_DIR"
  go build -o "$TEST_ABS/protos-os-release" ./cmd/protos-os-release

  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -ldflags='-s -w' -o "$TEST_ABS/bin-v1/protos-stage1" ./cmd/protos-stage1
  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -ldflags='-s -w' -o "$TEST_ABS/bin-v1/protos-init" ./cmd/protos-init
  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -ldflags='-s -w' -o "$TEST_ABS/bin-v1/protos-runner" ./cmd/protos-runner
  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -ldflags='-s -w -X main.probeBuild=0.1.0' -o "$TEST_ABS/bin-v1/protosd" ./cmd/protos-m3-ota-probe

  cp "$TEST_ABS/bin-v1/protos-stage1" "$TEST_ABS/bin-v2/protos-stage1"
  cp "$TEST_ABS/bin-v1/protos-init"   "$TEST_ABS/bin-v2/protos-init"
  cp "$TEST_ABS/bin-v1/protos-runner" "$TEST_ABS/bin-v2/protos-runner"
  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -ldflags='-s -w -X main.probeBuild=0.2.0' -o "$TEST_ABS/bin-v2/protosd" ./cmd/protos-m3-ota-probe
)

echo "=== 2. Generating Ed25519 OS release signing key and building OS v0.2.0 (Slot B) ==="
"$TEST_ABS/protos-os-release" keygen \
  --priv "$TEST_ABS/release.priv" \
  --pub "$TEST_ABS/release.pub"

docker run --rm --platform "linux/${ARCH}" \
  -v "$TEST_ABS/bin-v2:/input:ro" \
  -v "$TEST_ABS/v2:/output" \
  -v "$KEYS_ABS:/keys" \
  -e "ARCH=${ARCH}" \
  -e "VERSION=0.2.0" \
  -e "SLOT=B" \
  -e "PROFILE=dev" \
  -e "BOOT_COMMIT_TIMEOUT=60s" \
  -e "BUILD_DISK=0" \
  "protos-os-builder:${ARCH}"

echo "=== 3. Starting Node 1 libp2p P2P delta seeder for OS v0.2.0 ==="
SEEDER_LOG="$TEST_ABS/seeder.log"
SEEDER_INFO="$TEST_ABS/seeder-info.json"
"$TEST_ABS/protos-os-release" seed \
  --meta "$TEST_ABS/v2/protos-0.2.0-${ARCH}-slot-B.meta.json" \
  --priv "$TEST_ABS/release.priv" \
  --store "$TEST_ABS/seeder-store" \
  --port "$SEED_PORT" \
  --info-out "$SEEDER_INFO" >"$SEEDER_LOG" 2>&1 &
SEEDER_PID=$!
QEMU_PID=""
cleanup() {
  [ -n "$QEMU_PID" ] && kill "$QEMU_PID" 2>/dev/null || true
  [ -n "$QEMU_PID" ] && wait "$QEMU_PID" 2>/dev/null || true
  kill "$SEEDER_PID" 2>/dev/null || true
  wait "$SEEDER_PID" 2>/dev/null || true
}
trap cleanup EXIT

for _ in $(seq 1 30); do
  if [ -f "$SEEDER_INFO" ]; then
    break
  fi
  sleep 0.5
done
if [ ! -f "$SEEDER_INFO" ]; then
  echo "Seeder failed to start:" >&2
  cat "$SEEDER_LOG" >&2
  exit 1
fi
cat "$SEEDER_LOG"

SEEDER_PEER_ID="$(jq -r '.peer_id' "$SEEDER_INFO")"
RELEASE_PUB_KEY="$(jq -r '.release_pub_key' "$SEEDER_INFO")"

# Provide Node 2 only Node 1's QEMU NAT multiaddr + trusted Ed25519 public key.
jq -n \
  --arg addr "/ip4/10.0.2.2/tcp/${SEED_PORT}/p2p/${SEEDER_PEER_ID}" \
  --arg pub "$RELEASE_PUB_KEY" \
  --arg ver "0.2.0" \
  '{seeder_multiaddr: $addr, release_pub_key: $pub, target_version: $ver}' \
  > "$TEST_ABS/assets-v1/ota-target.json"

echo "=== 4. Building OS v0.1.0 (Slot A) UEFI GPT disk image for Node 2 ==="
docker run --rm --platform "linux/${ARCH}" \
  -v "$TEST_ABS/bin-v1:/input:ro" \
  -v "$TEST_ABS/assets-v1:/test-assets:ro" \
  -v "$TEST_ABS/v1:/output" \
  -v "$KEYS_ABS:/keys" \
  -e "ARCH=${ARCH}" \
  -e "VERSION=0.1.0" \
  -e "SLOT=A" \
  -e "PROFILE=dev" \
  -e "BOOT_COMMIT_TIMEOUT=60s" \
  -e "DISK_SIZE_GIB=3" \
  -e "TEST_ASSETS_DIR=/test-assets" \
  "protos-os-builder:${ARCH}"

DISK="$TEST_ABS/v1/protos-0.1.0-${ARCH}.raw"
VARS="$TEST_ABS/efi-vars.fd"
LOG="$TEST_ABS/node2-ota.log"
if [ -f "$EFI_VARS_SRC" ]; then
  cp "$EFI_VARS_SRC" "$VARS"
else
  truncate -s 64M "$VARS"
fi
touch "$LOG"

echo "=== 5. Booting Node 2 on UEFI QEMU (Slot A v0.1.0 -> P2P Delta OTA -> Slot B v0.2.0) ==="
"$QEMU_BIN" \
  "${QEMU_MACHINE[@]}" \
  "${QEMU_ACCEL[@]}" \
  -m 2048 \
  -smp 2 \
  -device virtio-rng-pci \
  -netdev user,id=net0 \
  -device virtio-net-pci,netdev=net0 \
  -nographic \
  -serial "file:${LOG}" \
  -monitor none \
  -drive "if=pflash,format=raw,readonly=on,file=${EFI_CODE}" \
  -drive "if=pflash,format=raw,file=${VARS}" \
  -drive "if=virtio,format=raw,file=${DISK}" >/dev/null 2>&1 &
QEMU_PID=$!

TIMEOUT_SEC=240
ELAPSED=0
while [ "$ELAPSED" -lt "$TIMEOUT_SEC" ]; do
  if grep -q "PROTOS_M3_OTA_ALL_PASS" "$LOG" 2>/dev/null; then
    break
  fi
  if grep -q "PROTOS_M3_OTA_FAIL" "$LOG" 2>/dev/null; then
    echo "MILESTONE 3 P2P OTA PROBE FAILED!" >&2
    tail -n 120 "$LOG" >&2
    exit 1
  fi
  if ! kill -0 "$QEMU_PID" 2>/dev/null; then
    break
  fi
  sleep 1
  ELAPSED=$((ELAPSED + 1))
done

kill "$QEMU_PID" 2>/dev/null || true
wait "$QEMU_PID" 2>/dev/null || true
QEMU_PID=""
kill "$SEEDER_PID" 2>/dev/null || true
wait "$SEEDER_PID" 2>/dev/null || true

if ! grep -q "PROTOS_M3_OTA_ALL_PASS" "$LOG" 2>/dev/null; then
  echo "TIMEOUT/FAILURE waiting for PROTOS_M3_OTA_ALL_PASS" >&2
  tail -n 120 "$LOG" >&2
  exit 1
fi

echo ""
echo "=== Node 1 Seeder Telemetry ==="
cat "$SEEDER_LOG"
echo ""
echo "=== Node 2 Live UEFI P2P Delta OTA Output ==="
grep -E "\[m3-ota-probe\]|PROTOS_M3_" "$LOG"
echo ""
echo "=== ALL MILESTONE 3 LIVE 2-NODE P2P DELTA OTA TESTS PASSED (${ARCH}) ==="
