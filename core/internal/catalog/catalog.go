// Package catalog provides Protos's curated CUE-validated sovereign App Catalog
// (Always-on server apps, Always-on + App bundles, and On-this-device local
// workspaces) and manages default-deny per-app access grants in Swarmion.
package catalog

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/bokwoon95/sq"
	"github.com/protosio/protos/internal/db"
)

const (
	ModeAlwaysOn        = "always_on"
	ModeAlwaysOnPlusApp = "always_on_plus_app"
	ModeOnDevice        = "on_device"
)

// Item describes one curated sovereign app in the Protos App Catalog.
type Item struct {
	ID           string
	Name         string
	Category     string
	Mode         string // always_on | always_on_plus_app | on_device
	Summary      string
	InstallerRef string
	WebPort      int
	Persistence  bool
	Permissions  []string
	ManifestCUE  string
}

// AppGrant is one explicit default-deny access grant stored in app_grants.
type AppGrant struct {
	ID          string
	AppID       string
	SpaceID     string
	SubjectKind string // user | persona | app
	SubjectID   string
	Capability  string // open | admin | read_api | write_api
	GrantedBy   string
	CreatedAt   string
}

var curatedCatalog = []Item{
	{
		ID:           "immich",
		Name:         "Immich Photos",
		Category:     "Photos & Media",
		Mode:         ModeAlwaysOnPlusApp,
		Summary:      "Self-hosted photo and video library with private mesh access and automatic SwarmFS backups.",
		InstallerRef: "ghcr.io/immich-app/immich-server:release",
		WebPort:      2283,
		Persistence:  true,
		Permissions: []string{
			"Private WireGuard mesh only (zero public ports exposed)",
			"Persistent encrypted volume + Continuity snapshots",
			"Default-deny peer access: only Space members explicitly granted",
		},
		ManifestCUE: `app: {
	id: "immich"
	mode: "always_on_plus_app"
	image: "ghcr.io/immich-app/immich-server:release"
	ports: [{internal: 2283, protocol: "http", public: false}]
	storage: {persistent: true, backup: "swarmfs-daily"}
	network: {default_policy: "deny", allow_space_members: true}
}`,
	},
	{
		ID:           "vaultwarden",
		Name:         "Vaultwarden",
		Category:     "Passwords & Secrets",
		Mode:         ModeAlwaysOnPlusApp,
		Summary:      "Sovereign Bitwarden-compatible password manager reachable only inside your encrypted mesh.",
		InstallerRef: "docker.io/vaultwarden/server:latest",
		WebPort:      80,
		Persistence:  true,
		Permissions: []string{
			"Mesh-only HTTPS over Space CA (zero public internet ports)",
			"Dedicated Yggdrasil IPv6 cryptographic app identity",
			"Zero-knowledge encrypted database backed up to SwarmFS",
		},
		ManifestCUE: `app: {
	id: "vaultwarden"
	mode: "always_on_plus_app"
	image: "docker.io/vaultwarden/server:latest"
	ports: [{internal: 80, protocol: "http", public: false}]
	storage: {persistent: true, backup: "swarmfs-hourly"}
	network: {default_policy: "deny", allow_space_members: true}
}`,
	},
	{
		ID:           "stalwart-mail",
		Name:         "Stalwart Mail",
		Category:     "Communication",
		Mode:         ModeAlwaysOn,
		Summary:      "All-in-one IMAP/SMTP/JMAP sovereign mail server with encrypted mailbox archives.",
		InstallerRef: "docker.io/stalwartlabs/mail-server:latest",
		WebPort:      8080,
		Persistence:  true,
		Permissions: []string{
			"Public SMTP (25/465) required for external email delivery",
			"Admin UI restricted strictly to private WireGuard mesh",
			"Exposes typed CUE mail API for authorized Space personas",
		},
		ManifestCUE: `app: {
	id: "stalwart-mail"
	mode: "always_on"
	image: "docker.io/stalwartlabs/mail-server:latest"
	ports: [{internal: 8080, protocol: "http", public: false}, {internal: 25, protocol: "smtp", public: true}]
	storage: {persistent: true, backup: "swarmfs-daily"}
	network: {default_policy: "deny", allow_space_members: true}
}`,
	},
	{
		ID:           "nextcloud",
		Name:         "Nextcloud Hub",
		Category:     "Collaboration",
		Mode:         ModeAlwaysOnPlusApp,
		Summary:      "Calendar, contacts, docs, and collaborative hub for family or team Spaces.",
		InstallerRef: "docker.io/library/nextcloud:stable",
		WebPort:      80,
		Persistence:  true,
		Permissions: []string{
			"Private mesh access by default; optional public share gateway",
			"Dedicated sandboxed containerd workload + persistent data",
			"Can mount Space SwarmFS folders via capability tokens",
		},
		ManifestCUE: `app: {
	id: "nextcloud"
	mode: "always_on_plus_app"
	image: "docker.io/library/nextcloud:stable"
	ports: [{internal: 80, protocol: "http", public: false}]
	storage: {persistent: true, backup: "swarmfs-daily"}
	network: {default_policy: "deny", allow_space_members: true}
}`,
	},
	{
		ID:           "gitea",
		Name:         "Gitea Forge",
		Category:     "Developer Tools",
		Mode:         ModeAlwaysOn,
		Summary:      "Lightweight self-hosted Git forge and container registry for private repositories.",
		InstallerRef: "docker.io/gitea/gitea:latest",
		WebPort:      3000,
		Persistence:  true,
		Permissions: []string{
			"Private mesh web + SSH git endpoints",
			"Persistent repository volume with Continuity snapshots",
			"Default-deny inter-app traffic unless explicitly granted",
		},
		ManifestCUE: `app: {
	id: "gitea"
	mode: "always_on"
	image: "docker.io/gitea/gitea:latest"
	ports: [{internal: 3000, protocol: "http", public: false}]
	storage: {persistent: true, backup: "swarmfs-daily"}
	network: {default_policy: "deny", allow_space_members: true}
}`,
	},
	{
		ID:           "space-notes",
		Name:         "Space Notes (Local)",
		Category:     "Productivity",
		Mode:         ModeOnDevice,
		Summary:      "Zero-server Markdown notes running directly on your device over encrypted SwarmFS Prolly trees.",
		InstallerRef: "protos://local/space-notes",
		WebPort:      0,
		Persistence:  true,
		Permissions: []string{
			"Runs locally on this device — requires zero cloud VMs",
			"Zero outbound network access",
			"Reads and writes only /Notes inside this Space's SwarmFS tree",
		},
		ManifestCUE: `app: {
	id: "space-notes"
	mode: "on_device"
	runtime: "local-swarmfs"
	storage: {swarmfs_prefix: "/Notes", offline_pin: true}
	network: {default_policy: "deny", egress: "none"}
}`,
	},
}

