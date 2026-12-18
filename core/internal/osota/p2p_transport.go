package osota

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	libp2phost "github.com/libp2p/go-libp2p/core/host"
	libp2pnetwork "github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	"github.com/zeebo/blake3"
)

const (
	// ProtocolID is multiplexed over protosd's shared go-libp2p host (Noise-encrypted).
	ProtocolID protocol.ID = "/protos/os-ota/0.0.1"

	opGetRelease byte = 1
	opGetIndex   byte = 2
	opGetChunks  byte = 3

	statusOK       byte = 0
	statusNotFound byte = 1
	statusError    byte = 2

	maxMetaFrameBytes  = 8 * 1024 * 1024 // 8 MiB max for signed release / chunk index
	maxChunkBatchCount = 512
)

// WireStats records exact wire bytes transferred during P2P delta sync.
type WireStats struct {
	RequestsSent  uint64
	ChunksFetched uint64
	WireBytesRx   uint64
	WireBytesTx   uint64
}

type fileBackedSpan struct {
	path   string
	offset uint64
	length uint32
}

// Provider serves signed OS releases, chunk indices, and verified BLAKE3 chunks
// from both the local cache Store and any indexed backing files/slots via O(1) ReadAt.
type Provider struct {
	mu      sync.RWMutex
	store   *Store
	backing map[[32]byte]fileBackedSpan

	chunksServed atomic.Uint64
	bytesServed  atomic.Uint64
}

func NewProvider(store *Store) *Provider {
	return &Provider{
		store:   store,
		backing: make(map[[32]byte]fileBackedSpan),
	}
}

func (p *Provider) Store() *Store { return p.store }

func (p *Provider) ServedStats() (chunks uint64, bytes uint64) {
	return p.chunksServed.Load(), p.bytesServed.Load()
}

// IndexBackingFile streams path with SwarmFS FastCDC and registers every chunk's
// exact offset/length for zero-duplication P2P serving via ReadAt, also saving
// the binary ChunkIndex into Store.
func (p *Provider) IndexBackingFile(path string) (entries []ChunkEntry, indexHash [32]byte, fullHash [32]byte, totalBytes uint64, err error) {
	return p.IndexBackingFileLimit(path, 0)
}

// IndexBackingFileLimit streams up to maxBytes (0 = full file) from path with
// SwarmFS FastCDC and registers every chunk's exact offset/length for zero-duplication
// P2P serving via ReadAt (used for raw OS slot block partitions whose valid EROFS+verity
// payload is smaller than the partition size).
func (p *Provider) IndexBackingFileLimit(path string, maxBytes uint64) (entries []ChunkEntry, indexHash [32]byte, fullHash [32]byte, totalBytes uint64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, [32]byte{}, [32]byte{}, 0, err
	}
	defer f.Close()

	spans := make(map[[32]byte]fileBackedSpan, 16384)
	fullHash, totalBytes, err = ChunkStream(f, maxBytes, func(e ChunkEntry, _ []byte) error {
		entries = append(entries, e)
		if _, ok := spans[e.Hash]; !ok {
			spans[e.Hash] = fileBackedSpan{path: path, offset: e.Offset, length: e.Length}
		}
		return nil
	})
	if err != nil {
		return nil, [32]byte{}, [32]byte{}, 0, err
	}

	idxBytes := EncodeChunkIndex(entries)
	indexHash, err = p.store.PutIndex(idxBytes)
	if err != nil {
		return nil, [32]byte{}, [32]byte{}, 0, err
	}

	p.mu.Lock()
	for h, sp := range spans {
		p.backing[h] = sp
	}
	p.mu.Unlock()
	return entries, indexHash, fullHash, totalBytes, nil
}

// RegisterIndexedFile maps an already-computed chunk list to a backing file path.
func (p *Provider) RegisterIndexedFile(path string, entries []ChunkEntry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, e := range entries {
		if _, ok := p.backing[e.Hash]; !ok {
			p.backing[e.Hash] = fileBackedSpan{path: path, offset: e.Offset, length: e.Length}
		}
	}
}

