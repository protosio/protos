package db_test

import (
	"context"
	stdsql "database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/bokwoon95/sq"
	"github.com/nustiueudinastea/swarmion"
	"github.com/nustiueudinastea/swarmion/cedar"
	"github.com/protosio/protos/internal/db"
	"github.com/protosio/protos/internal/pcrypto"
	"github.com/protosio/protos/internal/testswarmion"
)

const testDBName = "protos_db_sdk_test"

type testPeer struct {
	store   *db.DB
	fixture *testswarmion.Fixture
	workDir string
	key     *pcrypto.Key
}

func newTestPeer(t *testing.T) *testPeer {
	t.Helper()
	workDir := t.TempDir()
	key, err := pcrypto.GetLocalKey(workDir)
	if err != nil {
		t.Fatal(err)
	}
	fixture := testswarmion.New(t, key)
	store, err := db.Open(workDir, testDBName, key, fixture.Link)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &testPeer{store: store, fixture: fixture, workDir: workDir, key: key}
}

func insertOrganisation(t *testing.T, store *db.DB, name string) string {
	t.Helper()
	id := db.MustNewUUIDv7()
	mapper := func() sq.InsertQuery {
		o := sq.New[db.ORGANISATION]("")
		return sq.InsertInto(o).ColumnValues(func(col *sq.Column) {
			col.SetString(o.ID, id)
			col.SetString(o.NAME, name)
			col.SetString(o.CREATED_AT, time.Now().UTC().Format(time.RFC3339))
		})
	}
	confirmation, err := db.InsertWithAvailabilityContext(context.Background(), store, mapper)
	if err != nil {
		t.Fatalf("insert organisation: %v", err)
	}
	if !confirmation.Receipt.Committed || confirmation.Receipt.EventID == "" {
		t.Fatalf("confirmation = %+v, want a placed write", confirmation)
	}
	return id
}

