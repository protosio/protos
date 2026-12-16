#!/usr/bin/env bash
set -euo pipefail

# End-to-end Milestone 2 UEFI QEMU verification harness:
#   1. Builds a real static OCI layout archive (protos-m2-oci-app) and a real WASI 0.2 HTTP component (m2-wasm-app.wasm)
#   2. Packages a UEFI Protos OS image with dm-verity EROFS + runsc (gVisor) + wasmtime + protos-runner + protos-m2-probe
#   3. Boots live under QEMU UEFI (AAVMF/OVMF) and verifies:
#      - Real Btrfs CoW rootfs snapshots & persistent /data volumes
#      - Two gVisor containers (app-a, app-b) + one Wasmtime WASI 0.2 component (app-wasm) + unauthorized container (app-c)
#      - Encrypted WireGuard IPv6 (02xx::) end-to-end traffic (app-a <-> app-b, app-a <-> app-wasm) with non-zero WG byte counters
#      - Strict isolation (app-c, 169.254.169.254, 10.0.2.2 blocked; zero wg0/private key/host paths inside sandboxes)
#      - Crash survival across kill -9 of orchestrator (identical surviving RunnerPID + ChildPID + live WG connections)

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OS_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
CORE_DIR="$(cd "$OS_DIR/../core" && pwd)"
ARCH="${ARCH:-arm64}"
OUT_DIR="${OUT_DIR:-$OS_DIR/out}"
KEYS_DIR="${KEYS_DIR:-$OS_DIR/.keys}"
TEST_DIR="$OUT_DIR/test-runtime-${ARCH}"
ASSETS_DIR="$TEST_DIR/assets"

mkdir -p "$TEST_DIR" "$ASSETS_DIR" "$KEYS_DIR"
BIN_ABS="$(cd "$OUT_DIR/bin-m2-${ARCH}" && pwd)"
TEST_ABS="$(cd "$TEST_DIR" && pwd)"
ASSETS_ABS="$(cd "$ASSETS_DIR" && pwd)"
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

echo "=== 1. Building static OCI test app (protos-m2-oci-app) for linux/${ARCH} ==="
(
  cd "$CORE_DIR"
  CGO_ENABLED=0 GOOS=linux GOARCH="$ARCH" go build -ldflags='-s -w' -o "$ASSETS_ABS/m2-oci-app-bin" ./cmd/protos-m2-oci-app
)

# Pack m2-oci-app-bin into a spec-compliant OCI image layout tarball (m2-oci-app.tar.gz).
python3 - "$ASSETS_ABS/m2-oci-app-bin" "$ASSETS_ABS/m2-oci-app.tar.gz" "$ARCH" <<'PY'
import gzip, hashlib, io, json, os, sys, tarfile

bin_path, out_path, arch = sys.argv[1], sys.argv[2], sys.argv[3]
with open(bin_path, "rb") as f:
    bin_bytes = f.read()

# Build uncompressed tar layer containing /app and /data directory.
layer_buf = io.BytesIO()
with tarfile.open(fileobj=layer_buf, mode="w") as tf:
    for d in ("data", "tmp"):
        di = tarfile.TarInfo(name=d)
        di.type = tarfile.DIRTYPE
        di.mode = 0o755
        tf.addfile(di)
    ti = tarfile.TarInfo(name="app")
    ti.size = len(bin_bytes)
    ti.mode = 0o755
    tf.addfile(ti, io.BytesIO(bin_bytes))
layer_raw = layer_buf.getvalue()
diff_id = "sha256:" + hashlib.sha256(layer_raw).hexdigest()

layer_gz = gzip.compress(layer_raw, mtime=0)
layer_digest = hashlib.sha256(layer_gz).hexdigest()

cfg = {
    "architecture": arch,
    "os": "linux",
    "config": {
        "Entrypoint": ["/app"],
        "Env": ["LISTEN_PORT=8080"],
        "WorkingDir": "/",
    },
    "rootfs": {
        "type": "layers",
        "diff_ids": [diff_id],
    },
}
cfg_bytes = json.dumps(cfg, separators=(",", ":")).encode()
cfg_digest = hashlib.sha256(cfg_bytes).hexdigest()

manifest = {
    "schemaVersion": 2,
    "mediaType": "application/vnd.oci.image.manifest.v1+json",
    "config": {
        "mediaType": "application/vnd.oci.image.config.v1+json",
        "digest": f"sha256:{cfg_digest}",
        "size": len(cfg_bytes),
    },
    "layers": [{
        "mediaType": "application/vnd.oci.image.layer.v1.tar+gzip",
        "digest": f"sha256:{layer_digest}",
        "size": len(layer_gz),
    }],
}
mf_bytes = json.dumps(manifest, separators=(",", ":")).encode()
mf_digest = hashlib.sha256(mf_bytes).hexdigest()

index = {
    "schemaVersion": 2,
    "manifests": [{
        "mediaType": "application/vnd.oci.image.manifest.v1+json",
        "digest": f"sha256:{mf_digest}",
        "size": len(mf_bytes),
        "platform": {"architecture": arch, "os": "linux"},
        "annotations": {"org.opencontainers.image.ref.name": "protos.local/m2-oci-app:v1"},
    }],
}
index_bytes = json.dumps(index, separators=(",", ":")).encode()
layout_bytes = b'{"imageLayoutVersion":"1.0.0"}'