func (p *Provider) GetRelease(arch, version string) (SignedRelease, error) {
	return p.store.GetRelease(arch, version)
}

func (p *Provider) GetIndex(hash [32]byte) ([]byte, error) {
	return p.store.GetIndex(hash)
}

func (p *Provider) GetChunk(hash [32]byte) ([]byte, error) {
	if p.store != nil && p.store.HasChunk(hash) {
		return p.store.GetChunk(hash)
	}
	p.mu.RLock()
	span, ok := p.backing[hash]
	p.mu.RUnlock()
	if !ok {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(span.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	buf := make([]byte, span.length)
	if _, err := f.ReadAt(buf, int64(span.offset)); err != nil {
		return nil, err
	}
	if got := blake3.Sum256(buf); got != hash {
		return nil, fmt.Errorf("backing file %s chunk %x changed on disk", span.path, hash[:8])
	}
	return buf, nil
}

// HandleStream handles one inbound libp2p /protos/os-ota/0.0.1 stream.
func (p *Provider) HandleStream(_ context.Context, stream libp2pnetwork.Stream) {
	_ = stream.SetDeadline(time.Now().Add(5 * time.Minute))
	r := bufio.NewReaderSize(stream, 64*1024)
	w := bufio.NewWriterSize(stream, 256*1024)

	op, err := r.ReadByte()
	if err != nil {
		return
	}

	switch op {
	case opGetRelease:
		reqBytes, err := readFrame(r, 4096)
		if err != nil {
			_ = writeStatusFrame(w, statusError, []byte(err.Error()))
			_ = w.Flush()
			return
		}
		var req struct {
			Arch    string `json:"arch"`
			Version string `json:"version"`
		}
		if err := json.Unmarshal(reqBytes, &req); err != nil {
			_ = writeStatusFrame(w, statusError, []byte(err.Error()))
			_ = w.Flush()
			return
		}
		sr, err := p.GetRelease(req.Arch, req.Version)
		if err != nil {
			if os.IsNotExist(err) {
				_ = writeStatusFrame(w, statusNotFound, []byte("release not found"))
			} else {
				_ = writeStatusFrame(w, statusError, []byte(err.Error()))
			}
			_ = w.Flush()
			return
		}
		raw, _ := json.Marshal(sr)
		_ = writeStatusFrame(w, statusOK, raw)
		_ = w.Flush()
		p.bytesServed.Add(uint64(len(raw)))

	case opGetIndex:
		var idxHash [32]byte
		if _, err := io.ReadFull(r, idxHash[:]); err != nil {
			return
		}
		raw, err := p.GetIndex(idxHash)
		if err != nil {
			if os.IsNotExist(err) {
				_ = writeStatusFrame(w, statusNotFound, []byte("index not found"))
			} else {
				_ = writeStatusFrame(w, statusError, []byte(err.Error()))
			}
			_ = w.Flush()
			return
		}
		_ = writeStatusFrame(w, statusOK, raw)
		_ = w.Flush()
		p.bytesServed.Add(uint64(len(raw)))

	case opGetChunks:
		var count uint32
		if err := binary.Read(r, binary.LittleEndian, &count); err != nil {
			return
		}
		if count == 0 || count > maxChunkBatchCount {
			_ = writeStatusFrame(w, statusError, []byte("invalid batch count"))
			_ = w.Flush()
			return
		}
		hashes := make([][32]byte, count)
		for i := range hashes {
			if _, err := io.ReadFull(r, hashes[i][:]); err != nil {
				return
			}
		}

		// Cache open file descriptors within this batch for high sequential throughput.
		openFiles := make(map[string]*os.File)
		defer func() {
			for _, f := range openFiles {
				_ = f.Close()
			}
		}()

		for _, h := range hashes {
			data, err := p.getChunkFast(h, openFiles)
			if err != nil {
				_ = w.WriteByte(statusNotFound)
				continue
			}
			_ = w.WriteByte(statusOK)
			var lenBuf [4]byte
			binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(data)))
			_, _ = w.Write(lenBuf[:])
			_, _ = w.Write(data)
			p.chunksServed.Add(1)
			p.bytesServed.Add(uint64(len(data)))
		}
		_ = w.Flush()
	}
}

