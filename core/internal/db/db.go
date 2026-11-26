// Package db is Protos's database layer on the Swarmion SDK (package
// swarmion at the repository root of github.com/nustiueudinastea/swarmion).
//
// Swarmion is the declarative desired-state layer: every peer may write, and
// writes fold deterministically into one converged SQL state. Placement is
// not final: a write ordered before another (for example one made offline)
// can flip an accepted write to rejected or back. Protos therefore treats the
// database as desired state that reconcilers converge reality towards, makes
// side effects idempotent, and records every flip it observes (see
// outcomes.go) so its real frequency can be measured.
package db

import (
	"context"
	"crypto/ed25519"
	"database/sql"
	_ "embed"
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
	"github.com/nustiueudinastea/swarmion/sqlread"
	swarmiontransport "github.com/nustiueudinastea/swarmion/transport"
	swarmionlibp2p "github.com/nustiueudinastea/swarmion/transport/libp2p"
	"github.com/protosio/protos/internal/util"
)

const (
	// GenesisProfile is the Swarmion trust/schema profile of the Protos
	// database: every author is trusted and secondary indexes are allowed.
	GenesisProfile = swarmion.TrustedAllAuthorsSecondaryIndexes

	storeDirSuffix      = ".swarmion"
	initializedMarker   = "protos-initialized.json"
	initFromPeerTimeout = 45 * time.Second
	defaultWriteTimeout = 30 * time.Second
	closeTimeout        = 10 * time.Second
)

//go:embed genesis/schema.sql
var genesisSchema string

var (
	ErrNotInitialized = errors.New("db is not initialized")

	genesisMu    sync.Mutex
	genesisCache = map[string]*swarmion.GenesisBundle{}
)

// GenesisSchema returns the DDL every Protos peer builds its genesis from.
func GenesisSchema() string { return genesisSchema }

