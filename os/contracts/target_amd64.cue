package protosos

image: #OSImageContract & {
	arch: "amd64"
	boot: {
		firmware:       "uefi"
		bootloader:     "systemd-boot-efi"
		bootEntryMode:  "uki-boot-counting"
		efiBootBinary:  "BOOTX64.EFI"
		efiStubBinary:  "linuxx64.efi.stub"
		defaultConsole: "console=ttyS0,115200n8 console=tty0"
	}
	kernel: {
		source:        "debian-stable"
		debianPackage: "linux-image-amd64"
		ksppCmdline:   #commonKSPPCmdline
	}
	partitions: #commonPartitions
	rootfs:     #commonRootfs
}
