package runtime

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/protosio/protos/internal/imageregistry"
)

const (
	mediaTypeDockerManifestList = "application/vnd.docker.distribution.manifest.list.v2+json"
	mediaTypeDockerManifestV2   = "application/vnd.docker.distribution.manifest.v2+json"
	mediaTypeDockerConfigV1     = "application/vnd.docker.container.image.v1+json"
	mediaTypeWasmLayer          = "application/vnd.wasm.content.layer.v1+wasm"
	mediaTypeWasmBinary         = "application/wasm"
	mediaTypeWasmConfig         = "application/vnd.wasm.config.v1+json"
)

// ImageRecord is the atomic JSON metadata record stored at <stateRoot>/images/<hash>.json.
type ImageRecord struct {
	Ref        string             `json:"ref"`
	Kind       string             `json:"kind"` // "oci" or "wasm"
	Target     ocispec.Descriptor `json:"target"`
	Labels     map[string]string  `json:"labels,omitempty"`
	CreatedAt  time.Time          `json:"created_at"`
	WasmDigest string             `json:"wasm_digest,omitempty"`
}

// ContentStore manages content-addressed OCI/Wasm blobs, image refs, and unpacked
// read-only Btrfs layer subvolumes directly on disk without containerd or BoltDB.
type ContentStore struct {
	mu        sync.Mutex
	root      string
	blobsDir  string
	imagesDir string
	layersDir string
}

func NewContentStore(root string) (*ContentStore, error) {
	if strings.TrimSpace(root) == "" {
		return nil, fmt.Errorf("content store root is empty")
	}
	cs := &ContentStore{
		root:      root,
		blobsDir:  filepath.Join(root, "blobs", "sha256"),
		imagesDir: filepath.Join(root, "images"),
		layersDir: filepath.Join(root, "layers"),
	}
	for _, d := range []string{cs.blobsDir, cs.imagesDir, cs.layersDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return nil, fmt.Errorf("mkdir %s: %w", d, err)
		}
	}
	return cs, nil
}

func (cs *ContentStore) BlobPath(dgst digest.Digest) (string, error) {
	if err := dgst.Validate(); err != nil {
		return "", fmt.Errorf("invalid digest %q: %w", dgst, err)
	}
	if dgst.Algorithm() != digest.SHA256 {
		return "", fmt.Errorf("unsupported digest algorithm %q (expected sha256)", dgst.Algorithm())
	}
	return filepath.Join(cs.blobsDir, dgst.Encoded()), nil
}

func (cs *ContentStore) HasBlob(dgst digest.Digest, expectedSize int64) bool {
	p, err := cs.BlobPath(dgst)
	if err != nil {
		return false
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return false
	}
	if expectedSize > 0 && st.Size() != expectedSize {
		return false
	}
	return true
}

type fileBlobReader struct {
	*os.File
	size int64
}

func (r *fileBlobReader) Size() int64 { return r.size }

func (cs *ContentStore) OpenBlob(dgst digest.Digest) (imageregistry.ImageBlobReader, error) {
	p, err := cs.BlobPath(dgst)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &fileBlobReader{File: f, size: st.Size()}, nil
}

func (cs *ContentStore) ReadBlobBytes(dgst digest.Digest) ([]byte, error) {
	p, err := cs.BlobPath(dgst)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(p)
}

func (cs *ContentStore) VerifyBlob(dgst digest.Digest, expectedSize int64) error {
	p, err := cs.BlobPath(dgst)
	if err != nil {
		return err
	}
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return err
	}
	if expectedSize > 0 && st.Size() != expectedSize {
		return fmt.Errorf("blob %s size=%d, want %d", dgst, st.Size(), expectedSize)
	}
	v := dgst.Verifier()
	if _, err := io.Copy(v, f); err != nil {
		return err
	}
	if !v.Verified() {
		return fmt.Errorf("blob %s digest verification failed", dgst)
	}
	return nil
}

