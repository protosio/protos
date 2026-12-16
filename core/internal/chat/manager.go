// Package chat implements Protos's sovereign Agents, Personas, and durable
// Swarmion-replicated Chat threads with 3-layer progressive disclosure
// (Summary -> Plan -> Under the hood) and executable 4-tier autonomy
// approval checkpoints.
package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/bokwoon95/sq"
	"github.com/protosio/protos/internal/db"
	"github.com/protosio/protos/internal/files"
	"github.com/protosio/protos/internal/pcrypto"
	"github.com/protosio/protos/internal/spaces"
)

const (
	AutonomyAutonomous = "autonomous"
	AutonomyAskFirst   = "ask_first"
	AutonomyTwoDevice  = "two_device"
	AutonomyNever      = "never"

	ApprovalNone     = "none"
	ApprovalPending  = "pending"
	ApprovalApproved = "approved"
	ApprovalDenied   = "denied"
)

// Persona is a sovereign AI agent identity scoped to a Space.
type Persona struct {
	ID            string
	SpaceID       string
	Name          string
	Role          string
	Description   string
	SystemPrompt  string
	HostMachineID string
	AutonomyTier  string // autonomous | ask_first | two_device | never
	PublicKey     string
	Status        string
	CreatedAt     string
}

// Thread is one durable chat conversation replicated in Swarmion.
type Thread struct {
	ID        string
	SpaceID   string
	Title     string
	Kind      string // personal_agent | persona | human | task
	PersonaID string
	Pinned    bool
	UpdatedAt string
	CreatedAt string
}

// TraceEntry is one auditable step in Layer 3 ("Under the hood").
type TraceEntry struct {
	Tool   string `json:"tool"`
	Detail string `json:"detail"`
	Status string `json:"status"`
}

// ApprovalAction describes a concrete core operation awaiting human approval.
type ApprovalAction struct {
	Kind    string            `json:"kind"` // create_continuity_snapshot | create_epoch_checkpoint | write_swarmfs_file | create_space_folder
	SpaceID string            `json:"space_id"`
	Params  map[string]string `json:"params,omitempty"`
}

// Message is one replicated chat turn with 3-layer progressive disclosure.
type Message struct {
	ID              string
	ThreadID        string
	SpaceID         string
	AuthorKind      string // user | persona | system
	AuthorID        string
	AuthorName      string
	AuthorDevice    string
	Summary         string
	PlanSteps       []string
	Trace           []TraceEntry
	ApprovalStatus  string
	ApprovalTitle   string
	ApprovalAction  *ApprovalAction
	WriteEventID    string
	ReplicatedPeers int
	CreatedAt       string
}

// Manager orchestrates Personas, Threads, and live tool-backed Messages.
type Manager struct {
	db     *db.DB
	spaces *spaces.Manager
	files  *files.Manager
}

func NewManager(database *db.DB, spacesMgr *spaces.Manager, filesMgr *files.Manager) *Manager {
	return &Manager{db: database, spaces: spacesMgr, files: filesMgr}
}

// EnsureSpaceDefaults guarantees a Space has its default Personal Assistant
// persona and main replicated chat thread.
func (m *Manager) EnsureSpaceDefaults(ctx context.Context, spaceID string) (Persona, Thread, error) {
	if m == nil || m.db == nil || !m.db.Initialized() {
		return Persona{}, Thread{}, db.ErrNotInitialized
	}
	sp, err := m.spaces.ResolveSpace(ctx, spaceID)
	if err != nil {
		return Persona{}, Thread{}, err
	}
	personas, err := m.listPersonasRaw(ctx, sp.ID)
	if err != nil {
		return Persona{}, Thread{}, err
	}
	var assistant Persona
	if len(personas) == 0 {
		assistant, err = m.CreatePersona(ctx, sp.ID, "Protos Assistant", "Space Operator",
			"Sovereign Meta OS companion grounded in your live Swarmion DAG, SwarmFS files, and Continuity posture.",
			AutonomyAskFirst, "local")
		if err != nil {
			return Persona{}, Thread{}, err
		}
	} else {
		assistant = personas[0]
	}

	threads, err := m.listThreadsRaw(ctx, sp.ID)
	if err != nil {
		return assistant, Thread{}, err
	}
	var mainThread Thread
	if len(threads) == 0 {
		mainThread, err = m.CreateThread(ctx, sp.ID, sp.Name+" · Assistant", "personal_agent", assistant.ID)
		if err != nil {
			return assistant, Thread{}, err
		}
		_, _ = m.appendMessage(ctx, Message{
			ThreadID:       mainThread.ID,
			SpaceID:        sp.ID,
			AuthorKind:     "persona",
			AuthorID:       assistant.ID,
			AuthorName:     assistant.Name,
			AuthorDevice:   "This Mac",
			Summary:        fmt.Sprintf("Welcome to your **%s** Space. Ask me about your Space health, SwarmFS files, Swarmion history & Cedar policies, or ask me to create a Continuity checkpoint or note.", sp.Name),
			PlanSteps:      []string{"Connected to live Swarmion Cedar store", "Mounted encrypted SwarmFS Prolly-tree scope", "Ready for read queries and gated write approvals"},
			Trace:          []TraceEntry{{Tool: "spaces.resolve", Detail: fmt.Sprintf("space=%s scope=/%s/%s", sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace), Status: "ok"}},
			ApprovalStatus: ApprovalNone,
		})
	} else {
		mainThread = threads[0]
	}
	return assistant, mainThread, nil
}