// Genesis returns the Protos genesis bundle for database name. BuildGenesis
// is deterministic, so every peer derives the identical bundle from the
// embedded schema and no bundle needs to be distributed.
func Genesis(name string) (*swarmion.GenesisBundle, error) {
	genesisMu.Lock()
	defer genesisMu.Unlock()
	if bundle, ok := genesisCache[name]; ok {
		return bundle, nil
	}
	bundle, err := swarmion.BuildGenesis(name, genesisSchema, GenesisProfile)
	if err != nil {
		return nil, fmt.Errorf("build Protos genesis: %w", err)
	}
	genesisCache[name] = bundle
	return bundle, nil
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

func newSwarmionSigningIdentity(signer Signer) (swarmionSigningIdentity, ed25519.PrivateKey, error) {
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
	return swarmionSigningIdentity{privateKey: privateKey, publicKey: publicKeyBytes}, ed25519.PrivateKey(raw), nil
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
// BootstrapPending and BootstrapError are kept for callers; joining a peer
// is now a synchronous InitFromPeer call, so they stay unset.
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

type DB struct {
	name       string
	workingDir string
	signer     Signer
	link       swarmiontransport.Link

	openMu sync.Mutex

	mu          sync.Mutex
	session     *swarmiontransport.Session
	store       *swarmion.DB
	sqldb       *sql.DB
	initialized bool
	generation  uint64
	stopWatch   context.CancelFunc
	watchDone   chan struct{}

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
// creates a new organisation or InitFromPeer joins an existing one.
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
	db := &DB{
		name:                 dbName,
		workingDir:           absWorkDir,
		signer:               signer,
		link:                 link,
		tableChangeCallbacks: util.NewMap[string, tableChangeCallback](),
		runtimeCallbacks:     util.NewMap[string, Notifier](),
	}
	db.outcomes.init()
	if legacy := filepath.Join(absWorkDir, dbName, ".dolt"); fileExists(legacy) {
		notifyLog.Warnf("ignoring pre-Swarmion-SDK repository at %s: its data is not migrated", filepath.Dir(legacy))
	}
	if db.markerExists() {
		if err := db.openStore(context.Background()); err != nil {
			return nil, fmt.Errorf("failed to open swarmion db: %w", err)
		}
		db.mu.Lock()
		db.initialized = true
		db.mu.Unlock()
	}
	return db, nil
}

// Init creates a fresh database on this peer, for a new organisation.
func (db *DB) Init() error {
	if db.Initialized() {
		return nil
	}
	if err := db.openStore(context.Background()); err != nil {
		return fmt.Errorf("failed to init swarmion db: %w", err)
	}
	return db.markInitialized("created", "")
}

func (db *DB) InitFromPeer(peerID string, bootstrapPeers []string) error {
	return db.InitFromPeerContext(context.Background(), peerID, bootstrapPeers)
}

// InitFromPeerContext joins the organisation that peerID belongs to. Every
// peer opens the same deterministic genesis, so joining only needs a route to
// the peer; the peer counts as initialized once the organisation has synced.
func (db *DB) InitFromPeerContext(ctx context.Context, peerID string, bootstrapPeers []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if db.Initialized() {
		return nil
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
	if err := db.openStore(ctx); err != nil {
		return fmt.Errorf("failed to open swarmion db for peer %s: %w", peerID, err)
	}
	if err := db.waitForOrganisation(ctx); err != nil {
		return fmt.Errorf("failed to initialize swarmion db from peer %s: %w", peerID, err)
	}
	if err := db.markInitialized("joined", peerID); err != nil {
		return err
	}
	db.triggerAllTableChangeCallbacks()
	return nil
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

func (db *DB) markerExists() bool {
	return fileExists(db.markerPath())
}

func (db *DB) markInitialized(mode, fromPeer string) error {
	bundle, err := Genesis(db.name)
	if err != nil {
		return err
	}
	record, err := json.MarshalIndent(initializedRecord{
		InitializedAt: time.Now().UTC(),
		Mode:          mode,
		FromPeer:      fromPeer,
		GenesisDigest: fmt.Sprintf("%x", bundle.Digest[:]),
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
	db.initialized = true
	db.mu.Unlock()
	return nil
}

// openStore opens the transport session and the Swarmion store once.
func (db *DB) openStore(ctx context.Context) error {
	db.openMu.Lock()
	defer db.openMu.Unlock()
	db.mu.Lock()
	if db.store != nil {
		db.mu.Unlock()
		return nil
	}
	db.mu.Unlock()

	bundle, err := Genesis(db.name)
	if err != nil {
		return err
	}
	identity, key, err := newSwarmionSigningIdentity(db.signer)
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
	store, err := swarmion.Open(ctx, swarmion.Config{
		Dir:       db.storeDir(),
		Database:  db.name,
		Genesis:   bundle,
		Key:       key,
		Transport: session,
		// Peers that can go offline stage drafts instead of signing writes
		// that would land backdated and rewind online peers on reconnect.
		OfflinePolicy: swarmion.AutoDraftAfterPeerSeen,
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

// Flush folds and materializes every open write now, so Head and QueryAt
// see them.
func (db *DB) Flush(ctx context.Context) error {
	store, err := db.currentStore()
	if err != nil {
		return err
	}
	return store.Flush(ctx)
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

// SwarmionStatus is a point-in-time view of the store and its neighbours.
type SwarmionStatus struct {
	PeerID             string
	GenesisDigest      string
	Head               swarmion.Checkpoint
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
	store, session := db.store, db.session
	db.mu.Unlock()
	if store == nil || session == nil {
		return SwarmionStatus{}, false
	}
	status := SwarmionStatus{
		PeerID:             session.ID(),
		ParticipatingPeers: session.ParticipatingPeers(),
		RoutedPeers:        session.RoutedPeers(),
		Metrics:            store.Metrics(),
	}
	if bundle, err := Genesis(db.name); err == nil {
		status.GenesisDigest = fmt.Sprintf("%x", bundle.Digest[:])
	}
	if head, err := store.Head(ctx); err == nil {
		status.Head = head
	}
	if bytes, err := store.JournalBytes(); err == nil {
		status.JournalBytes = bytes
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