// WriteBlob streams r into a temp file, hashes SHA-256, verifies expected digest/size if provided,
// and atomically places the blob at blobs/sha256/<hex> (mode 0644 so unprivileged wasmtime can read it).
func (cs *ContentStore) WriteBlob(r io.Reader, expected digest.Digest, expectedSize int64) (digest.Digest, int64, error) {
	tmpFile, err := os.CreateTemp(cs.blobsDir, ".ingest-*")
	if err != nil {
		return "", 0, err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmpFile, h), r)
	if closeErr := tmpFile.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return "", 0, err
	}
	if expectedSize > 0 && n != expectedSize {
		return "", 0, fmt.Errorf("blob size mismatch: got %d, want %d", n, expectedSize)
	}
	got := digest.NewDigestFromBytes(digest.SHA256, h.Sum(nil))
	if expected != "" && got != expected {
		return "", 0, fmt.Errorf("blob digest mismatch: got %s, want %s", got, expected)
	}
	if err := os.Chmod(tmpPath, 0644); err != nil {
		return "", 0, err
	}
	finalPath, err := cs.BlobPath(got)
	if err != nil {
		return "", 0, err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return "", 0, err
	}
	cleanup = false
	return got, n, nil
}

func (cs *ContentStore) PutBlobBytes(data []byte) (digest.Digest, error) {
	dgst, _, err := cs.WriteBlob(bytes.NewReader(data), "", int64(len(data)))
	return dgst, err
}

func (cs *ContentStore) imageRecordPath(ref string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(ref)))
	return filepath.Join(cs.imagesDir, hex.EncodeToString(sum[:])+".json")
}

func (cs *ContentStore) PutImage(rec ImageRecord) error {
	rec.Ref = strings.TrimSpace(rec.Ref)
	if rec.Ref == "" {
		return fmt.Errorf("image ref is empty")
	}
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return WriteJSONAtomic(cs.imageRecordPath(rec.Ref), rec, 0644)
}

func (cs *ContentStore) GetImage(ref string) (ImageRecord, bool, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ImageRecord{}, false, nil
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	raw, err := os.ReadFile(cs.imageRecordPath(ref))
	if err != nil {
		if os.IsNotExist(err) {
			return ImageRecord{}, false, nil
		}
		return ImageRecord{}, false, err
	}
	var rec ImageRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return ImageRecord{}, false, err
	}
	return rec, true, nil
}

func (cs *ContentStore) ListImages() ([]ImageRecord, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	entries, err := os.ReadDir(cs.imagesDir)
	if err != nil {
		return nil, err
	}
	out := make([]ImageRecord, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(cs.imagesDir, e.Name()))
		if err != nil {
			continue
		}
		var rec ImageRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

func (cs *ContentStore) DeleteImage(ref string) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	err := os.Remove(cs.imageRecordPath(ref))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// ResolvedImage holds the resolved platform manifest and config for an image ref.
type ResolvedImage struct {
	Record     ImageRecord
	Manifest   ocispec.Manifest
	ManifestD  ocispec.Descriptor
	Config     ocispec.Image
	Kind       string // "oci" or "wasm"
	WasmDigest digest.Digest
}

// ResolveImage resolves an ImageRecord's target (whether OCI index or single manifest)
// for the requested OS/Arch (defaulting to linux/runtime.GOARCH).
func (cs *ContentStore) ResolveImage(rec ImageRecord, targetOS, targetArch string) (ResolvedImage, error) {
	if targetOS == "" {
		targetOS = "linux"
	}
	if targetArch == "" {
		targetArch = stdruntime.GOARCH
	}
	manifestDesc, manifest, err := cs.resolveManifest(rec.Target, targetOS, targetArch)
	if err != nil {
		return ResolvedImage{}, err
	}

	kind := rec.Kind
	var wasmDigest digest.Digest
	for _, layer := range manifest.Layers {
		if isWasmMediaType(layer.MediaType) {
			kind = SandboxKindWasm
			wasmDigest = layer.Digest
			break
		}
	}
	if isWasmMediaType(manifest.Config.MediaType) {
		kind = SandboxKindWasm
	}
	if kind == "" {
		kind = SandboxKindOCI
	}
	if wasmDigest == "" && rec.WasmDigest != "" {
		if d, err := digest.Parse(rec.WasmDigest); err == nil {
			wasmDigest = d
		}
	}

	var imgCfg ocispec.Image
	if manifest.Config.Digest != "" {
		if cfgBytes, err := cs.ReadBlobBytes(manifest.Config.Digest); err == nil {
			_ = json.Unmarshal(cfgBytes, &imgCfg)
		}
	}

	return ResolvedImage{
		Record:     rec,
		Manifest:   manifest,
		ManifestD:  manifestDesc,
		Config:     imgCfg,
		Kind:       kind,
		WasmDigest: wasmDigest,
	}, nil
}

func (cs *ContentStore) resolveManifest(target ocispec.Descriptor, targetOS, targetArch string) (ocispec.Descriptor, ocispec.Manifest, error) {
	raw, err := cs.ReadBlobBytes(target.Digest)
	if err != nil {
		return ocispec.Descriptor{}, ocispec.Manifest{}, fmt.Errorf("read target %s: %w", target.Digest, err)
	}
	mt := strings.TrimSpace(target.MediaType)
	if mt == ocispec.MediaTypeImageIndex || mt == mediaTypeDockerManifestList || isIndexJSON(raw) {
		var idx ocispec.Index
		if err := json.Unmarshal(raw, &idx); err != nil {
			return ocispec.Descriptor{}, ocispec.Manifest{}, fmt.Errorf("parse image index %s: %w", target.Digest, err)
		}
		var fallback *ocispec.Descriptor
		for i := range idx.Manifests {
			m := &idx.Manifests[i]
			if m.Platform != nil {
				if m.Platform.OS == "wasi" || m.Platform.Architecture == "wasm" {
					return cs.resolveManifest(*m, targetOS, targetArch)
				}
				if m.Platform.OS == targetOS && m.Platform.Architecture == targetArch {
					return cs.resolveManifest(*m, targetOS, targetArch)
				}
				if fallback == nil && (m.Platform.OS == "" || m.Platform.OS == targetOS) {
					fallback = m
				}
			} else if fallback == nil {
				fallback = m
			}
		}
		if fallback != nil {
			return cs.resolveManifest(*fallback, targetOS, targetArch)
		}
		return ocispec.Descriptor{}, ocispec.Manifest{}, fmt.Errorf("no manifest matching %s/%s in index %s", targetOS, targetArch, target.Digest)
	}

	var mf ocispec.Manifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		return ocispec.Descriptor{}, ocispec.Manifest{}, fmt.Errorf("parse image manifest %s: %w", target.Digest, err)
	}
	if mf.Config.Digest == "" && len(mf.Layers) == 0 {
		return ocispec.Descriptor{}, ocispec.Manifest{}, fmt.Errorf("manifest %s has neither config nor layers", target.Digest)
	}
	return target, mf, nil
}

