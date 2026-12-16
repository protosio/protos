package hostinit

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
	"unicode/utf16"
)

func TestParseCmdline(t *testing.T) {
	rootHex := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	raw := "console=hvc0 console=ttyS0 protos.slot=B protos.verity_root=" + rootHex +
		" protos.verity_data_blocks=4096 protos.verity_salt=deadbeef" +
		" protos.profile=dev protos.boot_commit_timeout=15s"

	p, err := ParseCmdline(raw)
	if err != nil {
		t.Fatalf("ParseCmdline failed: %v", err)
	}
	if err := p.ValidateForVerity(); err != nil {
		t.Fatalf("ValidateForVerity failed: %v", err)
	}
	if p.Slot != "B" || p.SlotPartLabel() != "PROTOS-OS-B" || p.InactiveSlot() != "A" {
		t.Fatalf("unexpected slot metadata: %+v", p)
	}
	if p.VerityHashStartBlock != 4096 {
		t.Fatalf("expected default hash start block 4096, got %d", p.VerityHashStartBlock)
	}
	if p.BootCommitTimeout != 15*time.Second {
		t.Fatalf("expected 15s timeout, got %s", p.BootCommitTimeout)
	}
	if p.Profile != "dev" {
		t.Fatalf("expected dev profile, got %q", p.Profile)
	}
}

func TestParseBootEntryAndCommit(t *testing.T) {
	e, err := ParseBootEntry(`\EFI\Linux\protos-v0.1.0+2-1.efi`)
	if err != nil {
		t.Fatalf("ParseBootEntry failed: %v", err)
	}
	if !e.Provisional || e.BaseName != "protos-v0.1.0" || e.TriesLeft != 2 || e.TriesDone != 1 {
		t.Fatalf("unexpected entry: %+v", e)
	}
	if e.CommittedFileName() != "protos-v0.1.0.efi" {
		t.Fatalf("unexpected committed filename: %q", e.CommittedFileName())
	}

	dir := t.TempDir()
	provPath := filepath.Join(dir, e.FileName)
	if err := os.WriteFile(provPath, []byte("fake-uki"), 0644); err != nil {
		t.Fatalf("write fake uki: %v", err)
	}
	found, ok, err := FindProvisionalEntry(dir)
	if err != nil || !ok || found.FileName != e.FileName {
		t.Fatalf("FindProvisionalEntry mismatch: found=%+v ok=%v err=%v", found, ok, err)
	}

	committed, err := CommitBootEntry(dir, e)
	if err != nil {
		t.Fatalf("CommitBootEntry failed: %v", err)
	}
	if committed.Provisional || committed.FileName != "protos-v0.1.0.efi" {
		t.Fatalf("unexpected committed entry: %+v", committed)
	}
	if _, err := os.Stat(provPath); !os.IsNotExist(err) {
		t.Fatalf("expected provisional file to be renamed away")
	}
	if _, err := os.Stat(filepath.Join(dir, "protos-v0.1.0.efi")); err != nil {
		t.Fatalf("expected committed file to exist: %v", err)
	}
}

