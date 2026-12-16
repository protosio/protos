//go:build linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCleanStaleGVisorFilestoresRemovesOnlyFilestoreFiles(t *testing.T) {
	rootfs := filepath.Join(t.TempDir(), "rootfs")
	vol := filepath.Join(t.TempDir(), "volume")
	if err := os.MkdirAll(rootfs, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(vol, 0755); err != nil {
		t.Fatal(err)
	}

	stale1 := filepath.Join(rootfs, ".gvisor.filestore.app-123")
	stale2 := filepath.Join(vol, ".gvisor.filestore.app-123")
	keep1 := filepath.Join(rootfs, "app-data.txt")
	keep2 := filepath.Join(vol, "state.db")
	for _, p := range []string{stale1, stale2, keep1, keep2} {
		if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	cleanStaleGVisorFilestores(rootfs, vol, "")

	for _, removed := range []string{stale1, stale2} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("expected stale filestore %s to be removed, stat err=%v", removed, err)
		}
	}
	for _, kept := range []string{keep1, keep2} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected non-filestore file %s to remain: %v", kept, err)
		}
	}
}
