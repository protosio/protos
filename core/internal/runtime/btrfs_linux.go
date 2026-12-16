//go:build linux

package runtime

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dennwc/btrfs"
	"golang.org/x/sys/unix"
)

// isBtrfsPath reports whether path (or its nearest existing ancestor) resides on Btrfs.
func isBtrfsPath(path string) bool {
	cur := path
	for cur != "" && cur != "/" {
		var st unix.Statfs_t
		if err := unix.Statfs(cur, &st); err == nil {
			return uint32(st.Type) == btrfs.SuperMagic
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return false
}

// createSubvolOrDir creates a Btrfs subvolume when on Btrfs, or a plain directory otherwise.
func createSubvolOrDir(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	if isBtrfsPath(filepath.Dir(path)) {
		if err := btrfs.CreateSubVolume(path); err != nil {
			return fmt.Errorf("btrfs create subvolume %s: %w", path, err)
		}
		return nil
	}
	return os.MkdirAll(path, 0755)
}

// ensureSubvolOrDir ensures path exists as a Btrfs subvolume (on Btrfs) or directory (otherwise).
func ensureSubvolOrDir(path string) error {
	info, err := os.Stat(path)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("path %s exists and is not a directory", path)
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return err
	}
	return createSubvolOrDir(path)
}

// snapshotSubvolOrCopy creates an instant Btrfs CoW snapshot (ro or rw) when both
// src and dst are on Btrfs and src is a subvolume; otherwise performs a deep copy.
func snapshotSubvolOrCopy(src, dst string, readOnly bool) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	if isBtrfsPath(src) && isBtrfsPath(filepath.Dir(dst)) {
		if isSub, err := btrfs.IsSubVolume(src); err == nil && isSub {
			if err := btrfs.SnapshotSubVolume(src, dst, readOnly); err != nil {
				return fmt.Errorf("btrfs snapshot %s -> %s (ro=%v): %w", src, dst, readOnly, err)
			}
			return nil
		}
	}
	return copyTree(src, dst)
}

// deleteSubvolOrDir deletes a Btrfs subvolume (including read-only subvolumes) or plain directory.
func deleteSubvolOrDir(path string) error {
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	}
	if isBtrfsPath(path) {
		if isSub, err := btrfs.IsSubVolume(path); err == nil && isSub {
			if err := btrfs.DeleteSubVolume(path); err == nil {
				return nil
			}
		}
	}
	return os.RemoveAll(path)
}

// isSubvol reports whether path is a real Btrfs subvolume.
func isSubvol(path string) bool {
	if !isBtrfsPath(path) {
		return false
	}
	ok, err := btrfs.IsSubVolume(path)
	return err == nil && ok
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := info.Mode()
		switch {
		case mode.IsDir():
			return os.MkdirAll(target, mode.Perm())
		case mode&os.ModeSymlink != 0:
			linkTarget, err := os.Readlink(p)
			if err != nil {
				return err
			}
			_ = os.Remove(target)
			return os.Symlink(linkTarget, target)
		case mode.IsRegular():
			return copyFile(p, target, mode.Perm())
		default:
			return nil
		}
	})
}

func copyFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