// WalkDescriptors returns all descriptors needed for target on targetOS/targetArch.
func (cs *ContentStore) WalkDescriptors(target ocispec.Descriptor, targetOS, targetArch string) ([]imageregistry.Descriptor, error) {
	if targetOS == "" {
		targetOS = "linux"
	}
	if targetArch == "" {
		targetArch = stdruntime.GOARCH
	}
	seen := map[string]struct{}{}
	out := make([]imageregistry.Descriptor, 0, 8)
	add := func(d ocispec.Descriptor) {
		key := d.Digest.String()
		if key == "" {
			return
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		if d.Size <= 0 {
			if p, err := cs.BlobPath(d.Digest); err == nil {
				if st, err := os.Stat(p); err == nil {
					d.Size = st.Size()
				}
			}
		}
		out = append(out, descriptorFromOCI(d))
	}

	add(target)
	manifestDesc, mf, err := cs.resolveManifest(target, targetOS, targetArch)
	if err != nil {
		return nil, err
	}
	add(manifestDesc)
	if mf.Config.Digest != "" {
		add(mf.Config)
	}
	for _, layer := range mf.Layers {
		add(layer)
	}
	return out, nil
}

// LoadArchive imports an OCI layout tarball, a Docker save tarball, or a raw .wasm binary
// directly into ContentStore.
func (cs *ContentStore) LoadArchive(archivePath string, imageRef string) (ImageRecord, error) {
	archivePath = strings.TrimSpace(archivePath)
	if archivePath == "" {
		return ImageRecord{}, fmt.Errorf("archive path is empty")
	}
	f, err := os.Open(archivePath)
	if err != nil {
		return ImageRecord{}, err
	}
	defer f.Close()

	var magic [4]byte
	n, err := io.ReadFull(f, magic[:])
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return ImageRecord{}, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return ImageRecord{}, err
	}

	// Raw WebAssembly binary/component ("\x00asm")
	if n == 4 && magic == [4]byte{0x00, 'a', 's', 'm'} {
		return cs.loadRawWasm(f, archivePath, imageRef)
	}

	r, closeFn, err := openDecompressedStream(f, magic[:n])
	if err != nil {
		return ImageRecord{}, err
	}
	defer closeFn()

	tmpDir, err := os.MkdirTemp(cs.root, ".archive-*")
	if err != nil {
		return ImageRecord{}, err
	}
	defer os.RemoveAll(tmpDir)

	// Safely unpack archive metadata/blobs into a staging directory.
	if err := extractArchiveFiles(r, tmpDir); err != nil {
		return ImageRecord{}, fmt.Errorf("extract image archive %s: %w", archivePath, err)
	}

	// Detect OCI image layout vs Docker save archive.
	if fileExistsRegular(filepath.Join(tmpDir, "oci-layout")) && fileExistsRegular(filepath.Join(tmpDir, "index.json")) {
		return cs.ingestOCILayout(tmpDir, imageRef)
	}
	if fileExistsRegular(filepath.Join(tmpDir, "manifest.json")) {
		return cs.ingestDockerSave(tmpDir, imageRef)
	}
	return ImageRecord{}, fmt.Errorf("unsupported archive format %s: missing oci-layout/index.json or manifest.json", archivePath)
}

