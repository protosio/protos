package scaleway

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"unsafe"
)

const (
	qcow2Magic         uint32 = 0x514649fb // "QFI\xfb"
	qcow2Version       uint32 = 3
	qcow2HeaderSize    uint32 = 104
	qcow2ClusterBits   uint32 = 16
	qcow2ClusterSize   int64  = 1 << qcow2ClusterBits // 64 KiB
	qcow2RefcountOrder uint32 = 4                     // 16-bit refcounts
	qcow2OflagCopied   uint64 = 1 << 63
)

type preparedQCOW2 struct {
	Path        string
	FileSize    int64
	VirtualSize uint64
	SHA256Hex   string
	Cleanup     func()
}

// prepareQCOW2ForUpload returns a QCOW2 image ready to upload to Scaleway Object Storage.
// If imagePath is already a valid QCOW2 image (magic "QFI\xfb"), it is used directly without
// re-encoding. Otherwise, a raw disk image is encoded into a sparse QCOW2 v3 temporary file
// in pure Go (skipping all-zero 64 KiB clusters) with zero external binary dependencies.
func prepareQCOW2ForUpload(imagePath string) (*preparedQCOW2, error) {
	f, err := os.Open(imagePath)
	if err != nil {
		return nil, fmt.Errorf("open image %s: %w", imagePath, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat image %s: %w", imagePath, err)
	}
	if info.Size() <= 0 {
		return nil, fmt.Errorf("image %s is empty", imagePath)
	}

	var hdr [32]byte
	if _, err := io.ReadFull(f, hdr[:]); err == nil && binary.BigEndian.Uint32(hdr[0:4]) == qcow2Magic {
		virtualSize := binary.BigEndian.Uint64(hdr[24:32])
		if virtualSize == 0 {
			return nil, fmt.Errorf("qcow2 image %s has zero virtual size", imagePath)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, fmt.Errorf("rewind qcow2 image %s: %w", imagePath, err)
		}
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return nil, fmt.Errorf("hash qcow2 image %s: %w", imagePath, err)
		}
		return &preparedQCOW2{
			Path:        imagePath,
			FileSize:    info.Size(),
			VirtualSize: virtualSize,
			SHA256Hex:   hex.EncodeToString(h.Sum(nil)),
			Cleanup:     func() {},
		}, nil
	}

	tmp, err := os.CreateTemp("", "protos-scaleway-*.qcow2")
	if err != nil {
		return nil, fmt.Errorf("create temp qcow2 file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = os.Remove(tmpPath)
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		tmp.Close()
		cleanup()
		return nil, fmt.Errorf("rewind raw image %s: %w", imagePath, err)
	}

	virtualSize, fileSize, err := convertRawToSparseQCOW2(f, info.Size(), tmp)
	if err != nil {
		tmp.Close()
		cleanup()
		return nil, err
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		tmp.Close()
		cleanup()
		return nil, fmt.Errorf("rewind generated qcow2: %w", err)
	}
	h := sha256.New()
	if _, err := io.Copy(h, tmp); err != nil {
		tmp.Close()
		cleanup()
		return nil, fmt.Errorf("hash generated qcow2: %w", err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return nil, fmt.Errorf("close generated qcow2: %w", err)
	}

	return &preparedQCOW2{
		Path:        tmpPath,
		FileSize:    fileSize,
		VirtualSize: virtualSize,
		SHA256Hex:   hex.EncodeToString(h.Sum(nil)),
		Cleanup:     cleanup,
	}, nil
}

// convertRawToSparseQCOW2 encodes a raw disk image from r (with rawSize bytes) into a
// spec-compliant QCOW2 v3 (compat=1.1, 64 KiB clusters, 16-bit refcounts) image in w.
// All-zero 64 KiB clusters are omitted so sparse OS images shrink dramatically.
func convertRawToSparseQCOW2(r io.Reader, rawSize int64, w io.WriteSeeker) (uint64, int64, error) {
	if rawSize <= 0 {
		return 0, 0, fmt.Errorf("raw image size must be positive, got %d", rawSize)
	}

	// Align virtual size up to 512-byte sector boundary (matches QEMU expectations).
	virtualSize := uint64((rawSize + 511) &^ 511)
	l2Entries := qcow2ClusterSize / 8 // 8192 entries per L2 table (512 MiB virtual per L1 entry)
	totalVirtClusters := (int64(virtualSize) + qcow2ClusterSize - 1) / qcow2ClusterSize
	l1Size := (totalVirtClusters + l2Entries - 1) / l2Entries
	l1Clusters := (l1Size*8 + qcow2ClusterSize - 1) / qcow2ClusterSize

	// Cluster 0: header; Clusters 1..l1Clusters: L1 table; Data clusters start after L1.
	l1TableOffset := qcow2ClusterSize
	nextCluster := int64(1) + l1Clusters

	if _, err := w.Seek(nextCluster*qcow2ClusterSize, io.SeekStart); err != nil {
		return 0, 0, fmt.Errorf("seek to first data cluster: %w", err)
	}

	l2Tables := make(map[int64][]uint64)
	buf := make([]byte, qcow2ClusterSize)
	remaining := rawSize

	for vc := int64(0); vc < totalVirtClusters; vc++ {
		toRead := qcow2ClusterSize
		if remaining < toRead {
			toRead = remaining
		}
		if toRead > 0 {
			if _, err := io.ReadFull(r, buf[:toRead]); err != nil {
				return 0, 0, fmt.Errorf("read raw cluster %d: %w", vc, err)
			}
			remaining -= toRead
		}
		if toRead < qcow2ClusterSize {
			clear(buf[toRead:])
		}
		if isAllZeroCluster(buf) {
			continue
		}

		dataOffset := uint64(nextCluster * qcow2ClusterSize)
		if _, err := w.Write(buf); err != nil {
			return 0, 0, fmt.Errorf("write data cluster %d: %w", vc, err)
		}
		nextCluster++

		l1Idx := vc / l2Entries
		l2Idx := vc % l2Entries
		tbl := l2Tables[l1Idx]
		if tbl == nil {
			tbl = make([]uint64, l2Entries)
			l2Tables[l1Idx] = tbl
		}
		tbl[l2Idx] = dataOffset | qcow2OflagCopied
	}

	// Write allocated L2 tables in deterministic L1 index order.
	l1Table := make([]uint64, l1Size)
	tableBuf := make([]byte, qcow2ClusterSize)
	for l1Idx := int64(0); l1Idx < l1Size; l1Idx++ {
		tbl := l2Tables[l1Idx]
		if tbl == nil {
			continue
		}
		l2Offset := uint64(nextCluster * qcow2ClusterSize)
		for i, entry := range tbl {
			binary.BigEndian.PutUint64(tableBuf[i*8:(i+1)*8], entry)
		}
		if _, err := w.Write(tableBuf); err != nil {
			return 0, 0, fmt.Errorf("write L2 table %d: %w", l1Idx, err)
		}
		l1Table[l1Idx] = l2Offset | qcow2OflagCopied
		nextCluster++
	}

	// Compute refcount table & refcount block cluster counts to a fixed point.
	// With refcount_order=4 (16-bit entries), each 64 KiB refcount block tracks 32768 clusters.
	rcEntriesPerBlock := qcow2ClusterSize / 2
	rcTableEntriesPerCluster := qcow2ClusterSize / 8
	rcBlockCount := int64(1)
	rcTableClusters := int64(1)
	var totalClusters int64
	for {
		totalClusters = nextCluster + rcTableClusters + rcBlockCount
		neededBlocks := (totalClusters + rcEntriesPerBlock - 1) / rcEntriesPerBlock
		neededTableClusters := (neededBlocks + rcTableEntriesPerCluster - 1) / rcTableEntriesPerCluster
		if neededBlocks == rcBlockCount && neededTableClusters == rcTableClusters {
			break
		}
		rcBlockCount = neededBlocks
		rcTableClusters = neededTableClusters
	}

	rcTableOffset := nextCluster * qcow2ClusterSize
	rcBlocksStartCluster := nextCluster + rcTableClusters

	// Write refcount table clusters.
	for c := int64(0); c < rcTableClusters; c++ {
		clear(tableBuf)
		for i := int64(0); i < rcTableEntriesPerCluster; i++ {
			blkIdx := c*rcTableEntriesPerCluster + i
			if blkIdx >= rcBlockCount {
				break
			}
			blkOffset := uint64((rcBlocksStartCluster + blkIdx) * qcow2ClusterSize)
			binary.BigEndian.PutUint64(tableBuf[i*8:(i+1)*8], blkOffset)
		}
		if _, err := w.Write(tableBuf); err != nil {
			return 0, 0, fmt.Errorf("write refcount table cluster %d: %w", c, err)
		}
	}

	// Write refcount blocks: every allocated cluster [0 .. totalClusters-1] has refcount=1.
	for b := int64(0); b < rcBlockCount; b++ {
		clear(tableBuf)
		baseCluster := b * rcEntriesPerBlock
		limit := totalClusters - baseCluster
		if limit > rcEntriesPerBlock {
			limit = rcEntriesPerBlock
		}
		for i := int64(0); i < limit; i++ {
			binary.BigEndian.PutUint16(tableBuf[i*2:(i+1)*2], 1)
		}
		if _, err := w.Write(tableBuf); err != nil {
			return 0, 0, fmt.Errorf("write refcount block %d: %w", b, err)
		}
	}

	// Write L1 table at cluster 1.
	if _, err := w.Seek(l1TableOffset, io.SeekStart); err != nil {
		return 0, 0, fmt.Errorf("seek to L1 table: %w", err)
	}
	for c := int64(0); c < l1Clusters; c++ {
		clear(tableBuf)
		for i := int64(0); i < qcow2ClusterSize/8; i++ {
			idx := c*(qcow2ClusterSize/8) + i
			if idx >= l1Size {
				break
			}
			binary.BigEndian.PutUint64(tableBuf[i*8:(i+1)*8], l1Table[idx])
		}
		if _, err := w.Write(tableBuf); err != nil {
			return 0, 0, fmt.Errorf("write L1 table cluster %d: %w", c, err)
		}
	}

	// Write QCOW2 v3 header at cluster 0.
	if _, err := w.Seek(0, io.SeekStart); err != nil {
		return 0, 0, fmt.Errorf("seek to header: %w", err)
	}
	clear(tableBuf)
	binary.BigEndian.PutUint32(tableBuf[0:4], qcow2Magic)
	binary.BigEndian.PutUint32(tableBuf[4:8], qcow2Version)
	// [8:16] backing_file_offset = 0
	// [16:20] backing_file_size = 0
	binary.BigEndian.PutUint32(tableBuf[20:24], qcow2ClusterBits)
	binary.BigEndian.PutUint64(tableBuf[24:32], virtualSize)
	// [32:36] crypt_method = 0
	binary.BigEndian.PutUint32(tableBuf[36:40], uint32(l1Size))
	binary.BigEndian.PutUint64(tableBuf[40:48], uint64(l1TableOffset))
	binary.BigEndian.PutUint64(tableBuf[48:56], uint64(rcTableOffset))
	binary.BigEndian.PutUint32(tableBuf[56:60], uint32(rcTableClusters))
	// [60:64] nb_snapshots = 0
	// [64:72] snapshots_offset = 0
	// [72:80] incompatible_features = 0
	// [80:88] compatible_features = 0
	// [88:96] autoclear_features = 0
	binary.BigEndian.PutUint32(tableBuf[96:100], qcow2RefcountOrder)
	binary.BigEndian.PutUint32(tableBuf[100:104], qcow2HeaderSize)
	if _, err := w.Write(tableBuf); err != nil {
		return 0, 0, fmt.Errorf("write qcow2 header: %w", err)
	}

	return virtualSize, totalClusters * qcow2ClusterSize, nil
}

func isAllZeroCluster(b []byte) bool {
	if len(b) == 0 {
		return true
	}
	words := unsafe.Slice((*uint64)(unsafe.Pointer(&b[0])), len(b)/8)
	for _, w := range words {
		if w != 0 {
			return false
		}
	}
	for _, tail := range b[(len(b)/8)*8:] {
		if tail != 0 {
			return false
		}
	}
	return true
}
