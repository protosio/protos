// Package db is Protos's database layer on the Swarmion SDK (package
// swarmion at the repository root of github.com/nustiueudinastea/swarmion).
//
// Swarmion is the declarative desired-state layer: peers sign writes with their
// Ed25519 device keys, Cedar policies stored inside the database authorize every
// mutation and epoch cut deterministically across all peers, and writes fold
// into one converged Dolt SQL state. Epoch cuts certify stable checkpoints and
// archive closed epochs so full Git-like DAG history, diffs, and AS OF SQL time
// travel remain queryable.
package db

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	libp2pcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/nustiueudinastea/swarmion"
	"github.com/nustiueudinastea/swarmion/cedar"
	"github.com/nustiueudinastea/swarmion/sqlread"
	swarmiontransport "github.com/nustiueudinastea/swarmion/transport"
	swarmionlibp2p "github.com/nustiueudinastea/swarmion/transport/libp2p"
	"github.com/protosio/protos/internal/util"
)

const (
	// GenesisProfile is the Swarmion authorization/schema profile of the Protos
	// database: Cedar policies stored in the database under Phase-1 schema.
	GenesisProfile = cedar.CedarProfile
	// CedarRoleAdmin grants full cluster-replica read/write/merge authority.
	CedarRoleAdmin = cedar.RoleAdmin

	storeDirSuffix      = ".swarmion"
	initializedMarker   = "protos-initialized.json"
	genesisBundleFile   = "protos-genesis.json"
	initFromPeerTimeout = 45 * time.Second
	defaultWriteTimeout = 30 * time.Second
	closeTimeout        = 10 * time.Second
)

//go:embed genesis/schema.sql
var genesisSchema string

var ErrNotInitialized = errors.New("db is not initialized")

// GenesisSchema returns the DDL every Protos peer builds its genesis from.
func GenesisSchema() string { return genesisSchema }

