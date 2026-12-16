# syntax=docker/dockerfile:1
ARG TARGETARCH
FROM debian:trixie-slim

ARG TARGETARCH
ARG WASMTIME_VERSION=v48.0.11
ENV DEBIAN_FRONTEND=noninteractive

# Install ONLY build-time tools + Debian Stable kernel + standalone systemd-boot-efi binary.
# systemd is NOT installed into the target Protos OS image; only the ~100KB EFI binary and stub are extracted.
RUN apt-get update && apt-get install -y --no-install-recommends \
    "linux-image-${TARGETARCH}" \
    systemd-boot-efi \
    systemd-ukify \
    python3-pefile \
    erofs-utils \
    cryptsetup-bin \
    btrfs-progs \
    patchelf \
    dosfstools \
    mtools \
    fdisk \
    sbsigntool \
    openssl \
    cpio \
    zstd \
    xz-utils \
    kmod \
    ca-certificates \
    curl \
    jq \
    qemu-utils \
    && rm -rf /var/lib/apt/lists/*

# Fetch and verify official gVisor (runsc) and Wasmtime (WASI 0.2) runtimes for TARGETARCH.
RUN set -euo pipefail; \
    case "${TARGETARCH}" in \
      arm64) UNAME_ARCH="aarch64" ;; \
      amd64) UNAME_ARCH="x86_64" ;; \
      *) echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    mkdir -p /tmp/rt && cd /tmp/rt; \
    GVISOR_URL="https://storage.googleapis.com/gvisor/releases/release/latest/${UNAME_ARCH}"; \
    curl -fsSL -o gvisor.tar.zstd "${GVISOR_URL}/gvisor.tar.zstd"; \
    curl -fsSL -o gvisor.tar.zstd.sha512 "${GVISOR_URL}/gvisor.tar.zstd.sha512"; \
    sha512sum -c gvisor.tar.zstd.sha512; \
    tar --zstd -xf gvisor.tar.zstd -C /tmp/rt; \
    install -m 0755 /tmp/rt/runsc /usr/local/bin/runsc; \
    mkdir -p /usr/local/bin/gvisor-bin; \
    for sc in gvisor_sentry runsc-netgofer runsc-fd-parking gvisor-sentry-prewarmer gvisor-proc-umounter; do \
      if [ -f "/tmp/rt/gvisor-bin/${sc}" ]; then \
        install -m 0755 "/tmp/rt/gvisor-bin/${sc}" "/usr/local/bin/gvisor-bin/${sc}"; \
      fi; \
    done; \
    WASMTIME_BASE="wasmtime-${WASMTIME_VERSION}-${UNAME_ARCH}-linux"; \
    curl -fsSL -o wasmtime.tar.xz "https://github.com/bytecodealliance/wasmtime/releases/download/${WASMTIME_VERSION}/${WASMTIME_BASE}.tar.xz"; \
    tar -xJf wasmtime.tar.xz -C /tmp/rt; \
    install -m 0755 "/tmp/rt/${WASMTIME_BASE}/wasmtime" /usr/local/bin/wasmtime; \
    rm -rf /tmp/rt; \
    /usr/local/bin/runsc --version; \
    /usr/local/bin/wasmtime --version

WORKDIR /work
COPY scripts/build-os.sh /usr/local/bin/build-os.sh
RUN chmod +x /usr/local/bin/build-os.sh

ENTRYPOINT ["/usr/local/bin/build-os.sh"]
