package hostinit

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	// SystemdBootLoaderGUID is the UAPI Boot Loader Interface EFI vendor GUID.
	SystemdBootLoaderGUID = "4a67b082-0a4c-41cf-b6c7-440b29bb8c4f"
	// LoaderBootCountPathVar is the efivarfs filename written by systemd-boot
	// when booting an entry that carries a +tries-done counter.
	LoaderBootCountPathVar = "LoaderBootCountPath-" + SystemdBootLoaderGUID
	// LoaderEntrySelectedVar is the efivarfs filename naming the booted entry.
	LoaderEntrySelectedVar = "LoaderEntrySelected-" + SystemdBootLoaderGUID
)

// BootEntry represents a parsed UKI filename under /EFI/Linux/.
type BootEntry struct {
	FileName    string
	BaseName    string
	Provisional bool
	TriesLeft   int32
	TriesDone   int32
}

// ParseBootEntry parses a systemd-boot UKI filename with optional +L or +L-D boot counting.
// Examples:
//
//	protos-v0.1.0.efi       -> BaseName="protos-v0.1.0", Provisional=false
//	protos-v0.1.0+3-0.efi   -> BaseName="protos-v0.1.0", Provisional=true, TriesLeft=3, TriesDone=0
//	protos-v0.1.0+2-1.efi   -> BaseName="protos-v0.1.0", Provisional=true, TriesLeft=2, TriesDone=1
//	protos-v0.1.0+3.efi     -> BaseName="protos-v0.1.0", Provisional=true, TriesLeft=3, TriesDone=0
func ParseBootEntry(name string) (BootEntry, error) {
	base := filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	if base == "" || !strings.HasSuffix(strings.ToLower(base), ".efi") {
		return BootEntry{}, fmt.Errorf("boot entry %q is not an .efi file", name)
	}
	stem := base[:len(base)-4]
	if stem == "" {
		return BootEntry{}, fmt.Errorf("boot entry %q has empty stem", name)
	}

	idx := strings.LastIndex(stem, "+")
	if idx < 0 {
		return BootEntry{
			FileName:    base,
			BaseName:    stem,
			Provisional: false,
		}, nil
	}

	counter := stem[idx+1:]
	leftStr, doneStr, hasDone := strings.Cut(counter, "-")
	left, err := strconv.ParseInt(leftStr, 10, 32)
	if err != nil || left < 0 {
		return BootEntry{
			FileName:    base,
			BaseName:    stem,
			Provisional: false,
		}, nil
	}
	var done int64
	if hasDone {
		done, err = strconv.ParseInt(doneStr, 10, 32)
		if err != nil || done < 0 {
			return BootEntry{
				FileName:    base,
				BaseName:    stem,
				Provisional: false,
			}, nil
		}
	}

	return BootEntry{
		FileName:    base,
		BaseName:    stem[:idx],
		Provisional: true,
		TriesLeft:   int32(left),
		TriesDone:   int32(done),
	}, nil
}

// CommittedFileName returns the permanent UKI filename without any +tries-done suffix.
func (e BootEntry) CommittedFileName() string {
	return e.BaseName + ".efi"
}

// FormatProvisionalEntry formats a staged UKI filename with boot-counting tries.
func FormatProvisionalEntry(baseName string, tries uint32) string {
	base := strings.TrimSuffix(strings.TrimSpace(baseName), ".efi")
	if tries == 0 {
		return base + ".efi"
	}
	return fmt.Sprintf("%s+%d-0.efi", base, tries)
}

// DecodeEFIVarUTF16 decodes an efivarfs file payload (4-byte attribute header + UTF-16LE string).
func DecodeEFIVarUTF16(raw []byte) (string, error) {
	if len(raw) < 4 {
		return "", fmt.Errorf("efivar payload too short (%d bytes)", len(raw))
	}
	body := raw[4:]
	if len(body)%2 != 0 {
		body = body[:len(body)-1]
	}
	u16 := make([]uint16, 0, len(body)/2)
	for i := 0; i < len(body); i += 2 {
		v := binary.LittleEndian.Uint16(body[i : i+2])
		if v == 0 {
			break
		}
		u16 = append(u16, v)
	}
	return string(utf16.Decode(u16)), nil
}

// CommitBootEntry renames a provisional UKI file in espLinuxDir to its permanent filename,
// ensuring FAT32 write permissions (0644) and syncing the directory.
func CommitBootEntry(espLinuxDir string, entry BootEntry) (BootEntry, error) {
	if !entry.Provisional {
		return entry, nil
	}
	src := filepath.Join(espLinuxDir, entry.FileName)
	dstName := entry.CommittedFileName()
	dst := filepath.Join(espLinuxDir, dstName)

	if _, err := os.Stat(src); err != nil {
		// Already committed?
		if _, dstErr := os.Stat(dst); dstErr == nil {
			return BootEntry{
				FileName:    dstName,
				BaseName:    entry.BaseName,
				Provisional: false,
			}, nil
		}
		return entry, fmt.Errorf("provisional boot entry %s not found: %w", src, err)
	}

	if err := os.Chmod(src, 0644); err != nil {
		// FAT32 on Linux may ignore or restrict chmod depending on mount opts; keep going if rename succeeds.
		_ = err
	}
	if err := os.Rename(src, dst); err != nil {
		return entry, fmt.Errorf("rename %s -> %s: %w", src, dst, err)
	}
	if dirFD, err := os.Open(espLinuxDir); err == nil {
		_ = dirFD.Sync()
		_ = dirFD.Close()
	}

	return BootEntry{
		FileName:    dstName,
		BaseName:    entry.BaseName,
		Provisional: false,
	}, nil
}

// FindProvisionalEntry scans espLinuxDir for an active provisional UKI entry (used as fallback
// if LoaderBootCountPath efivar is unavailable).
func FindProvisionalEntry(espLinuxDir string) (BootEntry, bool, error) {
	entries, err := os.ReadDir(espLinuxDir)
	if err != nil {
		return BootEntry{}, false, err
	}
	var chosen BootEntry
	found := false
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		parsed, err := ParseBootEntry(de.Name())
		if err != nil || !parsed.Provisional {
			continue
		}
		// Prefer entries that have already been booted at least once (TriesDone > 0).
		if !found || parsed.TriesDone > chosen.TriesDone || (parsed.TriesDone == chosen.TriesDone && parsed.FileName > chosen.FileName) {
			chosen = parsed
			found = true
		}
	}
	return chosen, found, nil
}