// Genesis builds a deterministic Cedar-authorized Swarmion genesis bundle and
// matching authorizer plugin for database name with the supplied initial admin
// AuthorIDs.
func Genesis(name string, admins ...swarmion.AuthorID) (*swarmion.GenesisBundle, *swarmion.AuthorizerPlugin, error) {
	if len(admins) == 0 {
		return nil, nil, fmt.Errorf("build Protos genesis: at least one admin author ID is required")
	}
	bundle, plugin, err := cedar.BuildGenesis(cedar.GenesisConfig{
		Database: name,
		AppDDL:   genesisSchema,
		Admins:   admins,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("build Protos Cedar genesis: %w", err)
	}
	return bundle, plugin, nil
}

// AuthorIDFromPublicKeyString maps a base64-encoded Ed25519 public key (as
// stored in Protos tables) to its canonical Swarmion AuthorID.
func AuthorIDFromPublicKeyString(publicKeyBase64 string) (swarmion.AuthorID, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(publicKeyBase64))
	if err != nil {
		return swarmion.AuthorID{}, fmt.Errorf("decode public key: %w", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return swarmion.AuthorID{}, fmt.Errorf("invalid ed25519 public key length: got %d, want %d", len(raw), ed25519.PublicKeySize)
	}
	return swarmion.AuthorIDFor(swarmion.Ed25519Suite(), raw)
}

type Signer interface {
	Sign(commit string) (string, error)
	Verify(commit string, signature string, publicKey string) error
	PublicKey() string
	GetID() string
	Private() []byte
}

// swarmionSigningIdentity signs transport capability frames with the peer's
// libp2p key, so Swarmion derives the same peer ID the Protos host uses.
type swarmionSigningIdentity struct {
	privateKey libp2pcrypto.PrivKey
	publicKey  []byte
}

func newSwarmionSigningIdentity(signer Signer) (swarmionSigningIdentity, swarmion.Signer, error) {
	if signer == nil {
		return swarmionSigningIdentity{}, nil, fmt.Errorf("signer is nil")
	}
	privateKey, err := libp2pcrypto.UnmarshalEd25519PrivateKey(signer.Private())
	if err != nil {
		return swarmionSigningIdentity{}, nil, fmt.Errorf("unmarshal swarmion private key: %w", err)
	}
	publicKeyBytes, err := libp2pcrypto.MarshalPublicKey(privateKey.GetPublic())
	if err != nil {
		return swarmionSigningIdentity{}, nil, fmt.Errorf("marshal swarmion public key: %w", err)
	}
	raw, err := privateKey.Raw()
	if err != nil {
		return swarmionSigningIdentity{}, nil, fmt.Errorf("read raw swarmion private key: %w", err)
	}
	if len(raw) != ed25519.PrivateKeySize {
		return swarmionSigningIdentity{}, nil, fmt.Errorf("swarmion private key has %d bytes, want %d", len(raw), ed25519.PrivateKeySize)
	}
	var seed [32]byte
	copy(seed[:], raw[:32])
	swSigner, err := swarmion.SignerFromSeed(swarmion.Ed25519Suite(), seed)
	if err != nil {
		return swarmionSigningIdentity{}, nil, fmt.Errorf("derive swarmion signer: %w", err)
	}
	return swarmionSigningIdentity{privateKey: privateKey, publicKey: publicKeyBytes}, swSigner, nil
}

func (s swarmionSigningIdentity) PublicKeyBytes() []byte {
	return append([]byte(nil), s.publicKey...)
}

func (s swarmionSigningIdentity) SignBytes(ctx context.Context, payload []byte) ([]byte, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if s.privateKey == nil {
		return nil, fmt.Errorf("swarmion signing identity is not initialized")
	}
	return s.privateKey.Sign(payload)
}

// RepositoryReadiness reports whether this peer holds the Protos database.
type RepositoryReadiness struct {
	Initialized        bool
	ExistingRepository bool
	BootstrapPending   bool
	BootstrapError     error
}

type initializedRecord struct {
	InitializedAt time.Time `json:"initialized_at"`
	Mode          string    `json:"mode"`
	FromPeer      string    `json:"from_peer,omitempty"`
	GenesisDigest string    `json:"genesis_digest"`
}

// CedarMember is one row from the live Cedar swarmion_members table.
type CedarMember struct {
	AuthorKey string
	Role      string
	Status    string
	GrantedBy string
}

// CedarPolicy is one row from the live Cedar swarmion_policies table.
type CedarPolicy struct {
	ID     string
	Source string
}

// EpochCheckpoint describes a certified Swarmion epoch cut.
type EpochCheckpoint struct {
	EpochSeq      uint64
	EpochID       string
	GenesisCommit string
	GenesisRoot   string
}

type DB struct {
	name       string
	workingDir string
	signer     Signer
	link       swarmiontransport.Link

	openMu sync.Mutex

	mu            sync.Mutex
	session       *swarmiontransport.Session
	store         *swarmion.DB
	sqldb         *sql.DB
	genesis       *swarmion.GenesisBundle
	initialized   bool
	generation    uint64
	stopWatch     context.CancelFunc
	watchDone     chan struct{}

	tableChangeCallbacks *util.Map[string, tableChangeCallback]
	runtimeCallbacks     *util.Map[string, Notifier]
	notificationMu       sync.Mutex
	notificationDepth    int
	pendingNotifyAll     bool
	pendingNotifyTables  map[string]struct{}

	transactionMetrics transactionMetrics
	outcomes           outcomeTracker
	tokenSeq           atomic.Uint64
}

// Open prepares the Protos database in workDir. A peer that already holds the
// database opens it at once; a fresh peer stays uninitialized until Init
// creates a new organisation or InitFromPeerWithGenesis joins an existing one.
func Open(workDir string, dbName string, signer Signer, link swarmiontransport.Link) (*DB, error) {
	if signer == nil {
		return nil, fmt.Errorf("signer is nil")
	}
	if link == nil {
		return nil, fmt.Errorf("swarmion transport link is nil")
	}
	if strings.TrimSpace(dbName) == "" {
		return nil, fmt.Errorf("db name is empty")
	}
	absWorkDir, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve workdir: %w", err)
	}
	database := &DB{
		name:                 dbName,
		workingDir:           absWorkDir,
		signer:               signer,
		link:                 link,
		tableChangeCallbacks: util.NewMap[string, tableChangeCallback](),
		runtimeCallbacks:     util.NewMap[string, Notifier](),
	}
	database.outcomes.init()
	if database.markerExists() {
		bundle, err := database.loadPersistedGenesis()
		if err != nil {
			return nil, fmt.Errorf("load persisted genesis: %w", err)
		}
		if err := database.openStore(context.Background(), bundle); err != nil {
			return nil, fmt.Errorf("failed to open swarmion db: %w", err)
		}
		database.mu.Lock()
		database.initialized = true
		database.mu.Unlock()
	}
	return database, nil
}