func (p *Provider) getChunkFast(hash [32]byte, openFiles map[string]*os.File) ([]byte, error) {
	if p.store != nil && p.store.HasChunk(hash) {
		return p.store.GetChunk(hash)
	}
	p.mu.RLock()
	span, ok := p.backing[hash]
	p.mu.RUnlock()
	if !ok {
		return nil, os.ErrNotExist
	}
	f, opened := openFiles[span.path]
	if !opened {
		var err error
		f, err = os.Open(span.path)
		if err != nil {
			return nil, err
		}
		openFiles[span.path] = f
	}
	buf := make([]byte, span.length)
	if _, err := f.ReadAt(buf, int64(span.offset)); err != nil {
		return nil, err
	}
	if got := blake3.Sum256(buf); got != hash {
		return nil, fmt.Errorf("backing chunk mismatch")
	}
	return buf, nil
}

// RemoteSource fetches signed OS releases, chunk indices, and missing BLAKE3 chunks.
type RemoteSource interface {
	FetchRelease(ctx context.Context, arch, version string) (SignedRelease, error)
	FetchIndex(ctx context.Context, indexHash [32]byte) ([]byte, error)
	FetchChunks(ctx context.Context, hashes [][32]byte, onChunk func(hash [32]byte, data []byte) error) error
	Stats() WireStats
}

// P2PClient fetches OS delta chunks from a remote peer over protosd's shared libp2p host.
type P2PClient struct {
	host   libp2phost.Host
	peerID peer.ID

	mu    sync.Mutex
	stats WireStats
}

func NewP2PClient(h libp2phost.Host, peerID peer.ID) *P2PClient {
	return &P2PClient{host: h, peerID: peerID}
}

func (c *P2PClient) Stats() WireStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

func (c *P2PClient) addStats(req, chunks, rx, tx uint64) {
	c.mu.Lock()
	c.stats.RequestsSent += req
	c.stats.ChunksFetched += chunks
	c.stats.WireBytesRx += rx
	c.stats.WireBytesTx += tx
	c.mu.Unlock()
}

func (c *P2PClient) FetchRelease(ctx context.Context, arch, version string) (SignedRelease, error) {
	stream, err := c.host.NewStream(ctx, c.peerID, ProtocolID)
	if err != nil {
		return SignedRelease{}, fmt.Errorf("open os-ota stream to %s: %w", c.peerID, err)
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(30 * time.Second))

	reqRaw, _ := json.Marshal(map[string]string{"arch": arch, "version": version})
	w := bufio.NewWriter(stream)
	_ = w.WriteByte(opGetRelease)
	if err := writeFrame(w, reqRaw); err != nil {
		return SignedRelease{}, err
	}
	if err := w.Flush(); err != nil {
		return SignedRelease{}, err
	}
	_ = stream.CloseWrite()

	r := bufio.NewReader(stream)
	status, payload, err := readStatusFrame(r, maxMetaFrameBytes)
	if err != nil {
		return SignedRelease{}, err
	}
	c.addStats(1, 0, uint64(len(payload)), uint64(1+4+len(reqRaw)))
	if status != statusOK {
		return SignedRelease{}, fmt.Errorf("peer %s GetRelease failed (status=%d): %s", c.peerID, status, string(payload))
	}
	var sr SignedRelease
	if err := json.Unmarshal(payload, &sr); err != nil {
		return SignedRelease{}, err
	}
	return sr, nil
}

