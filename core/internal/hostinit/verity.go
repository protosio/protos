package hostinit

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
)

// VerityParams describes a dm-verity version 1 SHA-256 hash tree appended immediately
// after the data blocks (--no-superblock layout).
type VerityParams struct {
	DataBlocks     uint64
	DataBlockSize  uint32
	HashBlockSize  uint32
	HashStartBlock uint64
	Salt           []byte
	RootHash       []byte
}

// BuildVerityHashTree computes the Linux dm-verity version 1 SHA-256 Merkle tree
// for data blocks read from r. It returns the root hash and the serialized hash tree
// blocks ordered from root level (level N-1) down to leaf level (level 0), matching
// `veritysetup format --format=1 --no-superblock --hash=sha256`.
func BuildVerityHashTree(r io.ReaderAt, dataBlocks uint64, dataBlockSize, hashBlockSize uint32, salt []byte) (rootHash []byte, treeBytes []byte, err error) {
	if dataBlocks == 0 {
		return nil, nil, fmt.Errorf("dataBlocks must be > 0")
	}
	if dataBlockSize == 0 || dataBlockSize%512 != 0 {
		return nil, nil, fmt.Errorf("invalid dataBlockSize %d", dataBlockSize)
	}
	if hashBlockSize == 0 || hashBlockSize%sha256.Size != 0 {
		return nil, nil, fmt.Errorf("invalid hashBlockSize %d", hashBlockSize)
	}

	hashesPerBlock := uint64(hashBlockSize / sha256.Size)
	if hashesPerBlock < 2 {
		return nil, nil, fmt.Errorf("hashBlockSize %d too small", hashBlockSize)
	}

	// Build leaf level (level 0): hashes of all data blocks.
	level0Blocks := ceilDiv(dataBlocks, hashesPerBlock)
	level0 := make([]byte, level0Blocks*uint64(hashBlockSize))
	dataBuf := make([]byte, dataBlockSize)
	for i := uint64(0); i < dataBlocks; i++ {
		if _, err := r.ReadAt(dataBuf, int64(i)*int64(dataBlockSize)); err != nil {
			return nil, nil, fmt.Errorf("read data block %d: %w", i, err)
		}
		digest := verityHashBlock(salt, dataBuf)
		copy(level0[i*sha256.Size:], digest[:])
	}

	levels := [][]byte{level0}
	cur := level0
	for uint64(len(cur))/uint64(hashBlockSize) > 1 {
		curBlocks := uint64(len(cur)) / uint64(hashBlockSize)
		nextBlocks := ceilDiv(curBlocks, hashesPerBlock)
		next := make([]byte, nextBlocks*uint64(hashBlockSize))
		for i := uint64(0); i < curBlocks; i++ {
			blk := cur[i*uint64(hashBlockSize) : (i+1)*uint64(hashBlockSize)]
			digest := verityHashBlock(salt, blk)
			copy(next[i*sha256.Size:], digest[:])
		}
		levels = append(levels, next)
		cur = next
	}

	// Root hash is the hash of the single top-level block (len(cur) == hashBlockSize).
	rootDigest := verityHashBlock(salt, cur)

	// Serialize levels from top (root block) down to bottom (leaf hashes) to match
	// Linux kernel dm-verity level layout.
	var total int
	for _, lv := range levels {
		total += len(lv)
	}
	out := make([]byte, 0, total)
	for i := len(levels) - 1; i >= 0; i-- {
		out = append(out, levels[i]...)
	}
	return rootDigest[:], out, nil
}

// VerifyVerityImage reads data + appended hash tree from r and verifies that:
//  1. Computing the Merkle tree over [0, DataBlocks*DataBlockSize) yields RootHash.
//  2. The hash tree stored at HashStartBlock*HashBlockSize matches the computed tree byte-for-byte.
func VerifyVerityImage(r io.ReaderAt, params VerityParams) error {
	if len(params.RootHash) != sha256.Size {
		return fmt.Errorf("invalid verity root hash length %d", len(params.RootHash))
	}
	computedRoot, computedTree, err := BuildVerityHashTree(
		r,
		params.DataBlocks,
		params.DataBlockSize,
		params.HashBlockSize,
		params.Salt,
	)
	if err != nil {
		return err
	}
	if !bytes.Equal(computedRoot, params.RootHash) {
		return fmt.Errorf(
			"dm-verity root hash mismatch: computed %s, expected %s",
			hex.EncodeToString(computedRoot),
			hex.EncodeToString(params.RootHash),
		)
	}

	hashOffset := int64(params.HashStartBlock) * int64(params.HashBlockSize)
	storedTree := make([]byte, len(computedTree))
	if _, err := r.ReadAt(storedTree, hashOffset); err != nil {
		return fmt.Errorf("read stored verity hash tree at offset %d: %w", hashOffset, err)
	}
	if !bytes.Equal(storedTree, computedTree) {
		return fmt.Errorf("stored dm-verity hash tree does not match computed tree")
	}
	return nil
}

func verityHashBlock(salt, block []byte) [sha256.Size]byte {
	h := sha256.New()
	if len(salt) > 0 {
		h.Write(salt)
	}
	h.Write(block)
	var sum [sha256.Size]byte
	h.Sum(sum[:0])
	return sum
}

func ceilDiv(a, b uint64) uint64 {
	return (a + b - 1) / b
}