// AuthorID returns this peer's Swarmion AuthorID derived from its Ed25519 key.
func (db *DB) AuthorID() (swarmion.AuthorID, error) {
	if db == nil || db.signer == nil {
		return swarmion.AuthorID{}, fmt.Errorf("signer is unavailable")
	}
	_, swSigner, err := newSwarmionSigningIdentity(db.signer)
	if err != nil {
		return swarmion.AuthorID{}, err
	}
	return swSigner.Author(), nil
}

// GenesisBundle returns the portable Swarmion genesis bundle governing this
// database, suitable for bootstrapping invited devices or cloud VMs.
func (db *DB) GenesisBundle() (*swarmion.GenesisBundle, error) {
	if db == nil {
		return nil, ErrNotInitialized
	}
	db.mu.Lock()
	bundle := db.genesis
	db.mu.Unlock()
	if bundle != nil {
		return bundle, nil
	}
	return db.loadPersistedGenesis()
}

// GenesisBundleJSON marshals the active genesis bundle to portable JSON bytes.
func (db *DB) GenesisBundleJSON() ([]byte, error) {
	bundle, err := db.GenesisBundle()
	if err != nil {
		return nil, err
	}
	return json.Marshal(bundle)
}

// Init creates a fresh Cedar-authorized database on this peer with this device
// as the initial admin.
func (db *DB) Init() error {
	if db.Initialized() {
		return nil
	}
	authorID, err := db.AuthorID()
	if err != nil {
		return fmt.Errorf("derive local author ID: %w", err)
	}
	bundle, _, err := Genesis(db.name, authorID)
	if err != nil {
		return err
	}
	if err := db.openStore(context.Background(), bundle); err != nil {
		return fmt.Errorf("failed to init swarmion db: %w", err)
	}
	return db.markInitialized("created", "", bundle)
}

func (db *DB) InitFromPeer(peerID string, bootstrapPeers []string) error {
	return db.InitFromPeerContext(context.Background(), peerID, bootstrapPeers)
}

// InitFromPeerContext joins an existing peer using a previously staged genesis
// bundle on disk, or fails cleanly if no genesis bundle was supplied.
func (db *DB) InitFromPeerContext(ctx context.Context, peerID string, bootstrapPeers []string) error {
	bundle, err := db.loadPersistedGenesis()
	if err != nil {
		return fmt.Errorf("join peer %s: genesis bundle is required (%w)", peerID, err)
	}
	return db.InitFromPeerWithGenesis(ctx, peerID, bootstrapPeers, bundle)
}

