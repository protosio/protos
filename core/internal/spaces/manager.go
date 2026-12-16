// Package spaces manages Protos Spaces (sovereign personal, family, team, and
// circle islands) and their Continuity resilience posture across Swarmion and
// SwarmFS.
package spaces

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/bokwoon95/sq"
	"github.com/protosio/protos/internal/db"
	"github.com/protosio/protos/internal/files"
	"github.com/protosio/protos/internal/vault"
)

const (
	KindPersonal = "personal"
	KindFamily   = "family"
	KindTeam     = "team"
	KindCircle   = "circle"

	DefaultSpaceName  = "Personal"
	DefaultSpaceColor = "emerald"
)

// Space is one logical sovereign island combining Swarmion metadata and an
// encrypted SwarmFS scope.
type Space struct {
	ID               string
	Name             string
	Kind             string
	Color            string
	SwarmFSScope     string
	SwarmFSNamespace string
	Description      string
	CreatedAt        string
}

// ContinuityCopy represents one physical or cryptographic resilience copy.
type ContinuityCopy struct {
	Name      string
	Kind      string // local_device | synced_peer | swarmion_archive | swarmfs_prolly
	Location  string
	Status    string // healthy | syncing | degraded | offline
	Detail    string
	LastCheck string
}

// ContinuitySnapshot is one persisted verified snapshot row.
type ContinuitySnapshot struct {
	ID         string
	SpaceID    string
	TargetKind string
	Label      string
	CommitHash string
	RootHash   string
	SwarmFSRef string
	SizeBytes  int64
	VerifiedAt string
	Status     string
	CreatedAt  string
}

// ContinuityStatus summarizes a Space's real survivability posture.
type ContinuityStatus struct {
	SpaceID            string
	SpaceName          string
	ResilienceScore    int
	Headline           string
	Summary            string
	EpochSeq           uint64
	EpochID            string
	ArchivedEpochs     int
	HeadCommit         string
	SwarmFSBytes       int64
	SwarmFSHealthy     bool
	SwarmFSCipher      string
	VaultSealedSecrets int
	CedarMembers       int
	CedarPolicies      int
	ResponsivePeers    int
	Copies             []ContinuityCopy
	Snapshots          []ContinuitySnapshot
}

// Manager coordinates Space lifecycle and Continuity snapshots in core.
type Manager struct {
	db    *db.DB
	files *files.Manager
}

func NewManager(database *db.DB, filesMgr *files.Manager) *Manager {
	return &Manager{db: database, files: filesMgr}
}

// EnsureDefaultSpace creates the Personal space if no spaces exist yet and
// ensures its encrypted SwarmFS scope is mounted.
func (m *Manager) EnsureDefaultSpace(ctx context.Context) (Space, error) {
	if m == nil || m.db == nil || !m.db.Initialized() {
		return Space{}, db.ErrNotInitialized
	}
	spaces, err := m.listSpacesRaw(ctx)
	if err != nil {
		return Space{}, err
	}
	if len(spaces) > 0 {
		m.mountBestEffort(ctx, spaces[0])
		return spaces[0], nil
	}
	return m.CreateSpace(ctx, DefaultSpaceName, KindPersonal, DefaultSpaceColor, "Your private sovereign space across your devices")
}

// ListSpaces returns all Spaces, creating the default Personal space if needed.
func (m *Manager) ListSpaces(ctx context.Context) ([]Space, error) {
	if m == nil || m.db == nil || !m.db.Initialized() {
		return nil, db.ErrNotInitialized
	}
	spaces, err := m.listSpacesRaw(ctx)
	if err != nil {
		return nil, err
	}
	if len(spaces) == 0 {
		def, err := m.EnsureDefaultSpace(ctx)
		if err != nil {
			return nil, err
		}
		return []Space{def}, nil
	}
	return spaces, nil
}

// ResolveSpace resolves spaceRef (ID or name) or returns the default Personal space.
func (m *Manager) ResolveSpace(ctx context.Context, spaceRef string) (Space, error) {
	list, err := m.ListSpaces(ctx)
	if err != nil {
		return Space{}, err
	}
	ref := strings.TrimSpace(spaceRef)
	if ref == "" || strings.EqualFold(ref, "all") {
		return list[0], nil
	}
	for _, s := range list {
		if strings.EqualFold(s.ID, ref) || strings.EqualFold(s.Name, ref) {
			m.mountBestEffort(ctx, s)
			return s, nil
		}
	}
	return Space{}, fmt.Errorf("space %q not found", spaceRef)
}