func TestDecodeEFIVarUTF16(t *testing.T) {
	want := `\EFI\Linux\protos-v0.2.0+2-1.efi`
	encoded := utf16.Encode([]rune(want))
	buf := make([]byte, 4+len(encoded)*2+2)
	binary.LittleEndian.PutUint32(buf[:4], 0x7)
	for i, c := range encoded {
		binary.LittleEndian.PutUint16(buf[4+i*2:], c)
	}
	got, err := DecodeEFIVarUTF16(buf)
	if err != nil {
		t.Fatalf("DecodeEFIVarUTF16 failed: %v", err)
	}
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestVerityBuildVerifyAndTamperDetection(t *testing.T) {
	const dataBlocks = 300 // spans multiple hash levels (300 > 128 hashes per 4K block)
	const blockSize = 4096
	salt := []byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03, 0x04}

	data := make([]byte, dataBlocks*blockSize)
	for i := range data {
		data[i] = byte((i*31 + 7) & 0xff)
	}

	rootHash, tree, err := BuildVerityHashTree(bytes.NewReader(data), dataBlocks, blockSize, blockSize, salt)
	if err != nil {
		t.Fatalf("BuildVerityHashTree failed: %v", err)
	}
	if len(rootHash) != 32 {
		t.Fatalf("expected 32-byte root hash, got %d", len(rootHash))
	}

	fullImg := append(append([]byte(nil), data...), tree...)
	params := VerityParams{
		DataBlocks:     dataBlocks,
		DataBlockSize:  blockSize,
		HashBlockSize:  blockSize,
		HashStartBlock: dataBlocks,
		Salt:           salt,
		RootHash:       rootHash,
	}
	if err := VerifyVerityImage(bytes.NewReader(fullImg), params); err != nil {
		t.Fatalf("VerifyVerityImage failed on clean image: %v", err)
	}

	// Flip 1 bit in a data block -> must fail!
	tamperedData := append([]byte(nil), fullImg...)
	tamperedData[12345] ^= 0x01
	if err := VerifyVerityImage(bytes.NewReader(tamperedData), params); err == nil {
		t.Fatalf("expected tamper detection failure on flipped data bit, got nil (root=%s)", hex.EncodeToString(rootHash))
	}

	// Flip 1 bit in the hash tree -> must fail!
	tamperedTree := append([]byte(nil), fullImg...)
	tamperedTree[dataBlocks*blockSize+10] ^= 0x01
	if err := VerifyVerityImage(bytes.NewReader(tamperedTree), params); err == nil {
		t.Fatalf("expected tamper detection failure on flipped hash-tree bit, got nil")
	}
}

func TestParseTypedUserData(t *testing.T) {
	if _, err := ParseTypedUserData([]byte("#!/bin/sh\necho pwned\n")); err == nil {
		t.Fatalf("expected shell script userdata to be rejected")
	}

	jsonInput := `{"hostname":"node-1","protos":{"init_origin_public_key":"abc123","network":{"interface":"eth0","address":"10.0.2.15/24","gateway":"10.0.2.2","dns":["1.1.1.1","9.9.9.9"]}}}`
	meta, err := ParseTypedUserData([]byte(jsonInput))
	if err != nil {
		t.Fatalf("ParseTypedUserData JSON failed: %v", err)
	}
	if meta.Hostname != "node-1" || meta.InitOriginPublicKey != "abc123" || meta.Network == nil || meta.Network.Address != "10.0.2.15/24" || len(meta.Network.DNS) != 2 {
		t.Fatalf("unexpected parsed metadata: %+v", meta)
	}

	yamlInput := "hostname: node-2\ninit_origin_public_key: xyz789\n"
	meta2, err := ParseTypedUserData([]byte(yamlInput))
	if err != nil {
		t.Fatalf("ParseTypedUserData YAML failed: %v", err)
	}
	if meta2.Hostname != "node-2" || meta2.InitOriginPublicKey != "xyz789" {
		t.Fatalf("unexpected YAML metadata: %+v", meta2)
	}
}

func TestPlanInterfaceRoutesRoutedSlash32(t *testing.T) {
	// Scaleway / Hetzner routed /32 IP where gateway 62.210.0.1 is outside 163.172.141.23/32.
	iface := netip.MustParsePrefix("163.172.141.23/32")
	routes, err := planInterfaceRoutes(iface, "62.210.0.1", nil)
	if err != nil {
		t.Fatalf("planInterfaceRoutes failed: %v", err)
	}
	if len(routes) != 2 {
		t.Fatalf("expected 2 routes (on-link gw host route + default), got %d: %+v", len(routes), routes)
	}
	if routes[0].Destination != netip.MustParsePrefix("62.210.0.1/32") || routes[0].Gateway.IsValid() {
		t.Fatalf("expected first route to be on-link 62.210.0.1/32, got %+v", routes[0])
	}
	if routes[1].Destination != netip.MustParsePrefix("0.0.0.0/0") || routes[1].Gateway != netip.MustParseAddr("62.210.0.1") {
		t.Fatalf("expected second route to be default via 62.210.0.1, got %+v", routes[1])
	}
}

