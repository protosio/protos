package protosos

image: #OSImageContract & {
	arch: "arm64"
	boot: {
		firmware:       "uefi"
		bootloader:     "systemd-boot-efi"
		bootEntryMode:  "uki-boot-counting"
		efiBootBinary:  "BOOTAA64.EFI"
		efiStubBinary:  "linuxaa64.efi.stub"
		defaultConsole: "console=ttyAMA0,115200n8 console=hvc0"
	}
	kernel: {
		source:        "debian-stable"
		debianPackage: "linux-image-arm64"
		ksppCmdline:   #commonKSPPCmdline
	}
	partitions: #commonPartitions
	rootfs:     #commonRootfs
}