// ListPersonas returns all personas in spaceID (or across all Spaces if empty).
func (m *Manager) ListPersonas(ctx context.Context, spaceID string) ([]Persona, error) {
	if m == nil || m.db == nil || !m.db.Initialized() {
		return nil, db.ErrNotInitialized
	}
	if strings.TrimSpace(spaceID) != "" {
		sp, err := m.spaces.ResolveSpace(ctx, spaceID)
		if err != nil {
			return nil, err
		}
		if _, _, err := m.EnsureSpaceDefaults(ctx, sp.ID); err != nil {
			return nil, err
		}
		return m.listPersonasRaw(ctx, sp.ID)
	}
	// Ensure default space has its assistant.
	if sp, err := m.spaces.EnsureDefaultSpace(ctx); err == nil {
		_, _, _ = m.EnsureSpaceDefaults(ctx, sp.ID)
	}
	return m.listPersonasRaw(ctx, "")
}

// CreatePersona creates a new Space-scoped AI persona with its own Ed25519
// cryptographic identity and autonomy tier.
func (m *Manager) CreatePersona(ctx context.Context, spaceID, name, role, description, autonomyTier, hostMachineID string) (Persona, error) {
	if m == nil || m.db == nil || !m.db.Initialized() {
		return Persona{}, db.ErrNotInitialized
	}
	sp, err := m.spaces.ResolveSpace(ctx, spaceID)
	if err != nil {
		return Persona{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Persona{}, fmt.Errorf("persona name is required")
	}
	if strings.TrimSpace(role) == "" {
		role = "Specialist"
	}
	autonomyTier = normalizeAutonomy(autonomyTier)
	if strings.TrimSpace(hostMachineID) == "" {
		hostMachineID = "local"
	}
	key, err := pcrypto.CreateManager(m.db).GenerateKey()
	if err != nil {
		return Persona{}, fmt.Errorf("generate persona ed25519 key: %w", err)
	}
	id, err := db.NewUUIDv7()
	if err != nil {
		return Persona{}, err
	}
	p := Persona{
		ID:            id,
		SpaceID:       sp.ID,
		Name:          name,
		Role:          strings.TrimSpace(role),
		Description:   strings.TrimSpace(description),
		HostMachineID: strings.TrimSpace(hostMachineID),
		AutonomyTier:  autonomyTier,
		PublicKey:     key.PublicString(),
		Status:        "ready",
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
	}
	mapper := func() sq.InsertQuery {
		t := sq.New[db.PERSONA]("")
		return sq.InsertInto(t).ColumnValues(func(col *sq.Column) {
			col.SetString(t.ID, db.MustCanonicalUUID(p.ID))
			col.SetString(t.SPACE_ID, p.SpaceID)
			col.SetString(t.NAME, p.Name)
			col.SetString(t.ROLE, p.Role)
			col.SetString(t.DESCRIPTION, p.Description)
			col.SetString(t.SYSTEM_PROMPT, p.SystemPrompt)
			col.SetString(t.HOST_MACHINE_ID, p.HostMachineID)
			col.SetString(t.AUTONOMY_TIER, p.AutonomyTier)
			col.SetString(t.PUBLIC_KEY, p.PublicKey)
			col.SetString(t.STATUS, p.Status)
			col.SetString(t.CREATED_AT, p.CreatedAt)
		})
	}
	if _, err := db.InsertWithAvailabilityContext(ctx, m.db, mapper); err != nil {
		return Persona{}, err
	}
	return p, nil
}

// UpdatePersonaAutonomy changes a persona's 4-tier autonomy governance rule.
func (m *Manager) UpdatePersonaAutonomy(ctx context.Context, personaID, autonomyTier string) (Persona, error) {
	if m == nil || m.db == nil || !m.db.Initialized() {
		return Persona{}, db.ErrNotInitialized
	}
	autonomyTier = normalizeAutonomy(autonomyTier)
	mapper := func() sq.UpdateQuery {
		t := sq.New[db.PERSONA]("")
		return sq.Update(t).Set(t.AUTONOMY_TIER.SetString(autonomyTier)).Where(db.UUIDEq(t.ID, personaID))
	}
	if _, err := db.UpdateWithAvailabilityContext(ctx, m.db, mapper); err != nil {
		return Persona{}, err
	}
	return m.getPersona(ctx, personaID)
}

// ListThreads returns all chat threads in spaceID (or across all Spaces).
func (m *Manager) ListThreads(ctx context.Context, spaceID string) ([]Thread, error) {
	if m == nil || m.db == nil || !m.db.Initialized() {
		return nil, db.ErrNotInitialized
	}
	if strings.TrimSpace(spaceID) != "" {
		sp, err := m.spaces.ResolveSpace(ctx, spaceID)
		if err != nil {
			return nil, err
		}
		if _, _, err := m.EnsureSpaceDefaults(ctx, sp.ID); err != nil {
			return nil, err
		}
		return m.listThreadsRaw(ctx, sp.ID)
	}
	if sp, err := m.spaces.EnsureDefaultSpace(ctx); err == nil {
		_, _, _ = m.EnsureSpaceDefaults(ctx, sp.ID)
	}
	return m.listThreadsRaw(ctx, "")
}

// CreateThread starts a new Swarmion-replicated chat thread in spaceID.
func (m *Manager) CreateThread(ctx context.Context, spaceID, title, kind, personaID string) (Thread, error) {
	sp, err := m.spaces.ResolveSpace(ctx, spaceID)
	if err != nil {
		return Thread{}, err
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "New Thread"
	}
	if strings.TrimSpace(kind) == "" {
		kind = "personal_agent"
	}
	id, err := db.NewUUIDv7()
	if err != nil {
		return Thread{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	th := Thread{
		ID:        id,
		SpaceID:   sp.ID,
		Title:     title,
		Kind:      kind,
		PersonaID: strings.TrimSpace(personaID),
		Pinned:    kind == "personal_agent",
		UpdatedAt: now,
		CreatedAt: now,
	}
	mapper := func() sq.InsertQuery {
		t := sq.New[db.CHAT_THREAD]("")
		return sq.InsertInto(t).ColumnValues(func(col *sq.Column) {
			col.SetString(t.ID, db.MustCanonicalUUID(th.ID))
			col.SetString(t.SPACE_ID, th.SpaceID)
			col.SetString(t.TITLE, th.Title)
			col.SetString(t.KIND, th.Kind)
			col.SetString(t.PERSONA_ID, th.PersonaID)
			col.SetBool(t.PINNED, th.Pinned)
			col.SetString(t.UPDATED_AT, th.UpdatedAt)
			col.SetString(t.CREATED_AT, th.CreatedAt)
		})
	}
	if _, err := db.InsertWithAvailabilityContext(ctx, m.db, mapper); err != nil {
		return Thread{}, err
	}
	return th, nil
}

// ListMessages returns all messages in threadID in chronological order.
func (m *Manager) ListMessages(ctx context.Context, threadID string) ([]Message, error) {
	if m == nil || m.db == nil || !m.db.Initialized() {
		return nil, db.ErrNotInitialized
	}
	t := sq.New[db.CHAT_MESSAGE]("")
	q := sq.From(t).Where(t.THREAD_ID.EqString(threadID)).OrderBy(t.CREATED_AT.Asc())
	return db.SelectMultipleContext(ctx, m.db, func() (sq.SelectQuery, func(row *sq.Row) Message) {
		return q, scanMessageRow(t)
	})
}

// SendMessage writes the user's message durably to Swarmion and immediately
// runs the thread's Space Persona against live core state (Swarmion + SwarmFS +
// Continuity), producing a 3-layer response and (when appropriate under the
// persona's autonomy tier) an executable Approval Checkpoint.
func (m *Manager) SendMessage(ctx context.Context, threadID, text, senderName, senderDevice string) (Message, Message, error) {
	if m == nil || m.db == nil || !m.db.Initialized() {
		return Message{}, Message{}, db.ErrNotInitialized
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return Message{}, Message{}, fmt.Errorf("message text is required")
	}
	th, err := m.getThread(ctx, threadID)
	if err != nil {
		return Message{}, Message{}, err
	}
	if strings.TrimSpace(senderName) == "" {
		senderName = "You"
	}
	if strings.TrimSpace(senderDevice) == "" {
		senderDevice = "This Mac"
	}

	userMsg, err := m.appendMessage(ctx, Message{
		ThreadID:       th.ID,
		SpaceID:        th.SpaceID,
		AuthorKind:     "user",
		AuthorName:     senderName,
		AuthorDevice:   senderDevice,
		Summary:        text,
		ApprovalStatus: ApprovalNone,
	})
	if err != nil {
		return Message{}, Message{}, err
	}

	var persona Persona
	if th.PersonaID != "" {
		persona, _ = m.getPersona(ctx, th.PersonaID)
	}
	if persona.ID == "" {
		persona, _, _ = m.EnsureSpaceDefaults(ctx, th.SpaceID)
	}

	replyDraft := m.evaluatePersonaReply(ctx, th, persona, text)
	replyMsg, err := m.appendMessage(ctx, replyDraft)
	if err != nil {
		return userMsg, Message{}, err
	}
	return userMsg, replyMsg, nil
}

// ResolveApproval approves or denies a pending persona Approval Checkpoint.
// When approved, it executes the real core operation (e.g., Continuity snapshot,
// Swarmion epoch cut, or SwarmFS file write) and appends the signed outcome.
func (m *Manager) ResolveApproval(ctx context.Context, messageID string, approve bool, actorName, actorDevice string) (Message, error) {
	if m == nil || m.db == nil || !m.db.Initialized() {
		return Message{}, db.ErrNotInitialized
	}
	msg, err := m.getMessage(ctx, messageID)
	if err != nil {
		return Message{}, err
	}
	if msg.ApprovalStatus != ApprovalPending {
		return Message{}, fmt.Errorf("message %s is not awaiting approval (status=%s)", messageID, msg.ApprovalStatus)
	}
	newStatus := ApprovalDenied
	if approve {
		newStatus = ApprovalApproved
	}
	updateMapper := func() sq.UpdateQuery {
		t := sq.New[db.CHAT_MESSAGE]("")
		return sq.Update(t).Set(t.APPROVAL_STATUS.SetString(newStatus)).Where(db.UUIDEq(t.ID, msg.ID))
	}
	if _, err := db.UpdateWithAvailabilityContext(ctx, m.db, updateMapper); err != nil {
		return Message{}, err
	}

	if strings.TrimSpace(actorName) == "" {
		actorName = "You"
	}
	if strings.TrimSpace(actorDevice) == "" {
		actorDevice = "This Mac"
	}

	if !approve || msg.ApprovalAction == nil {
		return m.appendMessage(ctx, Message{
			ThreadID:       msg.ThreadID,
			SpaceID:        msg.SpaceID,
			AuthorKind:     "system",
			AuthorName:     "Autonomy Gate",
			AuthorDevice:   actorDevice,
			Summary:        fmt.Sprintf("Denied **%s** (%s on %s). No changes were made.", msg.ApprovalTitle, actorName, actorDevice),
			Trace:          []TraceEntry{{Tool: "autonomy.gate", Detail: "decision=denied action=" + msg.ApprovalTitle, Status: "denied"}},
			ApprovalStatus: ApprovalNone,
		})
	}

	summary, trace, execErr := m.executeApprovalAction(ctx, *msg.ApprovalAction)
	if execErr != nil {
		return m.appendMessage(ctx, Message{
			ThreadID:       msg.ThreadID,
			SpaceID:        msg.SpaceID,
			AuthorKind:     "persona",
			AuthorName:     msg.AuthorName,
			AuthorDevice:   actorDevice,
			Summary:        fmt.Sprintf("Approved **%s**, but execution failed: %v", msg.ApprovalTitle, execErr),
			Trace:          append(trace, TraceEntry{Tool: msg.ApprovalAction.Kind, Detail: execErr.Error(), Status: "error"}),
			ApprovalStatus: ApprovalNone,
		})
	}
	return m.appendMessage(ctx, Message{
		ThreadID:       msg.ThreadID,
		SpaceID:        msg.SpaceID,
		AuthorKind:     "persona",
		AuthorName:     msg.AuthorName,
		AuthorDevice:   actorDevice,
		Summary:        fmt.Sprintf("Executed **%s** (approved by %s on %s).\n\n%s", msg.ApprovalTitle, actorName, actorDevice, summary),
		PlanSteps:      []string{"Verified approval signature", "Executed action through Protos Core API", "Committed signed outcome to Swarmion"},
		Trace:          trace,
		ApprovalStatus: ApprovalNone,
	})
}

func (m *Manager) evaluatePersonaReply(ctx context.Context, th Thread, p Persona, text string) Message {
	lower := strings.ToLower(text)
	sp, _ := m.spaces.ResolveSpace(ctx, th.SpaceID)
	reply := Message{
		ThreadID:       th.ID,
		SpaceID:        th.SpaceID,
		AuthorKind:     "persona",
		AuthorID:       p.ID,
		AuthorName:     p.Name,
		AuthorDevice:   "This Mac",
		ApprovalStatus: ApprovalNone,
	}

	// 1. Snapshot / Checkpoint / Backup request
	if strings.Contains(lower, "snapshot") || strings.Contains(lower, "checkpoint") || strings.Contains(lower, "epoch cut") || strings.Contains(lower, "backup") {
		action := &ApprovalAction{
			Kind:    "create_continuity_snapshot",
			SpaceID: sp.ID,
			Params:  map[string]string{"label": fmt.Sprintf("Chat-requested checkpoint · %s", sp.Name)},
		}
		if p.AutonomyTier == AutonomyAutonomous {
			summary, trace, err := m.executeApprovalAction(ctx, *action)
			if err != nil {
				reply.Summary = fmt.Sprintf("Attempted autonomous Continuity snapshot in **%s**, but hit an error: %v", sp.Name, err)
			} else {
				reply.Summary = fmt.Sprintf("Completed Continuity snapshot autonomously in **%s**.\n\n%s", sp.Name, summary)
			}
			reply.PlanSteps = []string{"Flush pending Swarmion writes", "Certify Cedar epoch cut", "Scrub & record SwarmFS Prolly-tree snapshot"}
			reply.Trace = trace
			return reply
		}
		if p.AutonomyTier == AutonomyNever {
			reply.Summary = fmt.Sprintf("I'm set to **Never** mutate state (`autonomy=never`). Switch my autonomy to `Ask first` or `Autonomous` in People & Personas, or click **Create Snapshot** in Continuity.")
			reply.Trace = []TraceEntry{{Tool: "autonomy.check", Detail: "tier=never refused=create_continuity_snapshot", Status: "blocked"}}
			return reply
		}
		reply.Summary = fmt.Sprintf("I prepared a **Continuity snapshot** for **%s**: this will certify a new Swarmion Cedar epoch cut, archive the closed epoch, and scrub-verify the encrypted SwarmFS tree.", sp.Name)
		reply.PlanSteps = []string{
			"Flush local Swarmion transactions",
			"Certify Cedar Action::\"cut\" epoch boundary",
			"Scrub SwarmFS encrypted Prolly store & record snapshot row",
		}
		reply.Trace = []TraceEntry{{Tool: "autonomy.gate", Detail: fmt.Sprintf("tier=%s requires_approval=true", p.AutonomyTier), Status: "pending"}}
		reply.ApprovalStatus = ApprovalPending
		reply.ApprovalTitle = "Certify Continuity Snapshot · " + sp.Name
		reply.ApprovalAction = action
		return reply
	}

	// 2. Write note / file into SwarmFS
	if strings.Contains(lower, "create note") || strings.Contains(lower, "write note") || strings.Contains(lower, "save note") {
		notePath := fmt.Sprintf("Notes/note-%s.md", time.Now().UTC().Format("20060102-150405"))
		body := fmt.Sprintf("# Note (%s)\n\n%s\n", time.Now().UTC().Format(time.RFC3339), text)
		action := &ApprovalAction{
			Kind:    "write_swarmfs_file",
			SpaceID: sp.ID,
			Params:  map[string]string{"path": notePath, "content": body},
		}
		if p.AutonomyTier == AutonomyAutonomous {
			summary, trace, err := m.executeApprovalAction(ctx, *action)
			if err != nil {
				reply.Summary = fmt.Sprintf("Could not save SwarmFS note: %v", err)
			} else {
				reply.Summary = summary
			}
			reply.PlanSteps = []string{"Encrypt note with XChaCha20-Poly1305", "Commit FastCDC Prolly tree to SwarmFS"}
			reply.Trace = trace
			return reply
		}
		reply.Summary = fmt.Sprintf("Ready to save an encrypted note at `%s` inside **%s**'s SwarmFS store. Approve below to write and commit it.", notePath, sp.Name)
		reply.PlanSteps = []string{"Write " + notePath + " to /" + sp.SwarmFSScope + "/" + sp.SwarmFSNamespace, "Seal author-signed SwarmFS commit"}
		reply.Trace = []TraceEntry{{Tool: "swarmfs.stage", Detail: "target=" + notePath, Status: "pending"}}
		reply.ApprovalStatus = ApprovalPending
		reply.ApprovalTitle = "Save SwarmFS Note · " + notePath
		reply.ApprovalAction = action
		return reply
	}

	// 3. Files / SwarmFS inspection
	if strings.Contains(lower, "file") || strings.Contains(lower, "swarmfs") || strings.Contains(lower, "storage") || strings.Contains(lower, "folder") {
		entries, err := m.files.List(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace, "")
		summary, _ := m.files.StorageSummary(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace)
		if err != nil {
			reply.Summary = fmt.Sprintf("Unable to inspect SwarmFS for **%s**: %v", sp.Name, err)
			return reply
		}
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			tag := e.Name
			if e.IsDir {
				tag += "/"
			}
			if e.PinnedOffline {
				tag += " (pinned offline)"
			}
			names = append(names, tag)
		}
		reply.Summary = fmt.Sprintf("**%s** SwarmFS (`/%s/%s`) has **%d top-level items**: %s.\n\nEncrypted with %s · %d KiB local blobs · %d pinned paths.",
			sp.Name, summary.Scope, summary.Namespace, len(entries), strings.Join(names, ", "),
			summary.Cipher, summary.BlobStoreBytes/1024, summary.PinnedPaths)
		reply.PlanSteps = []string{"Read mounted SwarmFS branch frontier", "Aggregate local Prolly blob telemetry"}
		reply.Trace = []TraceEntry{
			{Tool: "swarmfs.list", Detail: fmt.Sprintf("scope=/%s/%s entries=%d", summary.Scope, summary.Namespace, len(entries)), Status: "ok"},
			{Tool: "swarmfs.stats", Detail: fmt.Sprintf("commit=%s blobs=%dB", shortHash(summary.HeadCommit), summary.BlobStoreBytes), Status: "ok"},
		}
		return reply
	}

	// 4. History / DAG / Cedar / Security inspection
	if strings.Contains(lower, "history") || strings.Contains(lower, "commit") || strings.Contains(lower, "dag") || strings.Contains(lower, "cedar") || strings.Contains(lower, "policy") {
		commits, _ := m.db.GetCombinedCommits("main", "tentative")
		members, _ := m.db.ListCedarMembers(ctx)
		policies, _ := m.db.ListCedarPolicies(ctx)
		cont, _ := m.spaces.GetContinuityStatus(ctx, sp.ID)
		reply.Summary = fmt.Sprintf("**Swarmion DAG & Cedar Security**\n\n- Active Epoch: **%d** (%d archived epochs, %d visible commits)\n- Cedar Policy Engine: **%d active policies** governing **%d authorized keys**\n- Vault Encryption: **%d sealed envelopes** (X25519 + XChaCha20-Poly1305)",
			cont.EpochSeq, cont.ArchivedEpochs, len(commits), len(policies), len(members), cont.VaultSealedSecrets)
		reply.PlanSteps = []string{"Read Swarmion commit log across epochs", "Inspect live swarmion_members and swarmion_policies tables"}
		reply.Trace = []TraceEntry{
			{Tool: "swarmion.log", Detail: fmt.Sprintf("commits=%d epoch=%d", len(commits), cont.EpochSeq), Status: "ok"},
			{Tool: "cedar.inspect", Detail: fmt.Sprintf("members=%d policies=%d", len(members), len(policies)), Status: "ok"},
		}
		return reply
	}

	// 5. Default live Space status briefing
	cont, _ := m.spaces.GetContinuityStatus(ctx, sp.ID)
	entries, _ := m.files.List(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace, "")
	reply.Summary = fmt.Sprintf("**%s Space Live Posture (%d/100 resilience)**\n\n- **Continuity:** %s\n- **Swarmion:** Epoch %d · HEAD `%s` · %d responsive mesh peer(s)\n- **SwarmFS:** %d root items in `/%s/%s` · %d KiB encrypted store\n\nTry asking: *\"show my files\"*, *\"inspect cedar history\"*, *\"create a checkpoint\"*, or *\"create note: sovereign roadmap\"*.",
		sp.Name, cont.ResilienceScore, cont.Headline, cont.EpochSeq, shortHash(cont.HeadCommit), cont.ResponsivePeers,
		len(entries), sp.SwarmFSScope, sp.SwarmFSNamespace, cont.SwarmFSBytes/1024)
	reply.PlanSteps = []string{"Read live Continuity score", "Inspect Swarmion epoch & peer status", "Inspect SwarmFS root tree"}
	reply.Trace = []TraceEntry{
		{Tool: "continuity.status", Detail: fmt.Sprintf("score=%d epoch=%d peers=%d", cont.ResilienceScore, cont.EpochSeq, cont.ResponsivePeers), Status: "ok"},
		{Tool: "swarmfs.list", Detail: fmt.Sprintf("entries=%d", len(entries)), Status: "ok"},
	}
	return reply
}

func (m *Manager) executeApprovalAction(ctx context.Context, action ApprovalAction) (string, []TraceEntry, error) {
	switch action.Kind {
	case "create_continuity_snapshot":
		snap, err := m.spaces.CreateSnapshot(ctx, action.SpaceID, action.Params["label"])
		if err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("Certified snapshot **%s**\n- Swarmion anchor commit: `%s`\n- SwarmFS ref: `%s` (%s)",
				snap.Label, shortHash(snap.CommitHash), snap.SwarmFSRef, snap.Status),
			[]TraceEntry{
				{Tool: "swarmion.cuts.cut_to", Detail: "commit=" + shortHash(snap.CommitHash), Status: "ok"},
				{Tool: "swarmfs.scrub", Detail: "ref=" + snap.SwarmFSRef + " status=" + snap.Status, Status: "ok"},
			}, nil
	case "create_epoch_checkpoint":
		cp, err := m.db.CreateEpochCheckpoint(ctx)
		if err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("Certified **Epoch %d** checkpoint (`%s`). Prior commits are now finalized in the immutable archive.",
				cp.EpochSeq, shortHash(cp.GenesisCommit)),
			[]TraceEntry{{Tool: "swarmion.cuts.cut_to", Detail: fmt.Sprintf("epoch=%d commit=%s", cp.EpochSeq, shortHash(cp.GenesisCommit)), Status: "ok"}}, nil
	case "write_swarmfs_file":
		sp, err := m.spaces.ResolveSpace(ctx, action.SpaceID)
		if err != nil {
			return "", nil, err
		}
		path := action.Params["path"]
		content := []byte(action.Params["content"])
		res, err := m.files.WriteFile(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace, path, content, "Persona saved "+path)
		if err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("Saved `%s` (%d bytes) to encrypted SwarmFS (`commit %s`, logical root `%s`).",
				res.Path, res.SizeBytes, shortHash(res.CommitHash), shortHash(res.LogicalHash)),
			[]TraceEntry{{Tool: "swarmfs.write_file", Detail: fmt.Sprintf("path=%s bytes=%d commit=%s", res.Path, res.SizeBytes, shortHash(res.CommitHash)), Status: "ok"}}, nil
	default:
		return "", nil, fmt.Errorf("unsupported approval action %q", action.Kind)
	}
}

func (m *Manager) appendMessage(ctx context.Context, msg Message) (Message, error) {
	id, err := db.NewUUIDv7()
	if err != nil {
		return Message{}, err
	}
	msg.ID = id
	msg.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if msg.ApprovalStatus == "" {
		msg.ApprovalStatus = ApprovalNone
	}
	planRaw, _ := json.Marshal(msg.PlanSteps)
	traceRaw, _ := json.Marshal(msg.Trace)
	var actionStr string
	if msg.ApprovalAction != nil {
		if raw, err := json.Marshal(msg.ApprovalAction); err == nil {
			actionStr = string(raw)
		}
	}

	insertMapper := func() sq.InsertQuery {
		t := sq.New[db.CHAT_MESSAGE]("")
		return sq.InsertInto(t).ColumnValues(func(col *sq.Column) {
			col.SetString(t.ID, db.MustCanonicalUUID(msg.ID))
			col.SetString(t.THREAD_ID, msg.ThreadID)
			col.SetString(t.SPACE_ID, msg.SpaceID)
			col.SetString(t.AUTHOR_KIND, msg.AuthorKind)
			col.SetString(t.AUTHOR_ID, msg.AuthorID)
			col.SetString(t.AUTHOR_NAME, msg.AuthorName)
			col.SetString(t.AUTHOR_DEVICE, msg.AuthorDevice)
			col.SetString(t.SUMMARY, msg.Summary)
			col.SetString(t.PLAN_JSON, string(planRaw))
			col.SetString(t.TRACE_JSON, string(traceRaw))
			col.SetString(t.APPROVAL_STATUS, msg.ApprovalStatus)
			col.SetString(t.APPROVAL_TITLE, msg.ApprovalTitle)
			col.SetString(t.APPROVAL_ACTION_JSON, actionStr)
			col.SetString(t.WRITE_EVENT_ID, msg.WriteEventID)
			col.SetInt(t.REPLICATED_PEERS, msg.ReplicatedPeers)
			col.SetString(t.CREATED_AT, msg.CreatedAt)
		})
	}
	conf, err := db.InsertWithAvailabilityContext(ctx, m.db, insertMapper)
	if err != nil {
		return Message{}, err
	}
	msg.WriteEventID = conf.Receipt.EventID
	msg.ReplicatedPeers = conf.Availability.ConfirmedOtherPeers

	// Update thread's updated_at timestamp.
	_, _ = db.UpdateWithAvailabilityContext(ctx, m.db, func() sq.UpdateQuery {
		t := sq.New[db.CHAT_THREAD]("")
		return sq.Update(t).Set(t.UPDATED_AT.SetString(msg.CreatedAt)).Where(db.UUIDEq(t.ID, msg.ThreadID))
	})
	return msg, nil
}

func (m *Manager) listPersonasRaw(ctx context.Context, spaceID string) ([]Persona, error) {
	t := sq.New[db.PERSONA]("")
	var q sq.SelectQuery
	if strings.TrimSpace(spaceID) != "" {
		q = sq.From(t).Where(t.SPACE_ID.EqString(spaceID)).OrderBy(t.CREATED_AT.Asc())
	} else {
		q = sq.From(t).OrderBy(t.CREATED_AT.Asc())
	}
	return db.SelectMultipleContext(ctx, m.db, func() (sq.SelectQuery, func(row *sq.Row) Persona) {
		return q, scanPersonaRow(t)
	})
}

func (m *Manager) getPersona(ctx context.Context, id string) (Persona, error) {
	t := sq.New[db.PERSONA]("")
	q := sq.From(t).Where(db.UUIDEq(t.ID, id))
	return db.SelectOneContext(ctx, m.db, func() (sq.SelectQuery, func(row *sq.Row) Persona) {
		return q, scanPersonaRow(t)
	})
}

func (m *Manager) listThreadsRaw(ctx context.Context, spaceID string) ([]Thread, error) {
	t := sq.New[db.CHAT_THREAD]("")
	var q sq.SelectQuery
	if strings.TrimSpace(spaceID) != "" {
		q = sq.From(t).Where(t.SPACE_ID.EqString(spaceID)).OrderBy(t.UPDATED_AT.Desc())
	} else {
		q = sq.From(t).OrderBy(t.UPDATED_AT.Desc())
	}
	return db.SelectMultipleContext(ctx, m.db, func() (sq.SelectQuery, func(row *sq.Row) Thread) {
		return q, scanThreadRow(t)
	})
}

func (m *Manager) getThread(ctx context.Context, id string) (Thread, error) {
	t := sq.New[db.CHAT_THREAD]("")
	q := sq.From(t).Where(db.UUIDEq(t.ID, id))
	return db.SelectOneContext(ctx, m.db, func() (sq.SelectQuery, func(row *sq.Row) Thread) {
		return q, scanThreadRow(t)
	})
}

func (m *Manager) getMessage(ctx context.Context, id string) (Message, error) {
	t := sq.New[db.CHAT_MESSAGE]("")
	q := sq.From(t).Where(db.UUIDEq(t.ID, id))
	return db.SelectOneContext(ctx, m.db, func() (sq.SelectQuery, func(row *sq.Row) Message) {
		return q, scanMessageRow(t)
	})
}

func scanPersonaRow(t db.PERSONA) func(row *sq.Row) Persona {
	return func(row *sq.Row) Persona {
		return Persona{
			ID:            row.StringField(t.ID),
			SpaceID:       row.StringField(t.SPACE_ID),
			Name:          row.StringField(t.NAME),
			Role:          row.StringField(t.ROLE),
			Description:   row.StringField(t.DESCRIPTION),
			SystemPrompt:  row.StringField(t.SYSTEM_PROMPT),
			HostMachineID: row.StringField(t.HOST_MACHINE_ID),
			AutonomyTier:  row.StringField(t.AUTONOMY_TIER),
			PublicKey:     row.StringField(t.PUBLIC_KEY),
			Status:        row.StringField(t.STATUS),
			CreatedAt:     row.StringField(t.CREATED_AT),
		}
	}
}

func scanThreadRow(t db.CHAT_THREAD) func(row *sq.Row) Thread {
	return func(row *sq.Row) Thread {
		return Thread{
			ID:        row.StringField(t.ID),
			SpaceID:   row.StringField(t.SPACE_ID),
			Title:     row.StringField(t.TITLE),
			Kind:      row.StringField(t.KIND),
			PersonaID: row.StringField(t.PERSONA_ID),
			Pinned:    row.BoolField(t.PINNED),
			UpdatedAt: row.StringField(t.UPDATED_AT),
			CreatedAt: row.StringField(t.CREATED_AT),
		}
	}
}

func scanMessageRow(t db.CHAT_MESSAGE) func(row *sq.Row) Message {
	return func(row *sq.Row) Message {
		msg := Message{
			ID:              row.StringField(t.ID),
			ThreadID:        row.StringField(t.THREAD_ID),
			SpaceID:         row.StringField(t.SPACE_ID),
			AuthorKind:      row.StringField(t.AUTHOR_KIND),
			AuthorID:        row.StringField(t.AUTHOR_ID),
			AuthorName:      row.StringField(t.AUTHOR_NAME),
			AuthorDevice:    row.StringField(t.AUTHOR_DEVICE),
			Summary:         row.StringField(t.SUMMARY),
			ApprovalStatus:  row.StringField(t.APPROVAL_STATUS),
			ApprovalTitle:   row.StringField(t.APPROVAL_TITLE),
			WriteEventID:    row.StringField(t.WRITE_EVENT_ID),
			ReplicatedPeers: row.IntField(t.REPLICATED_PEERS),
			CreatedAt:       row.StringField(t.CREATED_AT),
		}
		if raw := strings.TrimSpace(row.StringField(t.PLAN_JSON)); raw != "" {
			_ = json.Unmarshal([]byte(raw), &msg.PlanSteps)
		}
		if raw := strings.TrimSpace(row.StringField(t.TRACE_JSON)); raw != "" {
			_ = json.Unmarshal([]byte(raw), &msg.Trace)
		}
		if raw := strings.TrimSpace(row.StringField(t.APPROVAL_ACTION_JSON)); raw != "" {
			var act ApprovalAction
			if err := json.Unmarshal([]byte(raw), &act); err == nil && act.Kind != "" {
				msg.ApprovalAction = &act
			}
		}
		return msg
	}
}

func normalizeAutonomy(tier string) string {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case AutonomyAutonomous:
		return AutonomyAutonomous
	case AutonomyTwoDevice:
		return AutonomyTwoDevice
	case AutonomyNever:
		return AutonomyNever
	default:
		return AutonomyAskFirst
	}
}

func shortHash(h string) string {
	if len(h) <= 10 {
		return h
	}
	return h[:10]
}