// List returns the curated sovereign App Catalog.
func List() []Item {
	out := make([]Item, len(curatedCatalog))
	copy(out, curatedCatalog)
	return out
}

// Find returns a catalog entry by ID.
func Find(id string) (Item, bool) {
	id = strings.ToLower(strings.TrimSpace(id))
	for _, item := range curatedCatalog {
		if item.ID == id {
			return item, true
		}
	}
	return Item{}, false
}

// ListGrants returns explicit default-deny grants for appID (or all grants if empty).
func ListGrants(ctx context.Context, database *db.DB, appID string) ([]AppGrant, error) {
	if database == nil || !database.Initialized() {
		return nil, db.ErrNotInitialized
	}
	t := sq.New[db.APP_GRANT]("")
	var q sq.SelectQuery
	if strings.TrimSpace(appID) != "" {
		q = sq.From(t).Where(t.APP_ID.EqString(appID)).OrderBy(t.CREATED_AT.Asc())
	} else {
		q = sq.From(t).OrderBy(t.CREATED_AT.Asc())
	}
	return db.SelectMultipleContext(ctx, database, func() (sq.SelectQuery, func(row *sq.Row) AppGrant) {
		return q, func(row *sq.Row) AppGrant {
			return AppGrant{
				ID:          row.StringField(t.ID),
				AppID:       row.StringField(t.APP_ID),
				SpaceID:     row.StringField(t.SPACE_ID),
				SubjectKind: row.StringField(t.SUBJECT_KIND),
				SubjectID:   row.StringField(t.SUBJECT_ID),
				Capability:  row.StringField(t.CAPABILITY),
				GrantedBy:   row.StringField(t.GRANTED_BY),
				CreatedAt:   row.StringField(t.CREATED_AT),
			}
		}
	})
}

// SetGrant creates a new explicit access grant for an app.
func SetGrant(ctx context.Context, database *db.DB, appID, spaceID, subjectKind, subjectID, capability, grantedBy string) (AppGrant, error) {
	if database == nil || !database.Initialized() {
		return AppGrant{}, db.ErrNotInitialized
	}
	appID = strings.TrimSpace(appID)
	subjectID = strings.TrimSpace(subjectID)
	if appID == "" || subjectID == "" {
		return AppGrant{}, fmt.Errorf("app_id and subject_id are required")
	}
	if strings.TrimSpace(subjectKind) == "" {
		subjectKind = "user"
	}
	if strings.TrimSpace(capability) == "" {
		capability = "open"
	}
	id, err := db.NewUUIDv7()
	if err != nil {
		return AppGrant{}, err
	}
	g := AppGrant{
		ID:          id,
		AppID:       appID,
		SpaceID:     strings.TrimSpace(spaceID),
		SubjectKind: strings.ToLower(strings.TrimSpace(subjectKind)),
		SubjectID:   subjectID,
		Capability:  strings.ToLower(strings.TrimSpace(capability)),
		GrantedBy:   strings.TrimSpace(grantedBy),
		CreatedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	mapper := func() sq.InsertQuery {
		t := sq.New[db.APP_GRANT]("")
		return sq.InsertInto(t).ColumnValues(func(col *sq.Column) {
			col.SetString(t.ID, db.MustCanonicalUUID(g.ID))
			col.SetString(t.APP_ID, g.AppID)
			col.SetString(t.SPACE_ID, g.SpaceID)
			col.SetString(t.SUBJECT_KIND, g.SubjectKind)
			col.SetString(t.SUBJECT_ID, g.SubjectID)
			col.SetString(t.CAPABILITY, g.Capability)
			col.SetString(t.GRANTED_BY, g.GrantedBy)
			col.SetString(t.CREATED_AT, g.CreatedAt)
		})
	}
	if _, err := db.InsertWithAvailabilityContext(ctx, database, mapper); err != nil {
		return AppGrant{}, err
	}
	return g, nil
}

// RevokeGrant removes an explicit access grant (returning to default-deny).
func RevokeGrant(ctx context.Context, database *db.DB, grantID string) error {
	if database == nil || !database.Initialized() {
		return db.ErrNotInitialized
	}
	_, err := db.DeleteWithAvailabilityContext(ctx, database, func() sq.DeleteQuery {
		t := sq.New[db.APP_GRANT]("")
		return sq.DeleteFrom(t).Where(db.UUIDEq(t.ID, grantID))
	})
	return err
}