func (cs *ContentStore) loadRawWasm(r io.Reader, srcPath string, imageRef string) (ImageRecord, error) {
	wasmDigest, wasmSize, err := cs.WriteBlob(r, "", 0)
	if err != nil {
		return ImageRecord{}, fmt.Errorf("store wasm blob: %w", err)
	}
	if strings.TrimSpace(imageRef) == "" {
		imageRef = "local/" + strings.TrimSuffix(filepath.Base(srcPath), filepath.Ext(srcPath)) + ":latest"
	}

	cfg := ocispec.Image{
		Platform: ocispec.Platform{OS: "wasi", Architecture: "wasm"},
		RootFS: ocispec.RootFS{
			Type:    "layers",
			DiffIDs: []digest.Digest{wasmDigest},
		},
	}
	cfgBytes, err := json.Marshal(cfg)
	if err != nil {
		return ImageRecord{}, err
	}
	cfgDigest, err := cs.PutBlobBytes(cfgBytes)
	if err != nil {
		return ImageRecord{}, err
	}

	mf := ocispec.Manifest{
		MediaType: ocispec.MediaTypeImageManifest,
		Config: ocispec.Descriptor{
			MediaType: mediaTypeWasmConfig,
			Digest:    cfgDigest,
			Size:      int64(len(cfgBytes)),
		},
		Layers: []ocispec.Descriptor{{
			MediaType: mediaTypeWasmBinary,
			Digest:    wasmDigest,
			Size:      wasmSize,
		}},
	}
	mf.SchemaVersion = 2
	mfBytes, err := json.Marshal(mf)
	if err != nil {
		return ImageRecord{}, err
	}
	mfDigest, err := cs.PutBlobBytes(mfBytes)
	if err != nil {
		return ImageRecord{}, err
	}

	rec := ImageRecord{
		Ref:  imageRef,
		Kind: SandboxKindWasm,
		Target: ocispec.Descriptor{
			MediaType: ocispec.MediaTypeImageManifest,
			Digest:    mfDigest,
			Size:      int64(len(mfBytes)),
		},
		Labels: map[string]string{
			imageregistry.SourceLabel: imageregistry.SourceLocalTar,
			"protos.io/runtime.kind":  SandboxKindWasm,
		},
		CreatedAt:  time.Now().UTC(),
		WasmDigest: wasmDigest.String(),
	}
	if err := cs.PutImage(rec); err != nil {
		return ImageRecord{}, err
	}
	return rec, nil
}

