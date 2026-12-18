package osota

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zeebo/blake3"
)

// CopySpan represents a contiguous range copied locally from the active slot into the inactive slot.
type CopySpan struct {
	SrcOffset uint64
	DstOffset uint64
	Length    uint64
}

// DeltaOp describes one ordered operation needed to materialize the target slot image.
type DeltaOp struct {
	IsLocalCopy bool
	Copy        CopySpan
	Chunk       ChunkEntry
}

// DeltaPlan summarizes which chunks are reused locally from the active slot vs fetched remotely.
type DeltaPlan struct {
	Ops             []DeltaOp
	MissingHashes   [][32]byte
	TotalBytes      uint64
	LocalReuseBytes uint64
	FetchBytes      uint64
}

// DeltaPercent returns the percentage of total image bytes that must be fetched over the network.
func (p DeltaPlan) DeltaPercent() float64 {
	if p.TotalBytes == 0 {
		return 0
	}
	return (float64(p.FetchBytes) * 100.0) / float64(p.TotalBytes)
}

// ComputeDeltaPlan diffs targetChunks against localIndex (active slot) and optional cachedStore,
// coalescing adjacent CopyFromActive ranges for fast sequential local disk writes.
func ComputeDeltaPlan(targetChunks []ChunkEntry, localIndex map[[32]byte]LocalSpan, cachedHas func([32]byte) bool) DeltaPlan {
	plan := DeltaPlan{
		Ops: make([]DeltaOp, 0, len(targetChunks)),
	}
	missingSeen := make(map[[32]byte]struct{})

	for _, chunk := range targetChunks {
		plan.TotalBytes += uint64(chunk.Length)

		if span, ok := localIndex[chunk.Hash]; ok && span.Length == chunk.Length {
			plan.LocalReuseBytes += uint64(chunk.Length)
			// Coalesce contiguous local spans into one CopyFromActive op.
			if n := len(plan.Ops); n > 0 && plan.Ops[n-1].IsLocalCopy {
				prev := &plan.Ops[n-1].Copy
				if prev.SrcOffset+prev.Length == span.Offset && prev.DstOffset+prev.Length == chunk.Offset {
					prev.Length += uint64(chunk.Length)
					continue
				}
			}
			plan.Ops = append(plan.Ops, DeltaOp{
				IsLocalCopy: true,
				Copy: CopySpan{
					SrcOffset: span.Offset,
					DstOffset: chunk.Offset,
					Length:    uint64(chunk.Length),
				},
			})
			continue
		}

		plan.Ops = append(plan.Ops, DeltaOp{
			IsLocalCopy: false,
			Chunk:       chunk,
		})
		if cachedHas != nil && cachedHas(chunk.Hash) {
			continue
		}
		if _, seen := missingSeen[chunk.Hash]; !seen {
			missingSeen[chunk.Hash] = struct{}{}
			plan.MissingHashes = append(plan.MissingHashes, chunk.Hash)
			plan.FetchBytes += uint64(chunk.Length)
		}
	}
	return plan
}

// Store is the local content-addressed BLAKE3 chunk and signed release cache
// under /state/os-ota (or a seeder directory), allowing every updated node to
// immediately seed OS delta chunks to peers over libp2p.
type Store struct {
	mu          sync.Mutex
	root        string
	chunksDir   string
	indicesDir  string
	releasesDir string
	ukisDir     string
}

func NewStore(root string) (*Store, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("osota store root is empty")
	}
	s := &Store{
		root:        root,
		chunksDir:   filepath.Join(root, "chunks"),
		indicesDir:  filepath.Join(root, "indices"),
		releasesDir: filepath.Join(root, "releases"),
		ukisDir:     filepath.Join(root, "ukis"),
	}
	for _, d := range []string{s.chunksDir, s.indicesDir, s.releasesDir, s.ukisDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return nil, fmt.Errorf("mkdir %s: %w", d, err)
		}
	}
	return s, nil
}

func (s *Store) chunkPath(hash [32]byte) string {
	h := hex.EncodeToString(hash[:])
	return filepath.Join(s.chunksDir, h[:2], h)
}

func (s *Store) indexPath(hash [32]byte) string {
	return filepath.Join(s.indicesDir, hex.EncodeToString(hash[:])+".idx")
}

func (s *Store) releasePath(arch, version string) string {
	return filepath.Join(s.releasesDir, fmt.Sprintf("%s-%s.json", arch, version))
}

func (s *Store) UKIPath(arch, version string) string {
	return filepath.Join(s.ukisDir, fmt.Sprintf("%s-%s.efi", strings.TrimSpace(arch), strings.TrimSpace(version)))
}

