package files_test

import (
	"context"
	"strings"
	"testing"

	"github.com/protosio/protos/internal/files"
	"github.com/protosio/protos/internal/pcrypto"
)

func TestSwarmFSManagerEndToEnd(t *testing.T) {
	workDir := t.TempDir()
	key, err := pcrypto.GetLocalKey(workDir)
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := files.NewManager(workDir, key)
	if err != nil {
		t.Fatalf("new files manager: %v", err)
	}
	t.Cleanup(func() { _ = mgr.Close() })

	ctx := context.Background()
	entries, err := mgr.List(ctx, "space-personal", "Personal", "private", "personal", "")
	if err != nil {
		t.Fatalf("list root: %v", err)
	}
	if len(entries) < 3 {
		t.Fatalf("expected seeded folders + README, got %+v", entries)
	}

	written, err := mgr.WriteFile(ctx, "space-personal", "Personal", "private", "personal", "Notes/plan.md", []byte("# Sovereign Plan\n"), "Add plan")
	if err != nil {
		t.Fatalf("write file: %v", err)
	}
	if written.CommitHash == "" || written.LogicalHash == "" {
		t.Fatalf("expected hashes on written file, got %+v", written)
	}

	readBack, err := mgr.ReadFile(ctx, "space-personal", "Personal", "private", "personal", "Notes/plan.md")
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	if string(readBack.Content) != "# Sovereign Plan\n" {
		t.Fatalf("content = %q", string(readBack.Content))
	}

	link, err := mgr.CreateShareLink(ctx, "space-personal", "Personal", "private", "personal", "Notes/plan.md")
	if err != nil {
		t.Fatalf("create share link: %v", err)
	}
	if !strings.Contains(link, "#") {
		t.Fatalf("expected #fragment capability link, got %q", link)
	}

	snap, err := mgr.ExportSpaceSnapshot(ctx, "space-personal", "Personal", "private", "personal")
	if err != nil {
		t.Fatalf("export snapshot: %v", err)
	}
	if !snap.ScrubHealthy || snap.CommitHash == "" {
		t.Fatalf("unexpected snapshot export: %+v", snap)
	}
}