func TestParseDHCPPacketOption121AndPlanRoutes(t *testing.T) {
	xid := uint32(0x11223344)
	pkt := make([]byte, 300)
	pkt[0] = 2 // BOOTREPLY
	binary.BigEndian.PutUint32(pkt[4:8], xid)
	copy(pkt[16:20], net.IPv4(163, 172, 141, 23).To4())
	pkt[236], pkt[237], pkt[238], pkt[239] = 99, 130, 83, 99
	opts := []byte{
		53, 1, 5, // DHCPACK
		1, 4, 255, 255, 255, 255, // /32 netmask
		3, 4, 62, 210, 0, 1, // router
		6, 4, 1, 1, 1, 1, // DNS
		// Option 121: 62.210.0.1/32 on-link (0.0.0.0), 169.254.42.42/32 via 62.210.0.1, 0.0.0.0/0 via 62.210.0.1
		121, 9 + 9 + 5,
		32, 62, 210, 0, 1, 0, 0, 0, 0,
		32, 169, 254, 42, 42, 62, 210, 0, 1,
		0, 62, 210, 0, 1,
		255,
	}
	copy(pkt[240:], opts)

	parsed := parseDHCPPacket(pkt, xid)
	if parsed.msgType != 5 || parsed.yiaddr.String() != "163.172.141.23" || parsed.gw.String() != "62.210.0.1" {
		t.Fatalf("unexpected DHCP parse: %+v", parsed)
	}
	if ones, _ := net.IPMask(parsed.mask).Size(); ones != 32 {
		t.Fatalf("expected /32 mask, got /%d", ones)
	}
	if len(parsed.dns) != 1 || parsed.dns[0] != "1.1.1.1" {
		t.Fatalf("unexpected DNS: %v", parsed.dns)
	}
	if len(parsed.classlessRoutes) != 3 {
		t.Fatalf("expected 3 classless routes, got %+v", parsed.classlessRoutes)
	}

	planned, err := planInterfaceRoutes(netip.MustParsePrefix("163.172.141.23/32"), parsed.gw.String(), parsed.classlessRoutes)
	if err != nil {
		t.Fatalf("planInterfaceRoutes failed: %v", err)
	}
	// Should not duplicate 62.210.0.1/32 or default route: 3 routes total, on-link first.
	if len(planned) != 3 {
		t.Fatalf("expected 3 deduplicated routes, got %d: %+v", len(planned), planned)
	}
	if planned[0].Destination != netip.MustParsePrefix("62.210.0.1/32") || planned[0].Gateway.IsValid() {
		t.Fatalf("expected on-link gateway first, got %+v", planned[0])
	}
}

func TestDHCPTimersAndRenewPacket(t *testing.T) {
	lease, renew, rebind := computeDHCPTimers(86400, 0, 0)
	if lease != 24*time.Hour || renew != 12*time.Hour || rebind != 21*time.Hour {
		t.Fatalf("unexpected default RFC 2131 timers: lease=%s renew=%s rebind=%s", lease, renew, rebind)
	}
	lease2, renew2, rebind2 := computeDHCPTimers(600, 240, 500)
	if lease2 != 600*time.Second || renew2 != 240*time.Second || rebind2 != 500*time.Second {
		t.Fatalf("unexpected explicit timers: lease=%s renew=%s rebind=%s", lease2, renew2, rebind2)
	}

	mac := []byte{0xde, 0x00, 0x00, 0x4e, 0x34, 0xda}
	pkt := buildDHCPRenewPacket(0xaabbccdd, mac, net.IPv4(163, 172, 141, 23), false)
	if got := net.IPv4(pkt[12], pkt[13], pkt[14], pkt[15]).String(); got != "163.172.141.23" {
		t.Fatalf("renew packet ciaddr = %q, want 163.172.141.23", got)
	}
	if binary.BigEndian.Uint16(pkt[10:12]) != 0 {
		t.Fatalf("unicast renew packet must not set broadcast flag")
	}
	// Verify Options 50 (Requested IP) and 54 (Server ID) are omitted per RFC 2131 §4.3.2.
	for i := 240; i < len(pkt); {
		opt := pkt[i]
		if opt == 255 {
			break
		}
		if opt == 50 || opt == 54 {
			t.Fatalf("renew packet must not include option %d", opt)
		}
		i += 2 + int(pkt[i+1])
	}
}