func (c *P2PClient) FetchIndex(ctx context.Context, indexHash [32]byte) ([]byte, error) {
	stream, err := c.host.NewStream(ctx, c.peerID, ProtocolID)
	if err != nil {
		return nil, fmt.Errorf("open os-ota index stream to %s: %w", c.peerID, err)
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(60 * time.Second))

	w := bufio.NewWriter(stream)
	_ = w.WriteByte(opGetIndex)
	_, _ = w.Write(indexHash[:])
	if err := w.Flush(); err != nil {
		return nil, err
	}
	_ = stream.CloseWrite()

	r := bufio.NewReader(stream)
	status, payload, err := readStatusFrame(r, maxMetaFrameBytes)
	if err != nil {
		return nil, err
	}
	c.addStats(1, 0, uint64(len(payload)), 33)
	if status != statusOK {
		return nil, fmt.Errorf("peer %s GetIndex failed (status=%d): %s", c.peerID, status, string(payload))
	}
	if got := blake3.Sum256(payload); got != indexHash {
		return nil, fmt.Errorf("chunk index BLAKE3 mismatch from peer %s: got %x want %x", c.peerID, got[:8], indexHash[:8])
	}
	return payload, nil
}

func (c *P2PClient) FetchChunks(ctx context.Context, hashes [][32]byte, onChunk func(hash [32]byte, data []byte) error) error {
	for start := 0; start < len(hashes); start += maxChunkBatchCount {
		end := start + maxChunkBatchCount
		if end > len(hashes) {
			end = len(hashes)
		}
		batch := hashes[start:end]
		if err := c.fetchChunkBatch(ctx, batch, onChunk); err != nil {
			return err
		}
	}
	return nil
}

func (c *P2PClient) fetchChunkBatch(ctx context.Context, batch [][32]byte, onChunk func(hash [32]byte, data []byte) error) error {
	stream, err := c.host.NewStream(ctx, c.peerID, ProtocolID)
	if err != nil {
		return fmt.Errorf("open os-ota chunk stream to %s: %w", c.peerID, err)
	}
	defer stream.Close()
	_ = stream.SetDeadline(time.Now().Add(2 * time.Minute))

	w := bufio.NewWriterSize(stream, 32*1024)
	_ = w.WriteByte(opGetChunks)
	if err := binary.Write(w, binary.LittleEndian, uint32(len(batch))); err != nil {
		return err
	}
	for _, h := range batch {
		_, _ = w.Write(h[:])
	}
	if err := w.Flush(); err != nil {
		return err
	}
	_ = stream.CloseWrite()

	txBytes := uint64(1 + 4 + len(batch)*32)
	var rxBytes uint64
	var fetched uint64

	r := bufio.NewReaderSize(stream, 256*1024)
	for _, wantHash := range batch {
		st, err := r.ReadByte()
		if err != nil {
			return fmt.Errorf("read chunk status for %x: %w", wantHash[:8], err)
		}
		rxBytes++
		if st != statusOK {
			return fmt.Errorf("peer %s missing chunk %x (status=%d)", c.peerID, wantHash[:8], st)
		}
		var length uint32
		if err := binary.Read(r, binary.LittleEndian, &length); err != nil {
			return fmt.Errorf("read chunk length for %x: %w", wantHash[:8], err)
		}
		rxBytes += 4
		if length == 0 || length > CDCMaxSize {
			return fmt.Errorf("invalid chunk length %d for %x", length, wantHash[:8])
		}
		buf := make([]byte, length)
		if _, err := io.ReadFull(r, buf); err != nil {
			return fmt.Errorf("read chunk body for %x: %w", wantHash[:8], err)
		}
		rxBytes += uint64(length)
		if got := blake3.Sum256(buf); got != wantHash {
			return fmt.Errorf("peer %s returned corrupt chunk: got %x want %x", c.peerID, got[:8], wantHash[:8])
		}
		fetched++
		if onChunk != nil {
			if err := onChunk(wantHash, buf); err != nil {
				return err
			}
		}
	}
	c.addStats(1, fetched, rxBytes, txBytes)
	return nil
}

