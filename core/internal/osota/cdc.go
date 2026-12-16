// Package osota implements Protos Linux Server's SwarmFS-aligned BLAKE3 FastCDC
// delta OTA pipeline: Ed25519-signed release manifests, deterministic FastCDC
// chunk indexing (matching SwarmFS's gear table), local active-slot chunk reuse
// via HostInit.StageOSUpdate CopyFromActive, and P2P chunk distribution over
// protosd's shared libp2p host.
package osota

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"

	"github.com/zeebo/blake3"
)

const (
	// SwarmFS-identical normalized FastCDC parameters so OS chunks share exact
	// content-defined boundaries with SwarmFS Prolly trees.
	CDCMinSize = 4 * 1024
	CDCAvgSize = 16 * 1024
	CDCMaxSize = 64 * 1024

	cdcGearSeed = "swarmfs:fastcdc:gear:v1"

	cdcMaskS uint64 = ((1 << 16) - 1) << 48
	cdcMaskL uint64 = ((1 << 12) - 1) << 52

	// Binary chunk index entry: 32-byte BLAKE3 hash + 4-byte little-endian length.
	chunkIndexEntrySize = 36
)

var cdcGear = buildCDCGear()

func buildCDCGear() [256]uint64 {
	var t [256]uint64
	for i := range t {
		h := blake3.New()
		_, _ = h.WriteString(cdcGearSeed)
		_, _ = h.Write([]byte{byte(i)})
		t[i] = binary.LittleEndian.Uint64(h.Sum(nil)[:8])
	}
	return t
}

// ChunkEntry describes one deterministic FastCDC chunk in an OS artifact.
type ChunkEntry struct {
	Hash   [32]byte
	Offset uint64
	Length uint32
}

// LocalSpan records where a known chunk already resides on local disk (active slot).
type LocalSpan struct {
	Offset uint64
	Length uint32
}

// nextCut finds the next FastCDC boundary in data (identical to swarmfs/internal/cdc).
func nextCut(data []byte, eof bool) (int, bool) {
	if len(data) == 0 {
		return 0, eof
	}
	if len(data) <= CDCMinSize {
		return len(data), eof
	}
	limit := len(data)
	if limit > CDCMaxSize {
		limit = CDCMaxSize
	}
	normal := CDCAvgSize
	if normal > limit {
		normal = limit
	}
	var h uint64
	i := CDCMinSize
	for ; i < normal; i++ {
		h = (h << 1) + cdcGear[data[i]]
		if h&cdcMaskS == 0 {
			return i + 1, true
		}
	}
	for ; i < limit; i++ {
		h = (h << 1) + cdcGear[data[i]]
		if h&cdcMaskL == 0 {
			return i + 1, true
		}
	}
	if limit == CDCMaxSize {
		return CDCMaxSize, true
	}
	return limit, eof
}

// ChunkStream streams r through SwarmFS FastCDC + BLAKE3, invoking onChunk for
// every chunk and returning the full-file BLAKE3 digest and total bytes read.
// Pass maxBytes > 0 to cap scanning (e.g., active slot partition size).
func ChunkStream(r io.Reader, maxBytes uint64, onChunk func(entry ChunkEntry, data []byte) error) (fullHash [32]byte, totalBytes uint64, err error) {
	if maxBytes > 0 {
		r = io.LimitReader(r, int64(maxBytes))
	}
	br := bufio.NewReaderSize(r, 256*1024)
	wholeHasher := blake3.New()
	buf := make([]byte, 0, CDCMaxSize*2)
	readBuf := make([]byte, CDCMaxSize)

	var offset uint64
	eof := false

	for {
		for !eof && len(buf) < CDCMaxSize {
			n, rErr := br.Read(readBuf)
			if n > 0 {
				buf = append(buf, readBuf[:n]...)
			}
			if rErr == io.EOF {
				eof = true
				break
			}
			if rErr != nil {
				return [32]byte{}, totalBytes, rErr
			}
		}
		if len(buf) == 0 {
			break
		}
		cut, ok := nextCut(buf, eof)
		if !ok {
			if eof {
				cut = len(buf)
			} else {
				continue
			}
		}
		chunk := buf[:cut]
		_, _ = wholeHasher.Write(chunk)
		sum := blake3.Sum256(chunk)
		entry := ChunkEntry{
			Hash:   sum,
			Offset: offset,
			Length: uint32(cut),
		}
		if onChunk != nil {
			if err := onChunk(entry, chunk); err != nil {
				return [32]byte{}, totalBytes, err
			}
		}
		offset += uint64(cut)
		totalBytes += uint64(cut)
		remaining := len(buf) - cut
		copy(buf, buf[cut:])
		buf = buf[:remaining]
	}

	copy(fullHash[:], wholeHasher.Sum(nil))
	return fullHash, totalBytes, nil
}

// EncodeChunkIndex serializes entries into a compact binary index (36 bytes/chunk).
func EncodeChunkIndex(entries []ChunkEntry) []byte {
	out := make([]byte, len(entries)*chunkIndexEntrySize)
	for i, e := range entries {
		base := i * chunkIndexEntrySize
		copy(out[base:base+32], e.Hash[:])
		binary.LittleEndian.PutUint32(out[base+32:base+36], e.Length)
	}
	return out
}

// DecodeChunkIndex decodes a binary chunk index and recomputes sequential offsets.
func DecodeChunkIndex(raw []byte) ([]ChunkEntry, uint64, error) {
	if len(raw)%chunkIndexEntrySize != 0 {
		return nil, 0, fmt.Errorf("invalid chunk index length %d (not a multiple of %d)", len(raw), chunkIndexEntrySize)
	}
	count := len(raw) / chunkIndexEntrySize
	entries := make([]ChunkEntry, count)
	var offset uint64
	for i := 0; i < count; i++ {
		base := i * chunkIndexEntrySize
		var h [32]byte
		copy(h[:], raw[base:base+32])
		length := binary.LittleEndian.Uint32(raw[base+32 : base+36])
		if length == 0 || length > CDCMaxSize {
			return nil, 0, fmt.Errorf("chunk %d has invalid length %d", i, length)
		}
		entries[i] = ChunkEntry{
			Hash:   h,
			Offset: offset,
			Length: length,
		}
		offset += uint64(length)
	}
	return entries, offset, nil
}

// IndexLocalStream scans an active OS slot or UKI stream and returns a hash -> LocalSpan map.
func IndexLocalStream(r io.Reader, maxBytes uint64) (map[[32]byte]LocalSpan, uint64, error) {
	idx := make(map[[32]byte]LocalSpan, 16384)
	_, total, err := ChunkStream(r, maxBytes, func(e ChunkEntry, _ []byte) error {
		if _, exists := idx[e.Hash]; !exists {
			idx[e.Hash] = LocalSpan{Offset: e.Offset, Length: e.Length}
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return idx, total, nil
}