func TestGrowGPTPartition(t *testing.T) {
	const (
		sectorSize   = 512
		origDiskSize = 16 * 1024 * 1024 // 16 MiB
		bigDiskSize  = 64 * 1024 * 1024 // 64 MiB
		numEntries   = 128
		entrySize    = 128
	)
	dir := t.TempDir()
	diskPath := filepath.Join(dir, "disk.raw")
	f, err := os.Create(diskPath)
	if err != nil {
		t.Fatalf("create disk: %v", err)
	}
	defer f.Close()
	if err := f.Truncate(origDiskSize); err != nil {
		t.Fatalf("truncate orig: %v", err)
	}

	origSectors := uint64(origDiskSize / sectorSize)
	entriesSectors := uint64((numEntries * entrySize) / sectorSize)
	origLastUsable := origSectors - 2 - entriesSectors

	entries := make([]byte, numEntries*entrySize)
	writeEntry := func(idx int, startLBA, endLBA uint64, name string) {
		off := idx * entrySize
		entries[off] = 0xAF // non-zero type GUID
		entries[off+16] = byte(idx + 1)
		binary.LittleEndian.PutUint64(entries[off+32:off+40], startLBA)
		binary.LittleEndian.PutUint64(entries[off+40:off+48], endLBA)
		u16 := utf16.Encode([]rune(name))
		for i, c := range u16 {
			binary.LittleEndian.PutUint16(entries[off+56+i*2:off+58+i*2], c)
		}
	}
	writeEntry(0, 2048, 4095, "PROTOS-ESP")
	writeEntry(1, 4096, 8191, "PROTOS-OS-A")
	writeEntry(2, 8192, 12287, "PROTOS-OS-B")
	writeEntry(3, 12288, origLastUsable, "PROTOSDATA")

	hdr := make([]byte, sectorSize)
	copy(hdr[0:8], gptSignature)
	binary.LittleEndian.PutUint32(hdr[8:12], 0x00010000)
	binary.LittleEndian.PutUint32(hdr[12:16], 92)
	binary.LittleEndian.PutUint64(hdr[24:32], 1)
	binary.LittleEndian.PutUint64(hdr[32:40], origSectors-1)
	binary.LittleEndian.PutUint64(hdr[40:48], 2+entriesSectors)
	binary.LittleEndian.PutUint64(hdr[48:56], origLastUsable)
	binary.LittleEndian.PutUint64(hdr[72:80], 2)
	binary.LittleEndian.PutUint32(hdr[80:84], numEntries)
	binary.LittleEndian.PutUint32(hdr[84:88], entrySize)
	binary.LittleEndian.PutUint32(hdr[88:92], crc32.ChecksumIEEE(entries))
	binary.LittleEndian.PutUint32(hdr[16:20], gptHeaderCRC32(hdr[:92]))

	if _, err := f.WriteAt(hdr, sectorSize); err != nil {
		t.Fatalf("write primary hdr: %v", err)
	}
	if _, err := f.WriteAt(entries, 2*sectorSize); err != nil {
		t.Fatalf("write primary entries: %v", err)
	}

	// Enlarge disk to 64 MiB and grow PROTOSDATA.
	if err := f.Truncate(bigDiskSize); err != nil {
		t.Fatalf("truncate big: %v", err)
	}
	res, err := GrowGPTPartition(f, bigDiskSize, sectorSize, "PROTOSDATA")
	if err != nil {
		t.Fatalf("GrowGPTPartition failed: %v", err)
	}
	if !res.Grown || res.PartNum != 4 || res.StartBytes != 12288*sectorSize {
		t.Fatalf("unexpected grow result: %+v", res)
	}
	bigSectors := uint64(bigDiskSize / sectorSize)
	wantNewLast := bigSectors - 2 - entriesSectors
	wantNewBytes := (wantNewLast - 12288 + 1) * sectorSize
	if res.NewBytes != wantNewBytes || res.NewBytes <= res.OldBytes {
		t.Fatalf("NewBytes=%d want=%d (OldBytes=%d)", res.NewBytes, wantNewBytes, res.OldBytes)
	}

	// Verify backup GPT header was written at the end of the 64 MiB disk with valid CRC32.
	backupHdr := make([]byte, sectorSize)
	if _, err := f.ReadAt(backupHdr, int64((bigSectors-1)*sectorSize)); err != nil {
		t.Fatalf("read backup hdr: %v", err)
	}
	if !bytes.Equal(backupHdr[0:8], gptSignature) {
		t.Fatalf("backup header missing EFI PART signature")
	}
	if got := gptHeaderCRC32(backupHdr[:92]); got != binary.LittleEndian.Uint32(backupHdr[16:20]) {
		t.Fatalf("backup GPT header CRC invalid")
	}
	if binary.LittleEndian.Uint64(backupHdr[24:32]) != bigSectors-1 || binary.LittleEndian.Uint64(backupHdr[48:56]) != wantNewLast {
		t.Fatalf("unexpected backup header LBAs")
	}

	// Running GrowGPTPartition a second time must be a no-op.
	res2, err := GrowGPTPartition(f, bigDiskSize, sectorSize, "PROTOSDATA")
	if err != nil {
		t.Fatalf("second GrowGPTPartition failed: %v", err)
	}
	if res2.Grown {
		t.Fatalf("expected idempotent second GrowGPTPartition (Grown=false), got %+v", res2)
	}

	// Growing a non-last partition (PROTOS-OS-A) must be rejected safely.
	if _, err := GrowGPTPartition(f, bigDiskSize, sectorSize, "PROTOS-OS-A"); err == nil {
		t.Fatalf("expected GrowGPTPartition on non-last partition to fail")
	}
}