func (cs *ContentStore) ingestOCILayout(layoutDir string, imageRef string) (ImageRecord, error) {
	blobsRoot := filepath.Join(layoutDir, "blobs", "sha256")
	if entries, err := os.ReadDir(blobsRoot); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			expected := digest.NewDigestFromEncoded(digest.SHA256, e.Name())
			if err := expected.Validate(); err != nil {
				continue
			}
			f, err := os.Open(filepath.Join(blobsRoot, e.Name()))
			if err != nil {
				return ImageRecord{}, err
			}
			_, _, wErr := cs.WriteBlob(f, expected, 0)
			_ = f.Close()
			if wErr != nil {
				return ImageRecord{}, fmt.Errorf("ingest OCI blob %s: %w", expected, wErr)
			}
		}
	}

	indexRaw, err := os.ReadFile(filepath.Join(layoutDir, "index.json"))
	if err != nil {
		return ImageRecord{}, err
	}
	var idx ocispec.Index
	if err := json.Unmarshal(indexRaw, &idx); err != nil {
		return ImageRecord{}, fmt.Errorf("parse OCI index.json: %w", err)
	}
	if len(idx.Manifests) == 0 {
		return ImageRecord{}, fmt.Errorf("OCI archive index.json has no manifests")
	}

	chosen := idx.Manifests[0]
	if strings.TrimSpace(imageRef) == "" {
		if refName := strings.TrimSpace(chosen.Annotations[ocispec.AnnotationRefName]); refName != "" {
			imageRef = refName
		}
	}
	if strings.TrimSpace(imageRef) == "" {
		return ImageRecord{}, fmt.Errorf("OCI archive did not specify an image ref; pass --ref")
	}

	rec := ImageRecord{
		Ref:    imageRef,
		Target: chosen,
		Labels: map[string]string{
			imageregistry.SourceLabel: imageregistry.SourceLocalTar,
		},
		CreatedAt: time.Now().UTC(),
	}
	resolved, err := cs.ResolveImage(rec, "linux", stdruntime.GOARCH)
	if err != nil {
		return ImageRecord{}, err
	}
	rec.Kind = resolved.Kind
	if resolved.WasmDigest != "" {
		rec.WasmDigest = resolved.WasmDigest.String()
	}
	if err := cs.PutImage(rec); err != nil {
		return ImageRecord{}, err
	}
	return rec, nil
}

type dockerSaveManifestEntry struct {
	Config   string   `json:"Config"`
	RepoTags []string `json:"RepoTags"`
	Layers   []string `json:"Layers"`
}

func (cs *ContentStore) ingestDockerSave(saveDir string, imageRef string) (ImageRecord, error) {
	raw, err := os.ReadFile(filepath.Join(saveDir, "manifest.json"))
	if err != nil {
		return ImageRecord{}, err
	}
	var entries []dockerSaveManifestEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return ImageRecord{}, fmt.Errorf("parse docker manifest.json: %w", err)
	}
	if len(entries) == 0 {
		return ImageRecord{}, fmt.Errorf("docker archive manifest.json is empty")
	}
	entry := entries[0]
	if strings.TrimSpace(imageRef) == "" && len(entry.RepoTags) > 0 {
		imageRef = strings.TrimSpace(entry.RepoTags[0])
	}
	if strings.TrimSpace(imageRef) == "" {
		return ImageRecord{}, fmt.Errorf("docker archive has no RepoTags; pass --ref")
	}

	cfgPath, err := safeJoinUnder(saveDir, entry.Config)
	if err != nil {
		return ImageRecord{}, fmt.Errorf("invalid config path in docker manifest: %w", err)
	}
	cfgBytes, err := os.ReadFile(cfgPath)
	if err != nil {
		return ImageRecord{}, fmt.Errorf("read docker config %s: %w", entry.Config, err)
	}
	cfgDigest, err := cs.PutBlobBytes(cfgBytes)
	if err != nil {
		return ImageRecord{}, err
	}

	layers := make([]ocispec.Descriptor, 0, len(entry.Layers))
	for _, layerRel := range entry.Layers {
		lp, err := safeJoinUnder(saveDir, layerRel)
		if err != nil {
			return ImageRecord{}, fmt.Errorf("invalid layer path %q: %w", layerRel, err)
		}
		lf, err := os.Open(lp)
		if err != nil {
			return ImageRecord{}, fmt.Errorf("open docker layer %s: %w", layerRel, err)
		}
		var hdr [4]byte
		hn, _ := io.ReadFull(lf, hdr[:])
		_, _ = lf.Seek(0, io.SeekStart)
		layerDigest, layerSize, wErr := cs.WriteBlob(lf, "", 0)
		_ = lf.Close()
		if wErr != nil {
			return ImageRecord{}, fmt.Errorf("store docker layer %s: %w", layerRel, wErr)
		}
		mt := ocispec.MediaTypeImageLayer
		if hn >= 2 && hdr[0] == 0x1f && hdr[1] == 0x8b {
			mt = ocispec.MediaTypeImageLayerGzip
		} else if hn == 4 && hdr == [4]byte{0x28, 0xb5, 0x2f, 0xfd} {
			mt = ocispec.MediaTypeImageLayerZstd
		}
		layers = append(layers, ocispec.Descriptor{
			MediaType: mt,
			Digest:    layerDigest,
			Size:      layerSize,
		})
	}

	mf := ocispec.Manifest{
		MediaType: ocispec.MediaTypeImageManifest,
		Config: ocispec.Descriptor{
			MediaType: ocispec.MediaTypeImageConfig,
			Digest:    cfgDigest,
			Size:      int64(len(cfgBytes)),
		},
		Layers: layers,
	}
	mf.SchemaVersion = 2
	mfBytes, err := json.Marshal(mf)
	if err != nil {
		return ImageRecord{}, err
	}
	mfDigest, err := cs.PutBlobBytes(mfBytes)
	if err != nil {
		return ImageRecord{}, err
	}

	rec := ImageRecord{
		Ref:  imageRef,
		Kind: SandboxKindOCI,
		Target: ocispec.Descriptor{
			MediaType: ocispec.MediaTypeImageManifest,
			Digest:    mfDigest,
			Size:      int64(len(mfBytes)),
		},
		Labels: map[string]string{
			imageregistry.SourceLabel: imageregistry.SourceLocalTar,
		},
		CreatedAt: time.Now().UTC(),
	}
	if err := cs.PutImage(rec); err != nil {
		return ImageRecord{}, err
	}
	return rec, nil
}