// InitFromPeerWithGenesisJSON joins an existing peer using portable JSON-encoded
// Cedar genesis bundle bytes supplied over the authenticated Init RPC. If
// genesisJSON is empty, it falls back to a locally staged genesis bundle on disk.
func (db *DB) InitFromPeerWithGenesisJSON(ctx context.Context, peerID string, bootstrapPeers []string, genesisJSON []byte) error {
	if len(strings.TrimSpace(string(genesisJSON))) == 0 {
		return db.InitFromPeerContext(ctx, peerID, bootstrapPeers)
	}
	var bundle swarmion.GenesisBundle
	if err := json.Unmarshal(genesisJSON, &bundle); err != nil {
		return fmt.Errorf("join peer %s: invalid genesis bundle json: %w", peerID, err)
	}
	return db.InitFromPeerWithGenesis(ctx, peerID, bootstrapPeers, &bundle)
}

// InitFromPeerWithGenesis joins the organisation that peerID belongs to using
// its portable Cedar genesis bundle.
func (db *DB) InitFromPeerWithGenesis(ctx context.Context, peerID string, bootstrapPeers []string, bundle *swarmion.GenesisBundle) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if db.Initialized() {
		return nil
	}
	if bundle == nil {
		return fmt.Errorf("cannot initialize swarmion db without a genesis bundle")
	}
	peerID = strings.TrimSpace(peerID)
	if peerID == "" {
		return fmt.Errorf("cannot initialize swarmion db without a peer")
	}
	ctx, cancel := context.WithTimeout(ctx, initFromPeerTimeout)
	defer cancel()

	if len(bootstrapPeers) > 0 {
		endpoints := make([]swarmiontransport.Endpoint, 0, len(bootstrapPeers))
		for _, addr := range bootstrapPeers {
			if addr = strings.TrimSpace(addr); addr != "" {
				endpoints = append(endpoints, swarmiontransport.Endpoint{URI: addr, Source: swarmiontransport.EndpointSourceBootstrap, LearnedFrom: peerID})
			}
		}
		if err := db.link.EnsureRoute(ctx, swarmiontransport.RouteRequest{Peer: peerID, Endpoints: endpoints, Purpose: "protos-join"}); err != nil {
			return fmt.Errorf("route to init peer %s: %w", peerID, err)
		}
	}
	if err := db.openStore(ctx, bundle); err != nil {
		return fmt.Errorf("failed to open swarmion db for peer %s: %w", peerID, err)
	}
	if err := db.waitForOrganisation(ctx); err != nil {
		return fmt.Errorf("failed to initialize swarmion db from peer %s: %w", peerID, err)
	}
	if store, err := db.currentStore(); err == nil {
		matchCtx, cancelMatch := context.WithTimeout(ctx, 10*time.Second)
		_ = store.WaitCatalogMatch(matchCtx, 1)
		cancelMatch()
	}
	if err := db.markInitialized("joined", peerID, bundle); err != nil {
		return err
	}
	db.triggerAllTableChangeCallbacks()
	return nil
}

