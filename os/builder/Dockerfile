# syntax=docker/dockerfile:1
ARG TARGETARCH
FROM debian:trixie-slim

ARG TARGETARCH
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
    jq \
    qemu-utils \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /work
COPY scripts/build-os.sh /usr/local/bin/build-os.sh
RUN chmod +x /usr/local/bin/build-os.sh

ENTRYPOINT ["/usr/local/bin/build-os.sh"]