func organisationNames(t *testing.T, store *db.DB) []string {
	t.Helper()
	var names []string
	err := store.ReadRows(context.Background(), "SELECT name FROM organisations ORDER BY name", nil, func(rows *stdsql.Rows) error {
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			names = append(names, name)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("read organisations: %v", err)
	}
	return names
}

func TestGenesisIsDeterministicAndAcceptedBySwarmion(t *testing.T) {
	key, err := pcrypto.GetLocalKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	authorID, err := db.AuthorIDFromPublicKeyString(key.PublicString())
	if err != nil {
		t.Fatal(err)
	}
	first, plugin1, err := db.Genesis("protos_genesis_test", authorID)
	if err != nil {
		t.Fatalf("build genesis: %v", err)
	}
	second, plugin2, err := cedar.BuildGenesis(cedar.GenesisConfig{
		Database: "protos_genesis_test",
		AppDDL:   db.GenesisSchema(),
		Admins:   []swarmion.AuthorID{authorID},
	})
	if err != nil {
		t.Fatalf("rebuild genesis: %v", err)
	}
	if first.Digest != second.Digest || first.EpochID != second.EpochID || plugin1.ValidityID != plugin2.ValidityID {
		t.Fatal("genesis differs between builds; peers would not share an epoch")
	}
}

func TestFreshPeerIsUninitializedUntilInit(t *testing.T) {
	peer := newTestPeer(t)
	if peer.store.Initialized() {
		t.Fatal("fresh peer reports initialized")
	}
	if _, err := db.InsertWithAvailabilityContext(context.Background(), peer.store); !errors.Is(err, db.ErrNotInitialized) {
		t.Fatalf("write before init error = %v, want ErrNotInitialized", err)
	}
	if err := peer.store.Init(); err != nil {
		t.Fatal(err)
	}
	if !peer.store.Initialized() || !peer.store.RepositoryReadiness().ExistingRepository {
		t.Fatal("peer is not initialized after Init")
	}
}

func TestWritesAreReadableAndReopenedStoreIsInitialized(t *testing.T) {
	peer := newTestPeer(t)
	if err := peer.store.Init(); err != nil {
		t.Fatal(err)
	}
	insertOrganisation(t, peer.store, "acme")
	if got := organisationNames(t, peer.store); len(got) != 1 || got[0] != "acme" {
		t.Fatalf("organisations = %v, want [acme]", got)
	}
	if err := peer.store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopened, err := db.Open(peer.workDir, testDBName, peer.key, peer.fixture.Link)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if !reopened.Initialized() {
		t.Fatal("reopened store is not initialized")
	}
	if got := organisationNames(t, reopened); len(got) != 1 || got[0] != "acme" {
		t.Fatalf("organisations after reopen = %v, want [acme]", got)
	}
}

func TestOperationTokenMakesWritesIdempotent(t *testing.T) {
	peer := newTestPeer(t)
	if err := peer.store.Init(); err != nil {
		t.Fatal(err)
	}
	operation, err := peer.store.NewPublishedWriteOperation("io.protos.test/v1", []byte("subject"))
	if err != nil {
		t.Fatal(err)
	}
	id := db.MustNewUUIDv7()
	writes := db.OperationWrites{Inserts: []db.InsertMapper{func() sq.InsertQuery {
		o := sq.New[db.ORGANISATION]("")
		return sq.InsertInto(o).ColumnValues(func(col *sq.Column) {
			col.SetString(o.ID, id)
			col.SetString(o.NAME, "once")
			col.SetString(o.CREATED_AT, "2026-11-26T00:00:00Z")
		})
	}}}
	first, err := peer.store.WriteOperationContext(context.Background(), operation, writes)
	if err != nil {
		t.Fatalf("first write: %v", err)
	}
	second, err := peer.store.WriteOperationContext(context.Background(), operation, writes)
	if err != nil {
		t.Fatalf("repeated write: %v", err)
	}
	if first.EventID == "" || second.EventID != first.EventID {
		t.Fatalf("receipts %s / %s, want the same event", first.EventID, second.EventID)
	}
	status, err := peer.store.LookupPublishedWriteOperation(context.Background(), operation)
	if err != nil || !status.Accepted() || status.Receipt.EventID != first.EventID {
		t.Fatalf("lookup = %+v (%v), want placed %s", status, err, first.EventID)
	}
	if got := organisationNames(t, peer.store); len(got) != 1 {
		t.Fatalf("organisations = %v, want exactly one", got)
	}
}

func TestHistoryDiffsEpochCutsAndAsOfSQL(t *testing.T) {
	peer := newTestPeer(t)
	if err := peer.store.Init(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	insertOrganisation(t, peer.store, "before")
	if err := peer.store.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	headBefore, err := peer.store.HeadCheckpoint(ctx)
	if err != nil || headBefore.Commit.IsZero() {
		t.Fatalf("head = %+v (%v)", headBefore, err)
	}

	// Certify a real Cedar epoch cut!
	cut, err := peer.store.CreateEpochCheckpoint(ctx)
	if err != nil {
		t.Fatalf("create epoch checkpoint: %v", err)
	}
	if cut.EpochSeq != 1 {
		t.Fatalf("epoch seq = %d, want 1", cut.EpochSeq)
	}

	// Add a new write in the fresh tentative epoch.
	insertOrganisation(t, peer.store, "after")
	if err := peer.store.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	// Full commit DAG spans both the new tentative epoch and the archived finalized epoch!
	commits, err := peer.store.GetCombinedCommits("main", "tentative")
	if err != nil {
		t.Fatalf("get combined commits: %v", err)
	}
	if len(commits) < 3 {
		t.Fatalf("commits = %d, want at least 3 across epochs", len(commits))
	}
	if !slices.Contains(commits[0].States, db.CommitStateTentative) {
		t.Fatalf("head commit states = %v, want tentative", commits[0].States)
	}
	foundFinalized := false
	for _, c := range commits {
		if slices.Contains(c.States, db.CommitStateFinalized) {
			foundFinalized = true
			break
		}
	}
	if !foundFinalized {
		t.Fatalf("expected finalized commits below epoch cut, got %+v", commits)
	}

	// Real SQL + CUE + Structured diff on the latest write!
	diff, err := peer.store.GetCommitDiff(ctx, commits[0].Hash, "")
	if err != nil {
		t.Fatalf("get commit diff: %v", err)
	}
	if len(diff.Tables) == 0 || !strings.Contains(diff.SQL, "organisations") || !strings.Contains(diff.CUE, "after") {
		t.Fatalf("unexpected diff: %+v", diff)
	}

	// Real cross-epoch AS OF SQL time travel to the archived commit before the cut!
	asOfRes, err := peer.store.ExecuteSQLAsOf(ctx, "SELECT name FROM organisations ORDER BY name", headBefore.Commit.String(), 50)
	if err != nil {
		t.Fatalf("as-of sql: %v", err)
	}
	if len(asOfRes.Rows) != 1 || asOfRes.Rows[0].Cells[0].Value != "before" {
		t.Fatalf("as-of result = %+v, want [before]", asOfRes)
	}
	liveRes, err := peer.store.ExecuteSQL(ctx, "SELECT name FROM organisations ORDER BY name", 50)
	if err != nil || len(liveRes.Rows) != 2 {
		t.Fatalf("live result = %+v (%v), want 2 rows", liveRes, err)
	}
}

func TestJoinedPeerSyncsWithCedarAndWaitReplicated(t *testing.T) {
	origin := newTestPeer(t)
	if err := origin.store.Init(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	joiner := newTestPeer(t)
	// Authorize the joining device in Cedar before it writes.
	if err := origin.store.AuthorizeMember(ctx, joiner.key.PublicString(), cedar.RoleAdmin); err != nil {
		t.Fatalf("authorize joiner in cedar: %v", err)
	}
	insertOrganisation(t, origin.store, "acme")
	bundle, err := origin.store.GenesisBundle()
	if err != nil {
		t.Fatalf("origin genesis bundle: %v", err)
	}

	testswarmion.Connect(t, joiner.fixture, origin.fixture)
	if err := joiner.store.InitFromPeerWithGenesis(ctx, origin.store.LocalPeerID(), nil, bundle); err != nil {
		t.Fatalf("join: %v", err)
	}
	if got := organisationNames(t, joiner.store); len(got) != 1 || got[0] != "acme" {
		t.Fatalf("joined organisations = %v, want [acme]", got)
	}

	// Authorized joiner writes desired state; write reaches origin and receives real replication receipt!
	insertOrganisation(t, joiner.store, "beta")
	deadline := time.Now().Add(30 * time.Second)
	for {
		got := organisationNames(t, origin.store)
		if len(got) == 2 && strings.Join(got, ",") == "acme,beta" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("origin organisations = %v, want acme and beta", got)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if peers := origin.store.ParticipatingPeerIDs(); len(peers) != 1 || peers[0] != joiner.store.LocalPeerID() {
		t.Fatalf("origin participating peers = %v, want the joiner", peers)
	}
}

func TestSQLConsoleReadsThroughSwarmion(t *testing.T) {
	peer := newTestPeer(t)
	if err := peer.store.Init(); err != nil {
		t.Fatal(err)
	}
	insertOrganisation(t, peer.store, "acme")
	ctx := context.Background()

	tables, err := peer.store.ExecuteSQL(ctx, "SHOW TABLES;", 50)
	if err != nil {
		t.Fatalf("SHOW TABLES: %v", err)
	}
	var names []string
	for _, row := range tables.Rows {
		names = append(names, row.Cells[0].Value)
	}
	for _, want := range []string{"organisations", "machines", "spaces", "personas", "chat_threads", "swarmion_members", "swarmion_policies"} {
		if !slices.Contains(names, want) {
			t.Fatalf("SHOW TABLES = %v, missing %q", names, want)
		}
	}

	selected, err := peer.store.ExecuteSQL(ctx, "SELECT name FROM organisations", 50)
	if err != nil || len(selected.Rows) != 1 || selected.Rows[0].Cells[0].Value != "acme" {
		t.Fatalf("SELECT = %+v (%v), want acme", selected, err)
	}
	if _, err := peer.store.ExecuteSQL(ctx, "DELETE FROM organisations", 50); err == nil {
		t.Fatal("the SQL console accepted a write")
	}
}