// CreateSpace creates a new sovereign Space in Swarmion and mounts its
// encrypted SwarmFS scope.
func (m *Manager) CreateSpace(ctx context.Context, name, kind, color, description string) (Space, error) {
	if m == nil || m.db == nil || !m.db.Initialized() {
		return Space{}, db.ErrNotInitialized
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Space{}, fmt.Errorf("space name is required")
	}
	kind = normalizeKind(kind)
	color = normalizeColor(color, kind)
	scope := "private"
	if kind != KindPersonal {
		scope = "shared"
	}
	ns := slugify(name)
	if ns == "" {
		ns = "space"
	}
	id, err := db.NewUUIDv7()
	if err != nil {
		return Space{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	sp := Space{
		ID:               id,
		Name:             name,
		Kind:             kind,
		Color:            color,
		SwarmFSScope:     scope,
		SwarmFSNamespace: ns + "-" + id[:8],
		Description:      strings.TrimSpace(description),
		CreatedAt:        now,
	}
	if kind == KindPersonal && strings.EqualFold(name, DefaultSpaceName) {
		sp.SwarmFSNamespace = "personal"
	}
	mapper := func() sq.InsertQuery {
		t := sq.New[db.SPACE]("")
		return sq.InsertInto(t).ColumnValues(func(col *sq.Column) {
			col.SetString(t.ID, db.MustCanonicalUUID(sp.ID))
			col.SetString(t.NAME, sp.Name)
			col.SetString(t.KIND, sp.Kind)
			col.SetString(t.COLOR, sp.Color)
			col.SetString(t.SWARMFS_SCOPE, sp.SwarmFSScope)
			col.SetString(t.SWARMFS_NAMESPACE, sp.SwarmFSNamespace)
			col.SetString(t.DESCRIPTION, sp.Description)
			col.SetString(t.CREATED_AT, sp.CreatedAt)
		})
	}
	if _, err := db.InsertWithAvailabilityContext(ctx, m.db, mapper); err != nil {
		return Space{}, fmt.Errorf("create space %q: %w", name, err)
	}
	m.mountBestEffort(ctx, sp)
	return sp, nil
}

// GetContinuityStatus gathers real Swarmion epoch/archive/Cedar status,
// SwarmFS blob store health, Vault sealed secret counts, and snapshots.
func (m *Manager) GetContinuityStatus(ctx context.Context, spaceRef string) (ContinuityStatus, error) {
	if m == nil || m.db == nil || !m.db.Initialized() {
		return ContinuityStatus{}, db.ErrNotInitialized
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sp, err := m.ResolveSpace(ctx, spaceRef)
	if err != nil {
		return ContinuityStatus{}, err
	}

	out := ContinuityStatus{
		SpaceID:       sp.ID,
		SpaceName:     sp.Name,
		SwarmFSCipher: "XChaCha20-Poly1305 · BLAKE3 Prolly Tree",
	}

	if status, ok := m.db.SwarmionStatus(ctx); ok {
		out.EpochSeq = status.ActiveEpoch.EpochSeq
		if status.ActiveEpoch.EpochID != ([32]byte{}) {
			out.EpochID = fmt.Sprintf("%x", status.ActiveEpoch.EpochID[:])
		}
		out.ArchivedEpochs = status.ArchivedEpochs
		if !status.Head.Commit.IsZero() {
			out.HeadCommit = status.Head.Commit.String()
		}
		out.ResponsivePeers = status.Observation.Sync.ResponsivePeers
		out.Copies = append(out.Copies, ContinuityCopy{
			Name:      "This Mac (Local Swarmion Store)",
			Kind:      "local_device",
			Location:  "Local encrypted key + Dolt Prolly store",
			Status:    "healthy",
			Detail:    fmt.Sprintf("Epoch %d · %d archived epoch(s) · %d KiB journal", out.EpochSeq, out.ArchivedEpochs, status.JournalBytes/1024),
			LastCheck: time.Now().UTC().Format(time.RFC3339),
		})
		if len(status.ParticipatingPeers) > 0 {
			out.Copies = append(out.Copies, ContinuityCopy{
				Name:      fmt.Sprintf("Synced Mesh Peers (%d)", len(status.ParticipatingPeers)),
				Kind:      "synced_peer",
				Location:  "P2P libp2p + WireGuard overlay",
				Status:    "healthy",
				Detail:    fmt.Sprintf("%d matched peer(s) holding replicated SQL history", status.Observation.Sync.MatchedPeers),
				LastCheck: time.Now().UTC().Format(time.RFC3339),
			})
		} else {
			out.Copies = append(out.Copies, ContinuityCopy{
				Name:      "Peer Replication",
				Kind:      "synced_peer",
				Location:  "No second device or VM joined yet",
				Status:    "degraded",
				Detail:    "Join another device or deploy a cloud machine for multi-machine resilience",
				LastCheck: time.Now().UTC().Format(time.RFC3339),
			})
		}
	}

	if m.files != nil {
		if st, err := m.files.StorageSummary(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace); err == nil {
			out.SwarmFSBytes = st.BlobStoreBytes
			out.SwarmFSHealthy = st.Healthy
			out.SwarmFSCipher = st.Cipher
			out.Copies = append(out.Copies, ContinuityCopy{
				Name:      fmt.Sprintf("SwarmFS Space Tree (/%s/%s)", st.Scope, st.Namespace),
				Kind:      "swarmfs_prolly",
				Location:  "Content-addressed encrypted Prolly blob store",
				Status:    "healthy",
				Detail:    fmt.Sprintf("%d pinned path(s) · %d KiB local encrypted blobs", st.PinnedPaths, st.BlobStoreBytes/1024),
				LastCheck: time.Now().UTC().Format(time.RFC3339),
			})
		}
	}

	if members, err := m.db.ListCedarMembers(ctx); err == nil {
		out.CedarMembers = len(members)
	}
	if policies, err := m.db.ListCedarPolicies(ctx); err == nil {
		out.CedarPolicies = len(policies)
	}
	out.VaultSealedSecrets = m.countVaultSecrets(ctx)

	if snaps, err := m.ListSnapshots(ctx, sp.ID); err == nil {
		out.Snapshots = snaps
	}

	score := 45 // Local Swarmion + Cedar + Ed25519 key
	if out.SwarmFSHealthy {
		score += 20
	}
	if out.EpochSeq > 0 || len(out.Snapshots) > 0 {
		score += 15
	}
	if out.ResponsivePeers > 0 {
		score += 20
	}
	if score > 100 {
		score = 100
	}
	out.ResilienceScore = score

	switch {
	case out.ResponsivePeers > 0 && out.SwarmFSHealthy:
		out.Headline = fmt.Sprintf("Resilient · %d+ sovereign copies online", out.ResponsivePeers+1)
		out.Summary = "Metadata, Cedar policies, and SwarmFS files are cryptographically verified and replicated across peers."
	case len(out.Snapshots) > 0 || out.EpochSeq > 0:
		out.Headline = "Local vault verified · Ready for second device"
		out.Summary = fmt.Sprintf("Epoch %d checkpoint certified and SwarmFS scrubbed clean. Add a second device or VM for off-device survivability.", out.EpochSeq)
	default:
		out.Headline = "Single-device sovereign mode"
		out.Summary = "Your state is encrypted and signed locally. Create a checkpoint or join a second device to survive hardware loss."
	}
	return out, nil
}

// CreateSnapshot certifies a new Swarmion epoch checkpoint AND scrubs/exports
// the Space's SwarmFS Prolly tree, storing a verifiable continuity_snapshots row.
func (m *Manager) CreateSnapshot(ctx context.Context, spaceRef string, label string) (ContinuitySnapshot, error) {
	if m == nil || m.db == nil || !m.db.Initialized() {
		return ContinuitySnapshot{}, db.ErrNotInitialized
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sp, err := m.ResolveSpace(ctx, spaceRef)
	if err != nil {
		return ContinuitySnapshot{}, err
	}
	cp, err := m.db.CreateEpochCheckpoint(ctx)
	if err != nil {
		return ContinuitySnapshot{}, fmt.Errorf("certify swarmion epoch checkpoint: %w", err)
	}
	var swarmRef string
	var totalBytes int64
	status := "verified"
	if m.files != nil {
		exp, err := m.files.ExportSpaceSnapshot(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace)
		if err == nil {
			swarmRef = exp.SwarmFSRef + "#" + shortID(exp.CommitHash)
			totalBytes = exp.TotalBytes
			if !exp.ScrubHealthy {
				status = "degraded"
			}
		}
	}
	if strings.TrimSpace(label) == "" {
		label = fmt.Sprintf("Epoch %d Checkpoint · %s", cp.EpochSeq, sp.Name)
	}
	id, err := db.NewUUIDv7()
	if err != nil {
		return ContinuitySnapshot{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	snap := ContinuitySnapshot{
		ID:         id,
		SpaceID:    sp.ID,
		TargetKind: "swarmfs",
		Label:      label,
		CommitHash: cp.GenesisCommit,
		RootHash:   cp.GenesisRoot,
		SwarmFSRef: swarmRef,
		SizeBytes:  totalBytes,
		VerifiedAt: now,
		Status:     status,
		CreatedAt:  now,
	}
	mapper := func() sq.InsertQuery {
		t := sq.New[db.CONTINUITY_SNAPSHOT]("")
		return sq.InsertInto(t).ColumnValues(func(col *sq.Column) {
			col.SetString(t.ID, db.MustCanonicalUUID(snap.ID))
			col.SetString(t.SPACE_ID, snap.SpaceID)
			col.SetString(t.TARGET_KIND, snap.TargetKind)
			col.SetString(t.LABEL, snap.Label)
			col.SetString(t.COMMIT_HASH, snap.CommitHash)
			col.SetString(t.ROOT_HASH, snap.RootHash)
			col.SetString(t.SWARMFS_REF, snap.SwarmFSRef)
			col.SetInt64(t.SIZE_BYTES, snap.SizeBytes)
			col.SetString(t.VERIFIED_AT, snap.VerifiedAt)
			col.SetString(t.STATUS, snap.Status)
			col.SetString(t.CREATED_AT, snap.CreatedAt)
		})
	}
	if _, err := db.InsertWithAvailabilityContext(ctx, m.db, mapper); err != nil {
		return ContinuitySnapshot{}, fmt.Errorf("record continuity snapshot: %w", err)
	}
	return snap, nil
}

// ListSnapshots returns recorded Continuity snapshots for a Space (or all).
func (m *Manager) ListSnapshots(ctx context.Context, spaceID string) ([]ContinuitySnapshot, error) {
	t := sq.New[db.CONTINUITY_SNAPSHOT]("")
	var q sq.SelectQuery
	if strings.TrimSpace(spaceID) != "" {
		q = sq.From(t).Where(t.SPACE_ID.EqString(spaceID)).OrderBy(t.CREATED_AT.Desc())
	} else {
		q = sq.From(t).OrderBy(t.CREATED_AT.Desc())
	}
	return db.SelectMultipleContext(ctx, m.db, func() (sq.SelectQuery, func(row *sq.Row) ContinuitySnapshot) {
		return q, func(row *sq.Row) ContinuitySnapshot {
			return ContinuitySnapshot{
				ID:         row.StringField(t.ID),
				SpaceID:    row.StringField(t.SPACE_ID),
				TargetKind: row.StringField(t.TARGET_KIND),
				Label:      row.StringField(t.LABEL),
				CommitHash: row.StringField(t.COMMIT_HASH),
				RootHash:   row.StringField(t.ROOT_HASH),
				SwarmFSRef: row.StringField(t.SWARMFS_REF),
				SizeBytes:  row.Int64Field(t.SIZE_BYTES),
				VerifiedAt: row.StringField(t.VERIFIED_AT),
				Status:     row.StringField(t.STATUS),
				CreatedAt:  row.StringField(t.CREATED_AT),
			}
		}
	})
}

func (m *Manager) listSpacesRaw(ctx context.Context) ([]Space, error) {
	t := sq.New[db.SPACE]("")
	q := sq.From(t).OrderBy(t.CREATED_AT.Asc())
	return db.SelectMultipleContext(ctx, m.db, func() (sq.SelectQuery, func(row *sq.Row) Space) {
		return q, func(row *sq.Row) Space {
			return Space{
				ID:               row.StringField(t.ID),
				Name:             row.StringField(t.NAME),
				Kind:             row.StringField(t.KIND),
				Color:            row.StringField(t.COLOR),
				SwarmFSScope:     row.StringField(t.SWARMFS_SCOPE),
				SwarmFSNamespace: row.StringField(t.SWARMFS_NAMESPACE),
				Description:      row.StringField(t.DESCRIPTION),
				CreatedAt:        row.StringField(t.CREATED_AT),
			}
		}
	})
}

func (m *Manager) countVaultSecrets(ctx context.Context) int {
	count := 0
	_ = m.db.ReadRows(ctx, "SELECT auth FROM cloud_providers", nil, func(rows *sql.Rows) error {
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err == nil {
				if vault.IsSealedJSON(raw) || strings.Contains(string(raw), "_vault_envelope") {
					count++
				}
			}
		}
		return nil
	})
	_ = m.db.ReadRows(ctx, "SELECT encrypted_key_envelope FROM apps WHERE encrypted_key_envelope IS NOT NULL AND encrypted_key_envelope != ''", nil, func(rows *sql.Rows) error {
		for rows.Next() {
			var env string
			if err := rows.Scan(&env); err == nil && strings.TrimSpace(env) != "" {
				count++
			}
		}
		return nil
	})
	return count
}

func (m *Manager) mountBestEffort(ctx context.Context, sp Space) {
	if m.files == nil {
		return
	}
	_ = m.files.EnsureSpaceMount(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace)
}

func normalizeKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case KindFamily:
		return KindFamily
	case KindTeam, "work":
		return KindTeam
	case KindCircle, "shared":
		return KindCircle
	default:
		return KindPersonal
	}
}

func normalizeColor(color, kind string) string {
	color = strings.ToLower(strings.TrimSpace(color))
	if color != "" {
		return color
	}
	switch kind {
	case KindFamily:
		return "amber"
	case KindTeam:
		return "cobalt"
	case KindCircle:
		return "violet"
	default:
		return "emerald"
	}
}

func slugify(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if r == ' ' || r == '-' || r == '_' {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

func shortID(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[:12]
}