with tarfile.open(out_path, mode="w:gz") as out_tf:
    def add_bytes(name, data):
        ti = tarfile.TarInfo(name=name)
        ti.size = len(data)
        ti.mode = 0o644
        out_tf.addfile(ti, io.BytesIO(data))
    add_bytes("oci-layout", layout_bytes)
    add_bytes("index.json", index_bytes)
    add_bytes(f"blobs/sha256/{mf_digest}", mf_bytes)
    add_bytes(f"blobs/sha256/{cfg_digest}", cfg_bytes)
    add_bytes(f"blobs/sha256/{layer_digest}", layer_gz)
print(f"    packed OCI archive: {out_path} ({os.path.getsize(out_path)} bytes)")
PY
rm -f "$ASSETS_ABS/m2-oci-app-bin"

echo "=== 2. Building real WASI 0.2 HTTP component (m2-wasm-app.wasm) via Rust wasm32-wasip2 ==="
WASM_SRC_ABS="$(cd "$OS_DIR/test-workloads/m2-wasm-app" && pwd)"
WASM_CACHE_DIR="$OUT_DIR/cargo-cache"
mkdir -p "$WASM_CACHE_DIR"
WASM_CACHE_ABS="$(cd "$WASM_CACHE_DIR" && pwd)"

if [ ! -f "$ASSETS_ABS/m2-wasm-app.wasm" ] || [ "$WASM_SRC_ABS/src/lib.rs" -nt "$ASSETS_ABS/m2-wasm-app.wasm" ] || [ "$WASM_SRC_ABS/Cargo.toml" -nt "$ASSETS_ABS/m2-wasm-app.wasm" ]; then
  docker run --rm \
    -v "$WASM_SRC_ABS:/src:ro" \
    -v "$WASM_CACHE_ABS:/cargo-cache" \
    -v "$ASSETS_ABS:/out" \
    -e CARGO_HOME=/cargo-cache/cargo \
    -e CARGO_TARGET_DIR=/cargo-cache/target \
    rust:slim bash -euo pipefail -c '
      rustup target add wasm32-wasip2 >/dev/null
      mkdir -p /tmp/build && cp -r /src/. /tmp/build/
      cd /tmp/build
      cargo build --target wasm32-wasip2 --release
      cp /cargo-cache/target/wasm32-wasip2/release/m2_wasm_app.wasm /out/m2-wasm-app.wasm
    '
fi
echo "    built WASI 0.2 component: $ASSETS_ABS/m2-wasm-app.wasm ($(wc -c < "$ASSETS_ABS/m2-wasm-app.wasm") bytes)"

echo "=== 3. Building Milestone 2 UEFI Protos OS image (${ARCH}) ==="
docker run --rm --platform "linux/${ARCH}" \
  -v "$BIN_ABS:/input:ro" \
  -v "$ASSETS_ABS:/test-assets:ro" \
  -v "$TEST_ABS:/output" \
  -v "$KEYS_ABS:/keys" \
  -e "ARCH=${ARCH}" \
  -e "VERSION=0.2.0-m2" \
  -e "SLOT=A" \
  -e "PROFILE=dev" \
  -e "BOOT_COMMIT_TIMEOUT=60s" \
  -e "DISK_SIZE_GIB=3" \
  -e "TEST_ASSETS_DIR=/test-assets" \
  "protos-os-builder:${ARCH}"

DISK="$TEST_ABS/protos-0.2.0-m2-${ARCH}.raw"
VARS="$TEST_ABS/efi-vars.fd"
LOG="$TEST_ABS/m2-runtime.log"
if [ -f "$EFI_VARS_SRC" ]; then
  cp "$EFI_VARS_SRC" "$VARS"
else
  truncate -s 64M "$VARS"
fi
rm -f "$LOG"
touch "$LOG"

echo "=== 4. Booting live UEFI QEMU VM and running Milestone 2 verification ==="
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
trap 'kill "$QEMU_PID" 2>/dev/null || true; wait "$QEMU_PID" 2>/dev/null || true' EXIT

TIMEOUT_SEC=180
ELAPSED=0
while [ "$ELAPSED" -lt "$TIMEOUT_SEC" ]; do
  if grep -q "PROTOS_M2_ALL_PASS" "$LOG" 2>/dev/null; then
    break
  fi
  if grep -q "PROTOS_M2_FAIL" "$LOG" 2>/dev/null; then
    echo "MILESTONE 2 PROBE FAILED!" >&2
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

if ! grep -q "PROTOS_M2_ALL_PASS" "$LOG" 2>/dev/null; then
  echo "TIMEOUT/FAILURE waiting for PROTOS_M2_ALL_PASS" >&2
  tail -n 120 "$LOG" >&2
  exit 1
fi

echo ""
echo "=== Milestone 2 Live Verification Output ==="
grep -E "\[m2-probe\]|PROTOS_M2_" "$LOG"
echo ""
echo "=== ALL MILESTONE 2 LIVE UEFI RUNTIME & WIREGUARD TESTS PASSED (${ARCH}) ==="