// AuthorizeMember adds or updates a peer/device/persona public key in the
// database's live Cedar swarmion_members table so its signed writes are
// cryptographically authorized across all peers.
func (db *DB) AuthorizeMember(ctx context.Context, publicKeyBase64 string, role string) error {
	authorID, err := AuthorIDFromPublicKeyString(publicKeyBase64)
	if err != nil {
		return err
	}
	localAuthor, err := db.AuthorID()
	if err != nil {
		return err
	}
	role = strings.ToLower(strings.TrimSpace(role))
	switch role {
	case "", cedar.RoleAdmin:
		role = cedar.RoleAdmin
	case cedar.RoleWriter, cedar.RoleRestricted:
	default:
		return fmt.Errorf("unsupported cedar role %q", role)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var existing int
	_ = db.ReadRows(ctx, "SELECT COUNT(*) FROM swarmion_members WHERE author_key = ?", []any{authorID.String()}, func(rows *sql.Rows) error {
		if rows.Next() {
			return rows.Scan(&existing)
		}
		return nil
	})
	if existing > 0 {
		_, err = db.ExecContext(ctx,
			"UPDATE swarmion_members SET role = ?, status = ?, granted_by = ? WHERE author_key = ?",
			role, cedar.StatusActive, localAuthor.String(), authorID.String(),
		)
		return err
	}
	_, err = db.ExecContext(ctx,
		"INSERT INTO swarmion_members (author_key, role, status, granted_by) VALUES (?, ?, ?, ?)",
		authorID.String(), role, cedar.StatusActive, localAuthor.String(),
	)
	return err
}

// GrantTableAccess inserts an explicit Cedar table-level grant for granteeKey.
func (db *DB) GrantTableAccess(ctx context.Context, publicKeyBase64, table, action string) error {
	grantee, err := AuthorIDFromPublicKeyString(publicKeyBase64)
	if err != nil {
		return err
	}
	grantor, err := db.AuthorID()
	if err != nil {
		return err
	}
	grantID := fmt.Sprintf("g-%s-%s-%s", grantee.String()[:12], strings.ToLower(strings.TrimSpace(table)), strings.ToLower(strings.TrimSpace(action)))
	_, err = db.ExecContext(ctx,
		"INSERT INTO swarmion_grants (grant_id, grantor_key, grantee_key, scope_table, action, status) VALUES (?, ?, ?, ?, ?, ?)",
		grantID, grantor.String(), grantee.String(), strings.ToLower(strings.TrimSpace(table)), strings.ToLower(strings.TrimSpace(action)), cedar.StatusActive,
	)
	return err
}

// ListCedarMembers returns all rows from the live Cedar swarmion_members table.
func (db *DB) ListCedarMembers(ctx context.Context) ([]CedarMember, error) {
	var out []CedarMember
	err := db.ReadRows(ctx, "SELECT author_key, role, status, granted_by FROM swarmion_members ORDER BY author_key", nil, func(rows *sql.Rows) error {
		for rows.Next() {
			var m CedarMember
			if err := rows.Scan(&m.AuthorKey, &m.Role, &m.Status, &m.GrantedBy); err != nil {
				return err
			}
			out = append(out, m)
		}
		return nil
	})
	return out, err
}

// ListCedarPolicies returns all rows from the live Cedar swarmion_policies table.
func (db *DB) ListCedarPolicies(ctx context.Context) ([]CedarPolicy, error) {
	var out []CedarPolicy
	err := db.ReadRows(ctx, "SELECT id, source FROM swarmion_policies ORDER BY id", nil, func(rows *sql.Rows) error {
		for rows.Next() {
			var p CedarPolicy
			if err := rows.Scan(&p.ID, &p.Source); err != nil {
				return err
			}
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

// CreateEpochCheckpoint flushes pending local writes and certifies a new
// Swarmion epoch cut via Cedar Action::"cut", freezing the closed epoch into
// the immutable archive and starting a fresh successor epoch.
func (db *DB) CreateEpochCheckpoint(ctx context.Context) (EpochCheckpoint, error) {
	store, err := db.currentStore()
	if err != nil {
		return EpochCheckpoint{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := store.Cuts().CutTo(ctx, swarmion.CutTarget{}); err != nil {
		return EpochCheckpoint{}, fmt.Errorf("create certified epoch checkpoint: %w", err)
	}
	active := store.Cuts().Active()
	db.triggerRuntimeChangeCallbacks()
	return EpochCheckpoint{
		EpochSeq:      active.EpochSeq,
		EpochID:       digestString(active.EpochID),
		GenesisCommit: hashString(active.Genesis.Commit),
		GenesisRoot:   hashString(active.Genesis.Root),
	}, nil
}

// ExportCheckpointBundle exports the active successor epoch checkpoint bundle
// for Continuity recovery kits and fast peer bootstrapping.
func (db *DB) ExportCheckpointBundle(ctx context.Context) (*swarmion.CheckpointBundle, error) {
	store, err := db.currentStore()
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return store.Cuts().ExportCheckpoint(ctx)
}

// waitForOrganisation blocks until the organisation row has synced in.
func (db *DB) waitForOrganisation(ctx context.Context) error {
	store, err := db.currentStore()
	if err != nil {
		return err
	}
	changes, stop := store.Changes()
	defer stop()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		var count int
		if err := store.QueryRow(ctx, "SELECT COUNT(*) FROM organisations").Scan(&count); err == nil && count > 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("organisation did not sync: %w", ctx.Err())
		case <-changes:
		case <-ticker.C:
		}
	}
}

func (db *DB) storeDir() string {
	return filepath.Join(db.workingDir, db.name+storeDirSuffix)
}

func (db *DB) markerPath() string {
	return filepath.Join(db.storeDir(), initializedMarker)
}

func (db *DB) genesisPath() string {
	return filepath.Join(db.storeDir(), genesisBundleFile)
}

func (db *DB) markerExists() bool {
	return fileExists(db.markerPath())
}

func (db *DB) persistGenesis(bundle *swarmion.GenesisBundle) error {
	if bundle == nil {
		return fmt.Errorf("genesis bundle is nil")
	}
	if err := os.MkdirAll(db.storeDir(), 0o700); err != nil {
		return fmt.Errorf("create store dir: %w", err)
	}
	raw, err := json.Marshal(bundle)
	if err != nil {
		return fmt.Errorf("marshal genesis bundle: %w", err)
	}
	tmp := db.genesisPath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("write genesis bundle: %w", err)
	}
	if err := os.Rename(tmp, db.genesisPath()); err != nil {
		return fmt.Errorf("install genesis bundle: %w", err)
	}
	return nil
}

func (db *DB) loadPersistedGenesis() (*swarmion.GenesisBundle, error) {
	raw, err := os.ReadFile(db.genesisPath())
	if err != nil {
		return nil, err
	}
	var bundle swarmion.GenesisBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return nil, fmt.Errorf("decode persisted genesis bundle: %w", err)
	}
	return &bundle, nil
}

func (db *DB) markInitialized(mode, fromPeer string, bundle *swarmion.GenesisBundle) error {
	if err := db.persistGenesis(bundle); err != nil {
		return err
	}
	record, err := json.MarshalIndent(initializedRecord{
		InitializedAt: time.Now().UTC(),
		Mode:          mode,
		FromPeer:      fromPeer,
		GenesisDigest: digestString(bundle.Digest),
	}, "", "  ")
	if err != nil {
		return err
	}
	tmp := db.markerPath() + ".tmp"
	if err := os.WriteFile(tmp, record, 0o600); err != nil {
		return fmt.Errorf("write initialized marker: %w", err)
	}
	if err := os.Rename(tmp, db.markerPath()); err != nil {
		return fmt.Errorf("install initialized marker: %w", err)
	}
	db.mu.Lock()
	db.genesis = bundle
	db.initialized = true
	db.mu.Unlock()
	return nil
}

// openStore opens the transport session and the Swarmion store once.
func (db *DB) openStore(ctx context.Context, bundle *swarmion.GenesisBundle) error {
	db.openMu.Lock()
	defer db.openMu.Unlock()
	db.mu.Lock()
	if db.store != nil {
		db.mu.Unlock()
		return nil
	}
	db.mu.Unlock()

	if bundle == nil {
		return fmt.Errorf("genesis bundle is required to open swarmion store")
	}
	identity, swSigner, err := newSwarmionSigningIdentity(db.signer)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(db.storeDir(), 0o700); err != nil {
		return fmt.Errorf("create store dir: %w", err)
	}
	session, err := swarmiontransport.OpenSession(ctx, swarmiontransport.SessionConfig{
		Link:            db.link,
		Identity:        identity,
		DerivePeerID:    swarmionlibp2p.DerivePeerID,
		VerifySignature: swarmionlibp2p.VerifySignature,
	})
	if err != nil {
		return fmt.Errorf("open swarmion transport session: %w", err)
	}
	plugin := cedar.Plugin(cedar.Config{Database: bundle.Database})
	store, err := swarmion.Open(ctx, swarmion.Config{
		Dir:     db.storeDir(),
		Genesis: bundle,
		BranchConfig: swarmion.BranchConfig{
			Signer:        swSigner,
			Transport:     session,
			Authorizer:    plugin,
			OfflinePolicy: swarmion.AutoDraftAfterPeerSeen,
			Archive:       swarmion.ArchivePolicy{RetainAll: true},
		},
	})
	if err != nil {
		closeSession(session)
		return fmt.Errorf("open swarmion store: %w", err)
	}
	readDB, err := sqlread.Open(store)
	if err != nil {
		_ = store.Close()
		closeSession(session)
		return fmt.Errorf("open read-only database/sql adapter: %w", err)
	}
	configureEmbeddedSQLDB(readDB)

	watchCtx, stopWatch := context.WithCancel(context.Background())
	watchDone := make(chan struct{})
	db.mu.Lock()
	db.session = session
	db.store = store
	db.sqldb = readDB
	db.genesis = bundle
	db.generation++
	db.stopWatch = stopWatch
	db.watchDone = watchDone
	db.mu.Unlock()
	go db.watchStore(watchCtx, store, watchDone)
	return nil
}

func configureEmbeddedSQLDB(sqldb *sql.DB) {
	if sqldb == nil {
		return
	}
	sqldb.SetMaxOpenConns(8)
	sqldb.SetMaxIdleConns(8)
	sqldb.SetConnMaxLifetime(0)
	sqldb.SetConnMaxIdleTime(0)
}

func closeSession(session *swarmiontransport.Session) {
	if session == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	if err := session.Close(ctx); err != nil {
		notifyLog.Warnf("close swarmion transport session: %v", err)
	}
}

// watchStore turns Swarmion's coalesced change notifications into Protos
// change callbacks, and reads write outcomes to record flips.
func (db *DB) watchStore(ctx context.Context, store *swarmion.DB, done chan struct{}) {
	defer close(done)
	changes, stop := store.Changes()
	defer stop()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-changes:
			if !ok {
				return
			}
			db.drainOutcomes(ctx, store)
			db.triggerAllTableChangeCallbacks()
			db.triggerRuntimeChangeCallbacks()
		}
	}
}

func (db *DB) currentStore() (*swarmion.DB, error) {
	if db == nil {
		return nil, ErrNotInitialized
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.store == nil {
		return nil, ErrNotInitialized
	}
	return db.store, nil
}

func (db *DB) Close() error {
	if db == nil {
		return nil
	}
	db.openMu.Lock()
	defer db.openMu.Unlock()
	db.mu.Lock()
	store, session, readDB, stopWatch, watchDone := db.store, db.session, db.sqldb, db.stopWatch, db.watchDone
	db.store, db.session, db.sqldb, db.stopWatch, db.watchDone = nil, nil, nil, nil, nil
	db.initialized = false
	db.mu.Unlock()
	if stopWatch != nil {
		stopWatch()
		<-watchDone
	}
	var errs []error
	if readDB != nil {
		if err := readDB.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close sql adapter: %w", err))
		}
	}
	if store != nil {
		if err := store.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close swarmion store: %w", err))
		}
	}
	closeSession(session)
	return errors.Join(errs...)
}