func extractArchiveFiles(r io.Reader, dstDir string) error {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		target, err := safeJoinUnder(dstDir, hdr.Name)
		if err != nil {
			return fmt.Errorf("archive entry %q escapes destination: %w", hdr.Name, err)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				_ = out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		case tar.TypeSymlink, tar.TypeLink:
			// Docker save occasionally links duplicate layer tars cleanly inside the archive.
			linkDest, err := safeJoinUnder(dstDir, hdr.Linkname)
			if err != nil {
				continue
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			_ = os.Remove(target)
			if hdr.Typeflag == tar.TypeLink {
				_ = os.Link(linkDest, target)
			} else {
				_ = os.Symlink(linkDest, target)
			}
		}
	}
}

func openDecompressedStream(r io.Reader, magic []byte) (io.Reader, func(), error) {
	if len(magic) >= 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return nil, func() {}, err
		}
		return gz, func() { _ = gz.Close() }, nil
	}
	if len(magic) >= 4 && magic[0] == 0x28 && magic[1] == 0xb5 && magic[2] == 0x2f && magic[3] == 0xfd {
		dec, err := zstd.NewReader(r)
		if err != nil {
			return nil, func() {}, err
		}
		return dec, func() { dec.Close() }, nil
	}
	return r, func() {}, nil
}

func isWasmMediaType(mt string) bool {
	mt = strings.ToLower(strings.TrimSpace(mt))
	return mt == mediaTypeWasmBinary || mt == mediaTypeWasmLayer || mt == mediaTypeWasmConfig || strings.Contains(mt, "wasm")
}

func isIndexJSON(raw []byte) bool {
	var probe struct {
		Manifests json.RawMessage `json:"manifests"`
	}
	return json.Unmarshal(raw, &probe) == nil && len(probe.Manifests) > 0
}

func fileExistsRegular(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

func descriptorFromOCI(desc ocispec.Descriptor) imageregistry.Descriptor {
	size := uint64(0)
	if desc.Size > 0 {
		size = uint64(desc.Size)
	}
	plat := ""
	if desc.Platform != nil {
		plat = desc.Platform.OS + "/" + desc.Platform.Architecture
		if desc.Platform.Variant != "" {
			plat += "/" + desc.Platform.Variant
		}
	}
	return imageregistry.Descriptor{
		MediaType:   desc.MediaType,
		Digest:      desc.Digest.String(),
		SizeBytes:   size,
		Platform:    plat,
		Annotations: copyStringMap(desc.Annotations),
	}
}

func descriptorToOCI(desc imageregistry.Descriptor) (ocispec.Descriptor, error) {
	dgst, err := digest.Parse(strings.TrimSpace(desc.Digest))
	if err != nil {
		return ocispec.Descriptor{}, fmt.Errorf("invalid descriptor digest %q: %w", desc.Digest, err)
	}
	out := ocispec.Descriptor{
		MediaType:   strings.TrimSpace(desc.MediaType),
		Digest:      dgst,
		Size:        int64(desc.SizeBytes),
		Annotations: copyStringMap(desc.Annotations),
	}
	if p := strings.TrimSpace(desc.Platform); p != "" {
		parts := strings.Split(p, "/")
		if len(parts) >= 2 {
			plat := ocispec.Platform{OS: parts[0], Architecture: parts[1]}
			if len(parts) >= 3 {
				plat.Variant = parts[2]
			}
			out.Platform = &plat
		}
	}
	return out, nil
}

func copyStringMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
