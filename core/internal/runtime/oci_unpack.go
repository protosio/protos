package runtime

import (
	"archive/tar"
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
)

var unpackLayerMu sync.Mutex

// EnsureImageRootfs materializes the cumulative OCI layer stack of resolved into
// immutable read-only Btrfs subvolumes under <stateRoot>/layers/<chainID> and
// returns the path of the top-most read-only layer subvolume ready for O(1) CoW snapshotting.
func (cs *ContentStore) EnsureImageRootfs(resolved ResolvedImage) (string, error) {
	if resolved.Kind == SandboxKindWasm {
		return "", fmt.Errorf("wasm images do not unpack an OCI rootfs")
	}
	if len(resolved.Manifest.Layers) == 0 {
		return "", fmt.Errorf("image %s has zero layers", resolved.Record.Ref)
	}

	unpackLayerMu.Lock()
	defer unpackLayerMu.Unlock()

	var prevLayerDir string
	var chainID string

	for i, layer := range resolved.Manifest.Layers {
		diffID := layer.Digest.String()
		if i < len(resolved.Config.RootFS.DiffIDs) && resolved.Config.RootFS.DiffIDs[i] != "" {
			diffID = resolved.Config.RootFS.DiffIDs[i].String()
		}
		if chainID == "" {
			chainID = digestHashHex(diffID)
		} else {
			chainID = digestHashHex(chainID + " " + diffID)
		}

		finalDir := filepath.Join(cs.layersDir, chainID)
		if info, err := os.Stat(finalDir); err == nil && info.IsDir() {
			prevLayerDir = finalDir
			continue
		}

		workDir := filepath.Join(cs.layersDir, fmt.Sprintf(".work-%s-%d", chainID[:12], os.Getpid()))
		_ = deleteSubvolOrDir(workDir)

		if prevLayerDir == "" {
			if err := createSubvolOrDir(workDir); err != nil {
				return "", fmt.Errorf("create base layer subvol %s: %w", workDir, err)
			}
		} else {
			if err := snapshotSubvolOrCopy(prevLayerDir, workDir, false); err != nil {
				return "", fmt.Errorf("snapshot parent layer %s: %w", prevLayerDir, err)
			}
		}

		if err := cs.applyLayerBlob(layer, workDir); err != nil {
			_ = deleteSubvolOrDir(workDir)
			return "", fmt.Errorf("unpack layer %d (%s): %w", i, layer.Digest, err)
		}

		// Commit immutable read-only Btrfs snapshot at finalDir (or rename on non-Btrfs).
		if isSubvol(workDir) {
			if err := snapshotSubvolOrCopy(workDir, finalDir, true); err != nil {
				_ = deleteSubvolOrDir(workDir)
				return "", fmt.Errorf("commit read-only layer snapshot %s: %w", finalDir, err)
			}
			_ = deleteSubvolOrDir(workDir)
		} else {
			if err := os.Rename(workDir, finalDir); err != nil {
				_ = deleteSubvolOrDir(workDir)
				return "", fmt.Errorf("commit unpacked layer %s: %w", finalDir, err)
			}
		}
		prevLayerDir = finalDir
	}

	return prevLayerDir, nil
}

func (cs *ContentStore) applyLayerBlob(desc ocispec.Descriptor, dstRoot string) error {
	blobPath, err := cs.BlobPath(desc.Digest)
	if err != nil {
		return err
	}
	f, err := os.Open(blobPath)
	if err != nil {
		return err
	}
	defer f.Close()

	br := bufio.NewReaderSize(f, 64*1024)
	magic, _ := br.Peek(4)
	stream, closeFn, err := openDecompressedStream(br, magic)
	if err != nil {
		return fmt.Errorf("decompress layer %s: %w", desc.Digest, err)
	}
	defer closeFn()

	return SafeUnpackOCITarLayer(stream, dstRoot)
}