func TestQuerySNTP(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer pc.Close()

	const simulatedSkew = 5 * time.Second
	go func() {
		buf := make([]byte, 128)
		n, addr, err := pc.ReadFrom(buf)
		if err != nil || n < sntpPacketSize {
			return
		}
		serverNow := time.Now().UTC().Add(simulatedSkew)
		resp := make([]byte, sntpPacketSize)
		resp[0] = (0 << 6) | (4 << 3) | 4 // LI=0, VN=4, Mode=4 (Server)
		resp[1] = 2                       // Stratum 2
		// Copy client's TransmitTimestamp [40:48] into OriginateTimestamp [24:32].
		copy(resp[24:32], buf[40:48])
		sec, frac := timeToNTP(serverNow)
		binary.BigEndian.PutUint32(resp[32:36], sec)
		binary.BigEndian.PutUint32(resp[36:40], frac)
		binary.BigEndian.PutUint32(resp[40:44], sec)
		binary.BigEndian.PutUint32(resp[44:48], frac)
		_, _ = pc.WriteTo(resp, addr)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := QuerySNTP(ctx, pc.LocalAddr().String())
	if err != nil {
		t.Fatalf("QuerySNTP failed: %v", err)
	}
	if res.Stratum != 2 {
		t.Fatalf("stratum = %d, want 2", res.Stratum)
	}
	if res.Offset < simulatedSkew-500*time.Millisecond || res.Offset > simulatedSkew+500*time.Millisecond {
		t.Fatalf("measured offset = %s, want ~%s", res.Offset, simulatedSkew)
	}
}

func TestParseScalewayConf(t *testing.T) {
	raw := []byte(`{"id":"ce6cecd7-18c9-4ffe-b740-7fab9d54ba3b","hostname":"protos-uefi-smoke","public_ip":null,"public_ips":[{"address":"163.172.141.23","family":"inet"}]}`)
	host, id, ip := ParseScalewayConf(raw)
	if host != "protos-uefi-smoke" || id != "ce6cecd7-18c9-4ffe-b740-7fab9d54ba3b" || ip != "163.172.141.23" {
		t.Fatalf("unexpected Scaleway conf parse: host=%q id=%q ip=%q", host, id, ip)
	}
}

