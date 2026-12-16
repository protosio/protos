package runtime

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	specs "github.com/opencontainers/runtime-spec/specs-go"
	"github.com/protosio/protos/internal/appnet"
)

func buildTarBytes(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     0644,
			Size:     int64(len(e.body)),
			Typeflag: e.typeflag,
			Linkname: e.linkname,
		}
		if hdr.Typeflag == 0 {
			hdr.Typeflag = tar.TypeReg
		}
		if hdr.Typeflag == tar.TypeDir {
			hdr.Mode = 0755
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %s: %v", e.name, err)
		}
		if hdr.Typeflag == tar.TypeReg && len(e.body) > 0 {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatalf("write tar body %s: %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	return buf.Bytes()
}

type tarEntry struct {
	name     string
	body     []byte
	typeflag byte
	linkname string
}

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	if _, err := gw.Write(raw); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return buf.Bytes()
}

func TestSafeUnpackOCITarLayerWhiteoutsAndSecurity(t *testing.T) {
	dst := t.TempDir()

	// Base layer with files and directory.
	layer1 := buildTarBytes(t, []tarEntry{
		{name: "app/", typeflag: tar.TypeDir},
		{name: "app/keep.txt", body: []byte("hello")},
		{name: "app/drop.txt", body: []byte("remove me")},
		{name: "opaque/", typeflag: tar.TypeDir},
		{name: "opaque/old.txt", body: []byte("old")},
	})
	if err := SafeUnpackOCITarLayer(bytes.NewReader(layer1), dst); err != nil {
		t.Fatalf("unpack layer1: %v", err)
	}

	// Second layer applies file whiteout + opaque dir whiteout + new file.
	layer2 := buildTarBytes(t, []tarEntry{
		{name: "app/.wh.drop.txt"},
		{name: "opaque/.wh..wh..opq"},
		{name: "opaque/fresh.txt", body: []byte("new")},
	})
	if err := SafeUnpackOCITarLayer(bytes.NewReader(layer2), dst); err != nil {
		t.Fatalf("unpack layer2: %v", err)
	}

	if got, err := os.ReadFile(filepath.Join(dst, "app/keep.txt")); err != nil || string(got) != "hello" {
		t.Fatalf("keep.txt unexpected: %q err=%v", string(got), err)
	}
	if _, err := os.Stat(filepath.Join(dst, "app/drop.txt")); !os.IsNotExist(err) {
		t.Fatalf("drop.txt should have been whited out")
	}
	if _, err := os.Stat(filepath.Join(dst, "opaque/old.txt")); !os.IsNotExist(err) {
		t.Fatalf("opaque/old.txt should have been cleared by .wh..wh..opq")
	}
	if got, err := os.ReadFile(filepath.Join(dst, "opaque/fresh.txt")); err != nil || string(got) != "new" {
		t.Fatalf("opaque/fresh.txt unexpected: %q err=%v", string(got), err)
	}

	// Security check 1: reject '..' path traversal.
	badTraversal := buildTarBytes(t, []tarEntry{
		{name: "../escape.txt", body: []byte("evil")},
	})
	if err := SafeUnpackOCITarLayer(bytes.NewReader(badTraversal), dst); err == nil {
		t.Fatalf("expected error for parent traversal path, got nil")
	}

	// Security check 2: reject symlink escape.
	badSymlink := buildTarBytes(t, []tarEntry{
		{name: "escape", typeflag: tar.TypeSymlink, linkname: "../../../tmp"},
		{name: "escape/pwned.txt", body: []byte("evil")},
	})
	if err := SafeUnpackOCITarLayer(bytes.NewReader(badSymlink), dst); err == nil {
		t.Fatalf("expected error for symlink traversal escape, got nil")
	}

	// Security check 3: reject char/block device nodes.
	badDev := buildTarBytes(t, []tarEntry{
		{name: "dev/null", typeflag: tar.TypeChar},
	})
	if err := SafeUnpackOCITarLayer(bytes.NewReader(badDev), dst); err == nil {
		t.Fatalf("expected error for char device node, got nil")
	}
}