// SafeUnpackOCITarLayer extracts a single OCI tar layer into dstRoot, implementing
// OCI whiteouts (.wh.<name> and .wh..wh..opq) while strictly rejecting path traversal,
// symlink escapes outside dstRoot, and character/block device nodes.
func SafeUnpackOCITarLayer(r io.Reader, dstRoot string) error {
	absRoot, err := filepath.Abs(dstRoot)
	if err != nil {
		return err
	}
	tr := tar.NewReader(r)

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}

		cleanRel, err := sanitizeTarPath(hdr.Name)
		if err != nil {
			return fmt.Errorf("reject unsafe tar path %q: %w", hdr.Name, err)
		}
		if cleanRel == "." || cleanRel == "" {
			continue
		}

		base := filepath.Base(cleanRel)
		relDir := filepath.Dir(cleanRel)

		// Handle OCI opaque directory whiteout: .wh..wh..opq
		if base == ".wh..wh..opq" {
			targetDir, err := resolveSafeTarget(absRoot, relDir, true)
			if err != nil {
				return fmt.Errorf("opaque whiteout %q: %w", hdr.Name, err)
			}
			if entries, err := os.ReadDir(targetDir); err == nil {
				for _, e := range entries {
					if err := os.RemoveAll(filepath.Join(targetDir, e.Name())); err != nil {
						return err
					}
				}
			}
			continue
		}

		// Handle OCI file/dir whiteout: .wh.<name>
		if strings.HasPrefix(base, ".wh.") {
			victimName := strings.TrimPrefix(base, ".wh.")
			if victimName == "" || victimName == "." || victimName == ".." || strings.Contains(victimName, "/") {
				return fmt.Errorf("invalid whiteout entry %q", hdr.Name)
			}
			victimRel := filepath.Join(relDir, victimName)
			victimPath, err := resolveSafeTarget(absRoot, victimRel, false)
			if err != nil {
				return fmt.Errorf("whiteout target %q: %w", hdr.Name, err)
			}
			if err := os.RemoveAll(victimPath); err != nil {
				return err
			}
			continue
		}

		// Reject device nodes explicitly (unprivileged appliance security boundary).
		if hdr.Typeflag == tar.TypeChar || hdr.Typeflag == tar.TypeBlock {
			return fmt.Errorf("reject device node %q in OCI layer", hdr.Name)
		}

		target, err := resolveSafeTarget(absRoot, cleanRel, hdr.Typeflag == tar.TypeDir)
		if err != nil {
			return fmt.Errorf("reject unsafe target %q: %w", hdr.Name, err)
		}

		mode := os.FileMode(hdr.Mode) & 07777
		switch hdr.Typeflag {
		case tar.TypeDir:
			if info, err := os.Lstat(target); err == nil && !info.IsDir() {
				_ = os.RemoveAll(target)
			}
			if err := os.MkdirAll(target, mode.Perm()|0700); err != nil {
				return err
			}
			_ = os.Chmod(target, mode.Perm())

		case tar.TypeReg, tar.TypeRegA:
			if err := ensureSafeParentDir(absRoot, filepath.Dir(cleanRel)); err != nil {
				return err
			}
			// Remove any existing file or symlink at target so we never follow an existing symlink.
			if _, err := os.Lstat(target); err == nil {
				_ = os.RemoveAll(target)
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode.Perm()|0600)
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
			_ = os.Chmod(target, mode.Perm())

		case tar.TypeSymlink:
			if err := ensureSafeParentDir(absRoot, filepath.Dir(cleanRel)); err != nil {
				return err
			}
			if _, err := os.Lstat(target); err == nil {
				_ = os.RemoveAll(target)
			}
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}

		case tar.TypeLink:
			linkRel, err := sanitizeTarPath(hdr.Linkname)
			if err != nil {
				return fmt.Errorf("reject unsafe hardlink target %q: %w", hdr.Linkname, err)
			}
			linkTarget, err := resolveSafeTarget(absRoot, linkRel, false)
			if err != nil {
				return fmt.Errorf("reject hardlink outside root %q: %w", hdr.Linkname, err)
			}
			if err := ensureSafeParentDir(absRoot, filepath.Dir(cleanRel)); err != nil {
				return err
			}
			if _, err := os.Lstat(target); err == nil {
				_ = os.RemoveAll(target)
			}
			if err := os.Link(linkTarget, target); err != nil {
				return err
			}

		case tar.TypeFifo, tar.TypeXHeader, tar.TypeXGlobalHeader, tar.TypeGNULongName, tar.TypeGNULongLink:
			continue
		default:
			continue
		}
	}
}

