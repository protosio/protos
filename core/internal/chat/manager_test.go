package chat_test

import (
	"context"
	"strings"
	"testing"

	"github.com/protosio/protos/internal/chat"
	"github.com/protosio/protos/internal/db"
	"github.com/protosio/protos/internal/files"
	"github.com/protosio/protos/internal/pcrypto"
	"github.com/protosio/protos/internal/spaces"
	"github.com/protosio/protos/internal/testswarmion"
)

func TestSpacesSwarmFSChatAndApprovalExecution(t *testing.T) {
	workDir := t.TempDir()
	key, err := pcrypto.GetLocalKey(workDir)
	if err != nil {
		t.Fatal(err)
	}
	link := testswarmion.NewBorrowedLink(t, key)
	store, err := db.Open(workDir, "protos_meta_test", key, link)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Init(); err != nil {
		t.Fatal(err)
	}

	filesMgr, err := files.NewManager(workDir, key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = filesMgr.Close() })

	spacesMgr := spaces.NewManager(store, filesMgr)
	chatMgr := chat.NewManager(store, spacesMgr, filesMgr)

	ctx := context.Background()
	sp, err := spacesMgr.EnsureDefaultSpace(ctx)
	if err != nil {
		t.Fatalf("ensure default space: %v", err)
	}
	if sp.Name != "Personal" {
		t.Fatalf("default space = %q", sp.Name)
	}

	// Create a second Space (Family) and confirm SwarmFS mounts it too.
	fam, err := spacesMgr.CreateSpace(ctx, "Family", spaces.KindFamily, "amber", "Family photos and notes")
	if err != nil {
		t.Fatalf("create family space: %v", err)
	}
	if fam.SwarmFSScope != "shared" {
		t.Fatalf("family scope = %q, want shared", fam.SwarmFSScope)
	}

	_, thread, err := chatMgr.EnsureSpaceDefaults(ctx, sp.ID)
	if err != nil {
		t.Fatalf("ensure chat defaults: %v", err)
	}

	// Ask persona to create a Continuity checkpoint -> under ask_first it must gate with an Approval Checkpoint!
	_, reply, err := chatMgr.SendMessage(ctx, thread.ID, "Please create a Continuity checkpoint snapshot now", "alice", "MacBook Pro")
	if err != nil {
		t.Fatalf("send message: %v", err)
	}
	if reply.ApprovalStatus != chat.ApprovalPending || reply.ApprovalAction == nil {
		t.Fatalf("expected pending approval, got %+v", reply)
	}

	// Approve -> executes real Swarmion epoch cut + SwarmFS scrub snapshot!
	outcome, err := chatMgr.ResolveApproval(ctx, reply.ID, true, "alice", "MacBook Pro")
	if err != nil {
		t.Fatalf("resolve approval: %v", err)
	}
	if !strings.Contains(outcome.Summary, "Certified snapshot") {
		t.Fatalf("unexpected approval outcome: %+v", outcome)
	}

	cont, err := spacesMgr.GetContinuityStatus(ctx, sp.ID)
	if err != nil {
		t.Fatalf("continuity status: %v", err)
	}
	if cont.EpochSeq < 1 || len(cont.Snapshots) != 1 || !cont.SwarmFSHealthy {
		t.Fatalf("unexpected continuity status after snapshot: %+v", cont)
	}
}
