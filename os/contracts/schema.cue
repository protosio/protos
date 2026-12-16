package protosos

// #OSImageContract defines the canonical UEFI-only Protos Linux Server image layout.
#OSImageContract: {
	arch: "arm64" | "amd64"
	boot: {
		firmware:       "uefi"
		bootloader:     "systemd-boot-efi"
		bootEntryMode:  "uki-boot-counting"
		efiBootBinary:  string
		efiStubBinary:  string
		defaultConsole: string
	}
	kernel: {
		source:        "debian-stable"
		debianPackage: string
		ksppCmdline: [...string]
	}
	partitions: {
		espSizeMiB:      int & >=128
		slotSizeMiB:     int & >=256
		defaultDiskGiB:  int & >=2
		espLabel:        "PROTOS-ESP"
		slotALabel:      "PROTOS-OS-A"
		slotBLabel:      "PROTOS-OS-B"
		stateLabel:      "PROTOSDATA"
		stateFilesystem: "btrfs"
	}
	rootfs: {
		filesystem:      "erofs"
		verityAlgorithm: "sha256"
		verityMode:      "panic_on_corruption" | "restart_on_corruption"
		dataBlockSize:   4096
		hashBlockSize:   4096
	}
}

#commonKSPPCmdline: [
	"panic=1",
	"lockdown=integrity",
	"init_on_alloc=1",
	"init_on_free=1",
	"slab_nomerge",
	"page_alloc.shuffle=1",
	"randomize_kstack_offset=on",
	"vsyscall=none",
	"debugfs=off",
	"quiet",
]

#commonPartitions: {
	espSizeMiB:      256
	slotSizeMiB:     512
	defaultDiskGiB:  4
	espLabel:        "PROTOS-ESP"
	slotALabel:      "PROTOS-OS-A"
	slotBLabel:      "PROTOS-OS-B"
	stateLabel:      "PROTOSDATA"
	stateFilesystem: "btrfs"
}

#commonRootfs: {
	filesystem:      "erofs"
	verityAlgorithm: "sha256"
	verityMode:      "panic_on_corruption"
	dataBlockSize:   4096
	hashBlockSize:   4096
}
