#!/usr/bin/env bash
set -euo pipefail

# End-to-end Milestone 1 UEFI verification harness on QEMU (AAVMF/OVMF):
#   1. Cold boot Slot A (0.1.0) -> dm-verity EROFS read-only check + first-boot Btrfs /state format
#   2. Tamper test (0.2.0 on Slot B with 1 flipped byte in EROFS superblock) -> dm-verity panic -> 3-try UEFI rollback to Slot A
#   3. Bad-protosd crash test (0.3.0 on Slot B exits 1 without CommitBoot) -> timeout reboot x3 -> UEFI rollback to Slot A
#   4. Happy-path A/B upgrade (0.4.0 on Slot B) -> provisional boot -> CommitBoot -> reboot -> permanent Slot B with /state preserved

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OS_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
ARCH="${ARCH:-arm64}"
OUT_DIR="${OUT_DIR:-$OS_DIR/out}"
KEYS_DIR="${KEYS_DIR:-$OS_DIR/.keys}"
TEST_DIR="$OUT_DIR/test-ab-${ARCH}"

mkdir -p "$TEST_DIR" "$KEYS_DIR"
BIN_ABS="$(cd "$OUT_DIR/bin-probe-${ARCH}" && pwd)"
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

if [ ! -f "$EFI_CODE" ]; then
  echo "Missing QEMU UEFI firmware: $EFI_CODE" >&2
  exit 1
fi

build_artifact() {
  local version="$1"
  local slot="$2"
  local build_disk="$3"
  local probe_mode="$4"
  local commit_timeout="$5"
  local sub_dir="$TEST_ABS/$version"
  mkdir -p "$sub_dir"
  docker run --rm --platform "linux/${ARCH}" \
    -v "$BIN_ABS:/input:ro" \
    -v "$sub_dir:/output" \
    -v "$KEYS_ABS:/keys" \
    -e "ARCH=${ARCH}" \
    -e "VERSION=${version}" \
    -e "SLOT=${slot}" \
    -e "PROFILE=dev" \
    -e "PROBE_MODE=${probe_mode}" \
    -e "BOOT_COMMIT_TIMEOUT=${commit_timeout}" \
    -e "DISK_SIZE_GIB=3" \
    -e "BUILD_DISK=${build_disk}" \
    "protos-os-builder:${ARCH}"
}

make_update_disk() {
  local version="$1"
  local plan_id="$2"
  local tamper_offset="$3"
  local reboot_after_commit="$4"
  local out_img="$5"
  local sub_dir="$TEST_ABS/$version"
  local meta="$sub_dir/protos-${version}-${ARCH}-slot-B.meta.json"

  local slot_img uki_name root_hash salt data_blocks
  slot_img="$(jq -r '.slot_image' "$meta")"
  uki_name="$(jq -r '.uki_name' "$meta")"
  root_hash="$(jq -r '.verity_root_hash' "$meta")"
  salt="$(jq -r '.verity_salt' "$meta")"
  data_blocks="$(jq -r '.verity_data_blocks' "$meta")"

  jq -n \
    --arg plan_id "$plan_id" \
    --arg version "$version" \
    --arg slot_img "$slot_img" \
    --arg uki_name "$uki_name" \
    --arg root_hash "$root_hash" \
    --arg salt "$salt" \
    --argjson data_blocks "$data_blocks" \
    --argjson tamper_offset "$tamper_offset" \
    --argjson reboot_after_commit "$reboot_after_commit" \
    '{
      plan_id: $plan_id,
      version: $version,
      target_slot: "B",
      slot_image_path: $slot_img,
      uki_path: $uki_name,
      verity_root_hash: $root_hash,
      verity_data_blocks: $data_blocks,
      verity_data_block_size: 4096,
      verity_hash_block_size: 4096,
      verity_salt: $salt,
      boot_tries: 3,
      tamper_slot_offset: $tamper_offset,
      reboot_after_commit: $reboot_after_commit
    }' > "$sub_dir/stage-plan.json"

  docker run --rm --platform "linux/${ARCH}" \
    --entrypoint bash \
    -v "$sub_dir:/src:ro" \
    -v "$TEST_ABS:/out" \
    "protos-os-builder:${ARCH}" -euo pipefail -c "
      rm -f /out/$(basename "$out_img")
      truncate -s 160M /out/$(basename "$out_img")
      mkfs.vfat -F 32 -n PROTOSUPD /out/$(basename "$out_img") >/dev/null
      mcopy -i /out/$(basename "$out_img") /src/stage-plan.json ::/stage-plan.json
      mcopy -i /out/$(basename "$out_img") /src/${slot_img} ::/${slot_img}
      mcopy -i /out/$(basename "$out_img") /src/${uki_name} ::/${uki_name}
    "
}

