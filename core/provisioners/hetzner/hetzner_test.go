package hetzner

import (
	"os"
	"strings"
	"testing"

	"github.com/hetznercloud/hcloud-go/v2/hcloud"
	"github.com/protosio/protos/internal/hostinit"
)

func TestHetznerInitUserDataIsTypedJSON(t *testing.T) {
	raw, err := hetznerInitUserData("  test-origin-pub-key  ")
	if err != nil {
		t.Fatalf("hetznerInitUserData: %v", err)
	}
	if strings.HasPrefix(strings.TrimSpace(raw), "#!") {
		t.Fatalf("hetzner userdata must not be a shell script: %q", raw)
	}
	meta, err := hostinit.ParseTypedUserData([]byte(raw))
	if err != nil {
		t.Fatalf("hostinit.ParseTypedUserData: %v", err)
	}
	if meta.InitOriginPublicKey != "test-origin-pub-key" {
		t.Fatalf("parsed InitOriginPublicKey = %q, want test-origin-pub-key", meta.InitOriginPublicKey)
	}
}

func TestSelectHetznerUploadServerTypeRequiresTargetDisk(t *testing.T) {
	_, err := selectHetznerUploadServerType([]*hcloud.ServerType{
		hetznerServerType("cx82", 80, hcloud.ArchitectureX86, "hil", true, "3.00", 8),
	}, "hil")
	if err == nil {
		t.Fatal("expected an error when only oversized upload helpers are available")
	}
	if !strings.Contains(err.Error(), "oversized snapshot") {
		t.Fatalf("error = %q, want oversized snapshot context", err.Error())
	}
}

func TestSelectHetznerUploadServerTypePrefersSmallestTargetDiskBeforePrice(t *testing.T) {
	selected, err := selectHetznerUploadServerType([]*hcloud.ServerType{
		hetznerServerType("cx82", 80, hcloud.ArchitectureX86, "hil", true, "1.00", 2),
		hetznerServerType("cpx11-expensive", 40, hcloud.ArchitectureX86, "hil", true, "9.00", 4),
		hetznerServerType("cpx11-cheap", 40, hcloud.ArchitectureX86, "hil", true, "2.00", 8),
		hetznerServerType("arm-40", 40, hcloud.ArchitectureARM, "hil", true, "0.50", 2),
		hetznerServerType("unavailable-40", 40, hcloud.ArchitectureX86, "hil", false, "0.25", 2),
	}, "hil")
	if err != nil {
		t.Fatalf("selectHetznerUploadServerType() error = %v", err)
	}
	if selected.Name != "cpx11-cheap" {
		t.Fatalf("selected %q, want cpx11-cheap", selected.Name)
	}
}

func TestSelectHetznerUploadServerTypeForARM(t *testing.T) {
	selected, err := selectHetznerUploadServerTypeForArch([]*hcloud.ServerType{
		hetznerServerType("cpx11", 40, hcloud.ArchitectureX86, "fsn1", true, "3.85", 2),
		hetznerServerType("cax21", 80, hcloud.ArchitectureARM, "fsn1", true, "6.49", 8),
		hetznerServerType("cax11", 40, hcloud.ArchitectureARM, "fsn1", true, "3.79", 4),
	}, "fsn1", hcloud.ArchitectureARM)
	if err != nil {
		t.Fatalf("selectHetznerUploadServerTypeForArch(ARM): %v", err)
	}
	if selected.Name != "cax11" {
		t.Fatalf("selected %q, want cax11", selected.Name)
	}
}

func TestDetectHetznerImageArchitectureFromUEFIMarkers(t *testing.T) {
	dir := t.TempDir()
	armRaw := dir + "/disk-a.raw"
	amdRaw := dir + "/disk-b.raw"
	if err := os.WriteFile(armRaw, []byte("...FAT32...BOOTAA64EFI..."), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(amdRaw, []byte("...FAT32...BOOTX64 EFI..."), 0644); err != nil {
		t.Fatal(err)
	}
	if got := detectHetznerImageArchitecture(armRaw, "generic"); got != hcloud.ArchitectureARM {
		t.Fatalf("armRaw arch = %q, want arm", got)
	}
	if got := detectHetznerImageArchitecture(amdRaw, "generic"); got != hcloud.ArchitectureX86 {
		t.Fatalf("amdRaw arch = %q, want x86", got)
	}
	if got := detectHetznerImageArchitecture("", "protos-0.1.0-arm64"); got != hcloud.ArchitectureARM {
		t.Fatalf("hint arm64 arch = %q, want arm", got)
	}
}

func hetznerServerType(name string, disk int, arch hcloud.Architecture, location string, available bool, monthly string, memory float32) *hcloud.ServerType {
	loc := &hcloud.Location{Name: location}
	return &hcloud.ServerType{
		Name:         name,
		Disk:         disk,
		Memory:       memory,
		Architecture: arch,
		Locations: []hcloud.ServerTypeLocation{
			{Location: loc, Available: available},
		},
		Pricings: []hcloud.ServerTypeLocationPricing{
			{Location: loc, Monthly: hcloud.Price{Net: monthly}},
		},
	}
}