func (db *DB) Initialized() bool {
	if db == nil {
		return false
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	return db.initialized
}

func (db *DB) RepositoryReadiness() RepositoryReadiness {
	if db == nil {
		return RepositoryReadiness{}
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	return RepositoryReadiness{Initialized: db.initialized, ExistingRepository: db.initialized}
}

// PrepareSwarmionShutdown folds and materializes every open write.
func (db *DB) PrepareSwarmionShutdown(ctx context.Context) error {
	if _, err := db.currentStore(); err != nil {
		return nil
	}
	return db.Flush(ctx)
}

// Flush folds and materializes every open write now, so Head and At see them.
func (db *DB) Flush(ctx context.Context) error {
	store, err := db.currentStore()
	if err != nil {
		return err
	}
	return store.Flush(ctx)
}

// Observe returns Swarmion's atomic wait-free observation snapshot.
func (db *DB) Observe() (swarmion.Observation, bool) {
	store, err := db.currentStore()
	if err != nil {
		return swarmion.Observation{}, false
	}
	return store.Observe(), true
}

// SwarmionRuntimeGeneration counts store opens in this process.
func (db *DB) SwarmionRuntimeGeneration() (uint64, bool) {
	if db == nil {
		return 0, false
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	return db.generation, db.store != nil
}

// SwarmionStatus is a point-in-time view of the store, its certified epoch,
// archive depth, sync progress, and neighbours.
type SwarmionStatus struct {
	PeerID             string
	GenesisDigest      string
	Head               swarmion.Checkpoint
	ActiveEpoch        swarmion.ActiveEpoch
	Observation        swarmion.Observation
	CutSummary         swarmion.CutSummary
	ArchivedEpochs     int
	ParkedDrafts       int
	ParticipatingPeers []string
	RoutedPeers        []string
	Metrics            swarmion.Metrics
	JournalBytes       int64
	LastError          string
}

func (db *DB) SwarmionStatus(ctx context.Context) (SwarmionStatus, bool) {
	if db == nil {
		return SwarmionStatus{}, false
	}
	db.mu.Lock()
	store, session, bundle := db.store, db.session, db.genesis
	db.mu.Unlock()
	if store == nil || session == nil {
		return SwarmionStatus{}, false
	}
	obs := store.Observe()
	status := SwarmionStatus{
		PeerID:             session.ID(),
		Head:               obs.Head,
		ActiveEpoch:        obs.Epoch,
		Observation:        obs,
		CutSummary:         store.Cuts().Summary(),
		ParkedDrafts:       len(store.Drafts().Parked()),
		ParticipatingPeers: session.ParticipatingPeers(),
		RoutedPeers:        session.RoutedPeers(),
		Metrics:            obs.Metrics,
	}
	if bundle != nil {
		status.GenesisDigest = digestString(bundle.Digest)
	}
	if status.Head.IsZero() {
		if head, err := store.Head(ctx); err == nil {
			status.Head = head
		}
	}
	if repo := store.Repo(); repo != nil {
		if bytes, err := repo.JournalBytes(); err == nil {
			status.JournalBytes = bytes
		}
	}
	if ctx != nil {
		if arch, err := store.Archive().Status(ctx); err == nil {
			status.ArchivedEpochs = len(arch.Epochs)
		}
	}
	if err := store.LastError(); err != nil {
		status.LastError = err.Error()
	}
	return status, true
}

// ParticipatingPeerIDs lists the neighbours this peer currently syncs with.
func (db *DB) ParticipatingPeerIDs() []string {
	if db == nil {
		return nil
	}
	db.mu.Lock()
	session := db.session
	db.mu.Unlock()
	if session == nil {
		return nil
	}
	return session.ParticipatingPeers()
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// LocalPeerID is this peer's transport identity.
func (db *DB) LocalPeerID() string {
	if db == nil || db.link == nil {
		return ""
	}
	return db.link.LocalPeer()
}

func hashString(h swarmion.Hash) string {
	if h.IsZero() {
		return ""
	}
	return h.String()
}

func eventIDString(id swarmion.EventID) string {
	if id.IsZero() {
		return ""
	}
	return id.String()
}

func digestString(d swarmion.Digest) string {
	if d == (swarmion.Digest{}) {
		return ""
	}
	return fmt.Sprintf("%x", d[:])
}