func TestContentStoreLoadOCILayoutAndRawWasm(t *testing.T) {
	store, err := NewContentStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewContentStore: %v", err)
	}

	// 1. Test raw .wasm binary ingestion.
	wasmPath := filepath.Join(t.TempDir(), "hello.wasm")
	wasmBytes := []byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00}
	if err := os.WriteFile(wasmPath, wasmBytes, 0644); err != nil {
		t.Fatalf("write wasm: %v", err)
	}
	wasmRec, err := store.LoadArchive(wasmPath, "protos.local/hello-wasm:v1")
	if err != nil {
		t.Fatalf("LoadArchive raw wasm: %v", err)
	}
	if wasmRec.Kind != SandboxKindWasm {
		t.Fatalf("expected wasm kind, got %q", wasmRec.Kind)
	}
	resolvedWasm, err := store.ResolveImage(wasmRec, "linux", "arm64")
	if err != nil {
		t.Fatalf("ResolveImage wasm: %v", err)
	}
	if resolvedWasm.WasmDigest != digest.FromBytes(wasmBytes) {
		t.Fatalf("wasm digest mismatch: got %s want %s", resolvedWasm.WasmDigest, digest.FromBytes(wasmBytes))
	}

	// 2. Test OCI layout tar.gz ingestion and layer unpacking.
	layerTar := buildTarBytes(t, []tarEntry{
		{name: "bin/", typeflag: tar.TypeDir},
		{name: "bin/app", body: []byte("#!/bin/sh\necho ok\n")},
	})
	layerGz := gzipBytes(t, layerTar)
	layerDigest := digest.FromBytes(layerGz)
	layerDiffID := digest.FromBytes(layerTar)

	cfg := ocispec.Image{
		Platform: ocispec.Platform{OS: "linux", Architecture: "arm64"},
		Config: ocispec.ImageConfig{
			Entrypoint: []string{"/bin/app"},
			Env:        []string{"MODE=prod"},
		},
		RootFS: ocispec.RootFS{
			Type:    "layers",
			DiffIDs: []digest.Digest{layerDiffID},
		},
	}
	cfgBytes, _ := json.Marshal(cfg)
	cfgDigest := digest.FromBytes(cfgBytes)

	mf := ocispec.Manifest{
		MediaType: ocispec.MediaTypeImageManifest,
		Config: ocispec.Descriptor{
			MediaType: ocispec.MediaTypeImageConfig,
			Digest:    cfgDigest,
			Size:      int64(len(cfgBytes)),
		},
		Layers: []ocispec.Descriptor{{
			MediaType: ocispec.MediaTypeImageLayerGzip,
			Digest:    layerDigest,
			Size:      int64(len(layerGz)),
		}},
	}
	mf.SchemaVersion = 2
	mfBytes, _ := json.Marshal(mf)
	mfDigest := digest.FromBytes(mfBytes)

	idx := ocispec.Index{
		Manifests: []ocispec.Descriptor{{
			MediaType: ocispec.MediaTypeImageManifest,
			Digest:    mfDigest,
			Size:      int64(len(mfBytes)),
			Annotations: map[string]string{
				ocispec.AnnotationRefName: "protos.local/echo:v1",
			},
		}},
	}
	idx.SchemaVersion = 2
	idxBytes, _ := json.Marshal(idx)

	ociArchive := buildTarBytes(t, []tarEntry{
		{name: "oci-layout", body: []byte(`{"imageLayoutVersion":"1.0.0"}`)},
		{name: "index.json", body: idxBytes},
		{name: "blobs/sha256/" + mfDigest.Encoded(), body: mfBytes},
		{name: "blobs/sha256/" + cfgDigest.Encoded(), body: cfgBytes},
		{name: "blobs/sha256/" + layerDigest.Encoded(), body: layerGz},
	})
	archivePath := filepath.Join(t.TempDir(), "echo-oci.tar.gz")
	if err := os.WriteFile(archivePath, gzipBytes(t, ociArchive), 0644); err != nil {
		t.Fatalf("write oci archive: %v", err)
	}

	ociRec, err := store.LoadArchive(archivePath, "")
	if err != nil {
		t.Fatalf("LoadArchive oci: %v", err)
	}
	if ociRec.Ref != "protos.local/echo:v1" || ociRec.Kind != SandboxKindOCI {
		t.Fatalf("unexpected oci record: %+v", ociRec)
	}
	resolvedOCI, err := store.ResolveImage(ociRec, "linux", "arm64")
	if err != nil {
		t.Fatalf("ResolveImage oci: %v", err)
	}
	rootfsDir, err := store.EnsureImageRootfs(resolvedOCI)
	if err != nil {
		t.Fatalf("EnsureImageRootfs: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(rootfsDir, "bin/app")); err != nil || string(got) != "#!/bin/sh\necho ok\n" {
		t.Fatalf("unpacked rootfs file mismatch: %q err=%v", string(got), err)
	}

	descs, err := store.WalkDescriptors(ociRec.Target, "linux", "arm64")
	if err != nil || len(descs) != 3 {
		t.Fatalf("WalkDescriptors expected 3 descriptors (manifest+config+layer), got %d err=%v", len(descs), err)
	}
}

func TestBuildOCISpecOptionANetNS(t *testing.T) {
	spec := BuildOCISpec(
		ocispec.Image{Config: ocispec.ImageConfig{Entrypoint: []string{"/app"}}},
		sandboxMeta{
			AppID:       "app-alpha",
			Name:        "alpha",
			Persistence: true,
			VolumeDir:   "/state/runtime/volumes/app-alpha",
		},
		appnet.AppNetwork{
			AppID:        "app-alpha",
			IPv6:         netip.MustParseAddr("0201::1"),
			AppNetNSPath: "/run/protos/netns/app-app-alpha",
		},
	)

	var foundNetNS bool
	for _, ns := range spec.Linux.Namespaces {
		if ns.Type == specs.NetworkNamespace && ns.Path == "/run/protos/netns/app-app-alpha" {
			foundNetNS = true
		}
	}
	if !foundNetNS {
		t.Fatalf("expected OCI network namespace pinned to /run/protos/netns/app-app-alpha")
	}
	for _, capName := range spec.Process.Capabilities.Bounding {
		if capName == "CAP_NET_ADMIN" || capName == "CAP_SYS_ADMIN" || capName == "CAP_NET_RAW" {
			t.Fatalf("unexpected privileged capability %s in OCI spec", capName)
		}
	}
	var foundDataMount bool
	for _, m := range spec.Mounts {
		if m.Destination == "/data" && m.Source == "/state/runtime/volumes/app-alpha" {
			foundDataMount = true
		}
	}
	if !foundDataMount {
		t.Fatalf("expected /data bind mount when persistence=true")
	}
}
