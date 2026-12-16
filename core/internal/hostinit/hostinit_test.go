package hostinit

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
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