func sanitizeTarPath(raw string) (string, error) {
	if strings.ContainsRune(raw, '\x00') {
		return "", fmt.Errorf("contains NUL byte")
	}
	trimmed := strings.TrimLeft(raw, "/")
	if trimmed == "" || trimmed == "." {
		return ".", nil
	}
	parts := strings.Split(trimmed, "/")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", fmt.Errorf("contains parent traversal '..'")
		}
		clean = append(clean, p)
	}
	if len(clean) == 0 {
		return ".", nil
	}
	return filepath.Join(clean...), nil
}

func safeJoinUnder(root, rel string) (string, error) {
	cleanRel, err := sanitizeTarPath(rel)
	if err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	joined := filepath.Join(absRoot, cleanRel)
	if joined != absRoot && !strings.HasPrefix(joined, absRoot+string(os.PathSeparator)) {
		return "", fmt.Errorf("path %q escapes %s", rel, absRoot)
	}
	return joined, nil
}

// resolveSafeTarget walks every parent component under absRoot verifying that no
// intermediate symlink resolves outside absRoot.
func resolveSafeTarget(absRoot, rel string, isDir bool) (string, error) {
	if rel == "." || rel == "" {
		return absRoot, nil
	}
	parts := strings.Split(filepath.Clean(rel), string(os.PathSeparator))
	cur := absRoot
	limit := len(parts) - 1
	if isDir {
		limit = len(parts)
	}
	for i := 0; i < limit; i++ {
		part := parts[i]
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return "", fmt.Errorf("parent traversal '..' in %q", rel)
		}
		next := filepath.Join(cur, part)
		// Follow symlink chains (up to 16 hops) strictly within absRoot.
		for hop := 0; hop < 16; hop++ {
			info, err := os.Lstat(next)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				break
			}
			linkVal, err := os.Readlink(next)
			if err != nil {
				return "", err
			}
			var resolved string
			if filepath.IsAbs(linkVal) {
				resolved = filepath.Join(absRoot, filepath.Clean(linkVal))
			} else {
				resolved = filepath.Clean(filepath.Join(filepath.Dir(next), linkVal))
			}
			if resolved != absRoot && !strings.HasPrefix(resolved, absRoot+string(os.PathSeparator)) {
				return "", fmt.Errorf("symlink %q escapes rootfs (%s)", next, linkVal)
			}
			next = resolved
			if hop == 15 {
				return "", fmt.Errorf("too many symlink hops resolving %q", rel)
			}
		}
		cur = next
	}
	if !isDir {
		cur = filepath.Join(cur, parts[len(parts)-1])
	}
	if cur != absRoot && !strings.HasPrefix(cur, absRoot+string(os.PathSeparator)) {
		return "", fmt.Errorf("resolved path %q escapes rootfs", cur)
	}
	return cur, nil
}

func ensureSafeParentDir(absRoot, relDir string) error {
	if relDir == "." || relDir == "" {
		return nil
	}
	targetDir, err := resolveSafeTarget(absRoot, relDir, true)
	if err != nil {
		return err
	}
	return os.MkdirAll(targetDir, 0755)
}

func digestHashHex(input string) string {
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:])
}

func computeBlobDigest(path string) (digest.Digest, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return digest.NewDigestFromBytes(digest.SHA256, h.Sum(nil)), n, nil
}
