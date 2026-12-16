package hostinit

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"unicode/utf16"
)

var gptSignature = []byte("EFI PART")

// GPTGrowResult describes the outcome of growing a GPT partition to the end of its disk.
type GPTGrowResult struct {
	Grown      bool
	PartNum    int    // 1-based GPT partition number
	StartBytes uint64 // Partition start offset in bytes
	OldBytes   uint64 // Previous partition size in bytes
	NewBytes   uint64 // New partition size in bytes
	DiskBytes  uint64 // Total disk size in bytes
}

// GrowGPTPartition relocates the backup GPT header/table to the end of diskBytes and
// extends the named partition (which must be the last allocated partition on disk)
// to fill all remaining usable space. Both backup and primary GPT headers/tables are
// updated with valid IEEE CRC32 checksums.
func GrowGPTPartition(rw io.ReadWriteSeeker, diskBytes uint64, sectorSize uint64, partName string) (GPTGrowResult, error) {
	if sectorSize < 512 || (sectorSize&(sectorSize-1)) != 0 {
		return GPTGrowResult{}, fmt.Errorf("invalid sector size %d", sectorSize)
	}
	totalSectors := diskBytes / sectorSize
	if totalSectors < 100 {
		return GPTGrowResult{}, fmt.Errorf("disk too small (%d sectors)", totalSectors)
	}

	hdrBuf := make([]byte, sectorSize)
	if _, err := rw.Seek(int64(sectorSize), io.SeekStart); err != nil {
		return GPTGrowResult{}, fmt.Errorf("seek primary GPT header: %w", err)
	}
	if _, err := io.ReadFull(rw, hdrBuf); err != nil {
		return GPTGrowResult{}, fmt.Errorf("read primary GPT header: %w", err)
	}
	if !bytes.Equal(hdrBuf[0:8], gptSignature) {
		return GPTGrowResult{}, fmt.Errorf("missing EFI PART signature in primary GPT header")
	}

	hdrSize := binary.LittleEndian.Uint32(hdrBuf[12:16])
	if hdrSize < 92 || uint64(hdrSize) > sectorSize {
		return GPTGrowResult{}, fmt.Errorf("invalid GPT header size %d", hdrSize)
	}
	wantHdrCRC := binary.LittleEndian.Uint32(hdrBuf[16:20])
	if got := gptHeaderCRC32(hdrBuf[:hdrSize]); got != wantHdrCRC {
		return GPTGrowResult{}, fmt.Errorf("primary GPT header CRC mismatch (got 0x%08x, want 0x%08x)", got, wantHdrCRC)
	}

	origAltLBA := binary.LittleEndian.Uint64(hdrBuf[32:40])
	firstUsableLBA := binary.LittleEndian.Uint64(hdrBuf[40:48])
	origLastUsableLBA := binary.LittleEndian.Uint64(hdrBuf[48:56])
	primaryEntriesLBA := binary.LittleEndian.Uint64(hdrBuf[72:80])
	numEntries := binary.LittleEndian.Uint32(hdrBuf[80:84])
	entrySize := binary.LittleEndian.Uint32(hdrBuf[84:88])
	wantEntriesCRC := binary.LittleEndian.Uint32(hdrBuf[88:92])

	if numEntries == 0 || entrySize < 128 || uint64(numEntries)*uint64(entrySize) > 16*1024*1024 {
		return GPTGrowResult{}, fmt.Errorf("invalid GPT partition array geometry (count=%d entrySize=%d)", numEntries, entrySize)
	}

	entriesBytes := uint64(numEntries) * uint64(entrySize)
	entriesSectors := (entriesBytes + sectorSize - 1) / sectorSize
	entries := make([]byte, entriesBytes)
	if _, err := rw.Seek(int64(primaryEntriesLBA*sectorSize), io.SeekStart); err != nil {
		return GPTGrowResult{}, fmt.Errorf("seek primary GPT entries: %w", err)
	}
	if _, err := io.ReadFull(rw, entries); err != nil {
		return GPTGrowResult{}, fmt.Errorf("read primary GPT entries: %w", err)
	}
	if got := crc32.ChecksumIEEE(entries); got != wantEntriesCRC {
		return GPTGrowResult{}, fmt.Errorf("primary GPT entries CRC mismatch (got 0x%08x, want 0x%08x)", got, wantEntriesCRC)
	}

	targetIdx := -1
	var targetStart, targetEnd uint64
	var maxOtherStart uint64
	for i := uint32(0); i < numEntries; i++ {
		off := uint64(i) * uint64(entrySize)
		ent := entries[off : off+uint64(entrySize)]
		if isAllZeroBytes(ent[0:16]) {
			continue
		}
		startLBA := binary.LittleEndian.Uint64(ent[32:40])
		endLBA := binary.LittleEndian.Uint64(ent[40:48])
		name := decodeGPTUTF16Name(ent[56:128])
		if name == partName {
			targetIdx = int(i)
			targetStart = startLBA
			targetEnd = endLBA
		} else if startLBA > maxOtherStart {
			maxOtherStart = startLBA
		}
	}
	if targetIdx < 0 {
		return GPTGrowResult{}, fmt.Errorf("GPT partition %q not found", partName)
	}
	if maxOtherStart > targetStart {
		return GPTGrowResult{}, fmt.Errorf("GPT partition %q is not the last partition on disk", partName)
	}

	newBackupLBA := totalSectors - 1
	if newBackupLBA <= firstUsableLBA+entriesSectors+1 {
		return GPTGrowResult{}, fmt.Errorf("disk too small for GPT backup table")
	}
	newBackupEntriesLBA := newBackupLBA - entriesSectors
	newLastUsableLBA := newBackupEntriesLBA - 1

	oldBytes := (targetEnd - targetStart + 1) * sectorSize
	result := GPTGrowResult{
		PartNum:    targetIdx + 1,
		StartBytes: targetStart * sectorSize,
		OldBytes:   oldBytes,
		NewBytes:   oldBytes,
		DiskBytes:  diskBytes,
	}

	// Already occupies full usable disk and backup GPT is already at the end.
	if newLastUsableLBA <= targetEnd && newBackupLBA <= origAltLBA && newLastUsableLBA <= origLastUsableLBA {
		return result, nil
	}

	newEnd := targetEnd
	if newLastUsableLBA > targetEnd {
		newEnd = newLastUsableLBA
	}

	// Update target partition entry's EndingLBA.
	targetOff := uint64(targetIdx) * uint64(entrySize)
	binary.LittleEndian.PutUint64(entries[targetOff+40:targetOff+48], newEnd)
	newEntriesCRC := crc32.ChecksumIEEE(entries)

	// Prepare updated Primary GPT Header (LBA 1).
	primaryHdr := make([]byte, sectorSize)
	copy(primaryHdr, hdrBuf[:hdrSize])
	binary.LittleEndian.PutUint64(primaryHdr[24:32], 1)
	binary.LittleEndian.PutUint64(primaryHdr[32:40], newBackupLBA)
	binary.LittleEndian.PutUint64(primaryHdr[48:56], newLastUsableLBA)
	binary.LittleEndian.PutUint64(primaryHdr[72:80], primaryEntriesLBA)
	binary.LittleEndian.PutUint32(primaryHdr[88:92], newEntriesCRC)
	binary.LittleEndian.PutUint32(primaryHdr[16:20], gptHeaderCRC32(primaryHdr[:hdrSize]))

	// Prepare updated Backup GPT Header (LBA totalSectors-1).
	backupHdr := make([]byte, sectorSize)
	copy(backupHdr, primaryHdr[:hdrSize])
	binary.LittleEndian.PutUint64(backupHdr[24:32], newBackupLBA)
	binary.LittleEndian.PutUint64(backupHdr[32:40], 1)
	binary.LittleEndian.PutUint64(backupHdr[72:80], newBackupEntriesLBA)
	binary.LittleEndian.PutUint32(backupHdr[16:20], gptHeaderCRC32(backupHdr[:hdrSize]))

	// Write backup entries + backup header first, then primary entries + primary header.
	if _, err := rw.Seek(int64(newBackupEntriesLBA*sectorSize), io.SeekStart); err != nil {
		return GPTGrowResult{}, fmt.Errorf("seek backup GPT entries: %w", err)
	}
	if _, err := rw.Write(entries); err != nil {
		return GPTGrowResult{}, fmt.Errorf("write backup GPT entries: %w", err)
	}
	if _, err := rw.Seek(int64(newBackupLBA*sectorSize), io.SeekStart); err != nil {
		return GPTGrowResult{}, fmt.Errorf("seek backup GPT header: %w", err)
	}
	if _, err := rw.Write(backupHdr); err != nil {
		return GPTGrowResult{}, fmt.Errorf("write backup GPT header: %w", err)
	}

	if _, err := rw.Seek(int64(primaryEntriesLBA*sectorSize), io.SeekStart); err != nil {
		return GPTGrowResult{}, fmt.Errorf("seek primary GPT entries: %w", err)
	}
	if _, err := rw.Write(entries); err != nil {
		return GPTGrowResult{}, fmt.Errorf("write primary GPT entries: %w", err)
	}
	if _, err := rw.Seek(int64(sectorSize), io.SeekStart); err != nil {
		return GPTGrowResult{}, fmt.Errorf("seek primary GPT header: %w", err)
	}
	if _, err := rw.Write(primaryHdr); err != nil {
		return GPTGrowResult{}, fmt.Errorf("write primary GPT header: %w", err)
	}

	result.Grown = newEnd > targetEnd || newBackupLBA > origAltLBA
	result.NewBytes = (newEnd - targetStart + 1) * sectorSize
	return result, nil
}

func gptHeaderCRC32(hdr []byte) uint32 {
	tmp := make([]byte, len(hdr))
	copy(tmp, hdr)
	tmp[16], tmp[17], tmp[18], tmp[19] = 0, 0, 0, 0
	return crc32.ChecksumIEEE(tmp)
}

func decodeGPTUTF16Name(raw []byte) string {
	u16 := make([]uint16, 0, len(raw)/2)
	for i := 0; i+1 < len(raw); i += 2 {
		v := binary.LittleEndian.Uint16(raw[i : i+2])
		if v == 0 {
			break
		}
		u16 = append(u16, v)
	}
	return string(utf16.Decode(u16))
}

func isAllZeroBytes(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}