// HTTPClient provides an HTTPS/HTTP fallback RemoteSource when no P2P seeder holds a chunk.
type HTTPClient struct {
	baseURL string
	client  *http.Client
	mu      sync.Mutex
	stats   WireStats
}

func NewHTTPClient(baseURL string) *HTTPClient {
	return &HTTPClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		client:  &http.Client{Timeout: 60 * time.Second},
	}
}

func (h *HTTPClient) Stats() WireStats {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.stats
}

func (h *HTTPClient) FetchRelease(ctx context.Context, arch, version string) (SignedRelease, error) {
	if strings.TrimSpace(version) == "" {
		version = "latest"
	}
	u := fmt.Sprintf("%s/releases/%s-%s.json", h.baseURL, arch, version)
	body, err := h.get(ctx, u)
	if err != nil {
		return SignedRelease{}, err
	}
	var sr SignedRelease
	if err := json.Unmarshal(body, &sr); err != nil {
		return SignedRelease{}, err
	}
	return sr, nil
}

func (h *HTTPClient) FetchIndex(ctx context.Context, indexHash [32]byte) ([]byte, error) {
	u := fmt.Sprintf("%s/indices/%s.idx", h.baseURL, hex.EncodeToString(indexHash[:]))
	body, err := h.get(ctx, u)
	if err != nil {
		return nil, err
	}
	if got := blake3.Sum256(body); got != indexHash {
		return nil, fmt.Errorf("HTTP index BLAKE3 mismatch")
	}
	return body, nil
}

func (h *HTTPClient) FetchChunks(ctx context.Context, hashes [][32]byte, onChunk func(hash [32]byte, data []byte) error) error {
	for _, want := range hashes {
		hexHash := hex.EncodeToString(want[:])
		u := fmt.Sprintf("%s/chunks/%s/%s", h.baseURL, hexHash[:2], hexHash)
		body, err := h.get(ctx, u)
		if err != nil {
			return err
		}
		if got := blake3.Sum256(body); got != want {
			return fmt.Errorf("HTTP chunk %s BLAKE3 mismatch", hexHash[:16])
		}
		h.mu.Lock()
		h.stats.ChunksFetched++
		h.mu.Unlock()
		if onChunk != nil {
			if err := onChunk(want, body); err != nil {
				return err
			}
		}
	}
	return nil
}

func (h *HTTPClient) get(ctx context.Context, urlStr string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, urlStr, nil)
	if err != nil {
		return nil, err
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: HTTP %d", urlStr, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxMetaFrameBytes))
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.stats.RequestsSent++
	h.stats.WireBytesRx += uint64(len(body))
	h.mu.Unlock()
	return body, nil
}

func writeFrame(w io.Writer, data []byte) error {
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(data)))
	if _, err := w.Write(lenBuf[:]); err != nil {
		return err
	}
	_, err := w.Write(data)
	return err
}

func readFrame(r io.Reader, maxLen uint32) ([]byte, error) {
	var length uint32
	if err := binary.Read(r, binary.LittleEndian, &length); err != nil {
		return nil, err
	}
	if length > maxLen {
		return nil, fmt.Errorf("frame length %d exceeds max %d", length, maxLen)
	}
	buf := make([]byte, length)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func writeStatusFrame(w *bufio.Writer, status byte, payload []byte) error {
	if err := w.WriteByte(status); err != nil {
		return err
	}
	return writeFrame(w, payload)
}

func readStatusFrame(r *bufio.Reader, maxLen uint32) (byte, []byte, error) {
	st, err := r.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	payload, err := readFrame(r, maxLen)
	if err != nil {
		return 0, nil, err
	}
	return st, payload, nil
}