// PutUKI atomically persists a verified UKI binary under ukis/<arch>-<version>.efi
// so an upgraded node can immediately re-seed its active release to peers after reboot
// without remounting PROTOS-ESP.
func (s *Store) PutUKI(arch, version string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.ukisDir, 0755); err != nil {
		return err
	}
	p := s.UKIPath(arch, version)
	tmp := fmt.Sprintf("%s.tmp.%d", p, os.Getpid())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func (s *Store) HasChunk(hash [32]byte) bool {
	st, err := os.Stat(s.chunkPath(hash))
	return err == nil && st.Mode().IsRegular()
}

func (s *Store) PutChunk(expectedHash [32]byte, data []byte) error {
	got := blake3.Sum256(data)
	if got != expectedHash {
		return fmt.Errorf("chunk BLAKE3 mismatch: got %x want %x", got[:8], expectedHash[:8])
	}
	p := s.chunkPath(expectedHash)
	if _, err := os.Stat(p); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp.%d", p, os.Getpid())
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (s *Store) GetChunk(hash [32]byte) ([]byte, error) {
	data, err := os.ReadFile(s.chunkPath(hash))
	if err != nil {
		return nil, err
	}
	if got := blake3.Sum256(data); got != hash {
		return nil, fmt.Errorf("corrupt cached chunk %x", hash[:8])
	}
	return data, nil
}

func (s *Store) PutIndex(raw []byte) ([32]byte, error) {
	h := blake3.Sum256(raw)
	p := s.indexPath(h)
	tmp := fmt.Sprintf("%s.tmp.%d", p, os.Getpid())
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return [32]byte{}, err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return [32]byte{}, err
	}
	return h, nil
}

func (s *Store) PutVerifiedIndex(expected [32]byte, raw []byte) error {
	if got := blake3.Sum256(raw); got != expected {
		return fmt.Errorf("chunk index BLAKE3 mismatch: got %x want %x", got[:8], expected[:8])
	}
	_, err := s.PutIndex(raw)
	return err
}

func (s *Store) GetIndex(hash [32]byte) ([]byte, error) {
	raw, err := os.ReadFile(s.indexPath(hash))
	if err != nil {
		return nil, err
	}
	if got := blake3.Sum256(raw); got != hash {
		return nil, fmt.Errorf("corrupt cached index %x", hash[:8])
	}
	return raw, nil
}

func (s *Store) PutRelease(sr SignedRelease) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := json.MarshalIndent(sr, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	p := s.releasePath(sr.Manifest.Arch, sr.Manifest.Version)
	tmp := fmt.Sprintf("%s.tmp.%d", p, os.Getpid())
	if err := os.WriteFile(tmp, raw, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// Also update per-arch latest pointer.
	latestPath := s.releasePath(sr.Manifest.Arch, "latest")
	_ = os.WriteFile(latestPath, raw, 0644)
	return nil
}

func (s *Store) GetRelease(arch, version string) (SignedRelease, error) {
	if strings.TrimSpace(version) == "" {
		version = "latest"
	}
	raw, err := os.ReadFile(s.releasePath(arch, version))
	if err != nil {
		return SignedRelease{}, err
	}
	var sr SignedRelease
	if err := json.Unmarshal(raw, &sr); err != nil {
		return SignedRelease{}, err
	}
	return sr, nil
}

// IngestFile chunks a slot image or UKI into Store and returns its ChunkEntries,
// binary index hash, full-file BLAKE3 hash, and total byte size.
func (s *Store) IngestFile(path string) (entries []ChunkEntry, indexHash [32]byte, fullHash [32]byte, totalBytes uint64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, [32]byte{}, [32]byte{}, 0, err
	}
	defer f.Close()

	return s.IngestReader(f)
}

func (s *Store) IngestReader(r io.Reader) (entries []ChunkEntry, indexHash [32]byte, fullHash [32]byte, totalBytes uint64, err error) {
	fullHash, totalBytes, err = ChunkStream(r, 0, func(e ChunkEntry, data []byte) error {
		entries = append(entries, e)
		return s.PutChunk(e.Hash, data)
	})
	if err != nil {
		return nil, [32]byte{}, [32]byte{}, 0, err
	}
	idxBytes := EncodeChunkIndex(entries)
	indexHash, err = s.PutIndex(idxBytes)
	if err != nil {
		return nil, [32]byte{}, [32]byte{}, 0, err
	}
	return entries, indexHash, fullHash, totalBytes, nil
}