run_vm_with_reboots() {
  local disk_img="$1"
  local vars_img="$2"
  local extra_disk="$3"
  local log_file="$4"
  local wait_pattern="$5"
  local timeout_sec="$6"

  rm -f "$log_file"
  touch "$log_file"

  local drives=(
    -drive "if=pflash,format=raw,readonly=on,file=${EFI_CODE}"
    -drive "if=pflash,format=raw,file=${vars_img}"
    -drive "if=virtio,format=raw,file=${disk_img}"
  )
  if [ -n "$extra_disk" ]; then
    drives+=(-drive "if=virtio,format=raw,readonly=on,file=${extra_disk}")
  fi

  "$QEMU_BIN" \
    "${QEMU_MACHINE[@]}" \
    "${QEMU_ACCEL[@]}" \
    -m 1024 \
    -smp 2 \
    -device virtio-rng-pci \
    -nographic \
    -serial "file:${log_file}" \
    -monitor none \
    "${drives[@]}" >/dev/null 2>&1 &
  local pid=$!

  local elapsed=0
  while [ "$elapsed" -lt "$timeout_sec" ]; do
    if grep -qE "$wait_pattern" "$log_file" 2>/dev/null; then
      kill "$pid" 2>/dev/null || true
      wait "$pid" 2>/dev/null || true
      return 0
    fi
    if ! kill -0 "$pid" 2>/dev/null; then
      break
    fi
    sleep 1
    elapsed=$((elapsed + 1))
  done

  kill "$pid" 2>/dev/null || true
  wait "$pid" 2>/dev/null || true
  if grep -qE "$wait_pattern" "$log_file" 2>/dev/null; then
    return 0
  fi
  echo "TIMEOUT/FAIL waiting for pattern: $wait_pattern" >&2
  echo "--- Last 100 lines of $log_file ---" >&2
  tail -n 100 "$log_file" >&2
  return 1
}

echo "=== Building Milestone 1 A/B test artifacts (${ARCH}) ==="
build_artifact "0.1.0" "A" "1" "healthy" "15s"
build_artifact "0.2.0" "B" "0" "healthy" "15s"
build_artifact "0.3.0" "B" "0" "crash"   "8s"
build_artifact "0.4.0" "B" "0" "healthy" "15s"

DISK="$TEST_ABS/live-disk.raw"
VARS="$TEST_ABS/efi-vars.fd"
cp "$TEST_ABS/0.1.0/protos-0.1.0-${ARCH}.raw" "$DISK"
if [ -f "$EFI_VARS_SRC" ]; then
  cp "$EFI_VARS_SRC" "$VARS"
else
  truncate -s 64M "$VARS"
fi

echo ""
echo "=== TEST 1: Cold boot Slot A (0.1.0) — dm-verity read-only EROFS + Btrfs /state ==="
run_vm_with_reboots "$DISK" "$VARS" "" "$TEST_ABS/test1-coldboot.log" \
  "PROTOS_OS_READY slot=A version=0.1.0 committed=true" 60
grep "PROTOS_OS_READY" "$TEST_ABS/test1-coldboot.log"
echo "PASS: Test 1"

echo ""
echo "=== TEST 2: dm-verity Tamper Rollback (0.2.0 Slot B byte flipped at offset 1024 -> auto-rollback to Slot A) ==="
make_update_disk "0.2.0" "plan-tamper-0.2.0" 1024 false "$TEST_ABS/upd-tamper.img"
run_vm_with_reboots "$DISK" "$VARS" "$TEST_ABS/upd-tamper.img" "$TEST_ABS/test2-tamper.log" \
  "PROTOS_OS_READY slot=A version=0.1.0 committed=true.*boot_history_lines=3" 120
grep -E "PROTOS_STAGE_OK|PROTOS_TAMPER_INJECTED|PROTOS_OS_READY|verity|corrupted" "$TEST_ABS/test2-tamper.log" | tail -n 15
echo "PASS: Test 2"

echo ""
echo "=== TEST 3: Crashing protosd Rollback (0.3.0 Slot B exits 1 -> 3 tries timeout -> auto-rollback to Slot A) ==="
make_update_disk "0.3.0" "plan-crash-0.3.0" 0 false "$TEST_ABS/upd-crash.img"
run_vm_with_reboots "$DISK" "$VARS" "$TEST_ABS/upd-crash.img" "$TEST_ABS/test3-crash.log" \
  "PROTOS_OS_READY slot=A version=0.1.0 committed=true.*boot_history_lines=5" 150
grep -E "PROTOS_STAGE_OK|PROTOS_PROBE_CRASH|BOOT COMMIT TIMEOUT|PROTOS_OS_READY" "$TEST_ABS/test3-crash.log" | tail -n 15
echo "PASS: Test 3"

echo ""
echo "=== TEST 4: Happy-Path A/B Upgrade + CommitBoot + Persistence across Reboot (0.4.0 Slot B) ==="
make_update_disk "0.4.0" "plan-good-0.4.0" 0 true "$TEST_ABS/upd-good.img"
run_vm_with_reboots "$DISK" "$VARS" "$TEST_ABS/upd-good.img" "$TEST_ABS/test4-upgrade.log" \
  "PROTOS_OS_READY slot=B version=0.4.0 committed=true.*boot_history_lines=8" 120
grep -E "PROTOS_STAGE_OK|PROTOS_OS_COMMITTED|PROTOS_REBOOT_AFTER_COMMIT|PROTOS_OS_READY" "$TEST_ABS/test4-upgrade.log"
echo "PASS: Test 4"

echo ""
echo "=== ALL MILESTONE 1 UEFI + dm-verity + A/B ROLLBACK TESTS PASSED (${ARCH}) ==="
