package main

import (
	"context"
	"errors"
	"io"
	"log"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// Section is a sidebar destination. Everyday spaces come first, followed by
// Compute & State, and finally operator plumbing tucked inside System Inspector.
type Section string

const (
	SectionHome        Section = "home"
	SectionChat        Section = "chat"
	SectionApps        Section = "apps"
	SectionFiles       Section = "files"
	SectionPeople      Section = "people"
	SectionMachines    Section = "machines"
	SectionContinuity  Section = "continuity"
	SectionHistory     Section = "history"
	SectionActivity    Section = "activity"
	SectionReleases    Section = "releases"
	SectionDiagnostics Section = "diagnostics"
)

var (
	mainSections      = []Section{SectionHome, SectionChat, SectionApps, SectionFiles, SectionPeople}
	computeSections   = []Section{SectionMachines, SectionContinuity, SectionHistory}
	inspectorSections = []Section{SectionActivity, SectionReleases, SectionDiagnostics}
	allSections       = append(append(slices.Clone(mainSections), computeSections...), inspectorSections...)
)

func (s Section) Label() string {
	switch s {
	case SectionHome:
		return "Home"
	case SectionChat:
		return "Chat & Agents"
	case SectionApps:
		return "Apps"
	case SectionFiles:
		return "Files"
	case SectionPeople:
		return "People & Personas"
	case SectionMachines:
		return "Machines & Mesh"
	case SectionContinuity:
		return "Continuity"
	case SectionHistory:
		return "History"
	case SectionActivity:
		return "Activity"
	case SectionReleases:
		return "Releases"
	case SectionDiagnostics:
		return "Diagnostics"
	}
	return string(s)
}

func (s Section) IsInspector() bool {
	return slices.Contains(inspectorSections, s)
}

type DaemonStatus int

const (
	DaemonStarting DaemonStatus = iota
	DaemonRunning
	DaemonFailed
)

func sig[T any](cx *core.Scope, v T) *core.Signal[T] { return core.NewSignalFunc(cx, v, nil) }

// Model is the thin client state backed entirely by core APIC RPCs.
type Model struct {
	cx  *core.Scope
	ctx context.Context

	mu   sync.Mutex
	sess *session

	Daemon      *core.Signal[DaemonStatus]
	DaemonError *core.Signal[string]
	Section     *core.Signal[Section]
	Busy        *core.Signal[int]
	Toasts      *ui.Toaster
	pending     *core.Signal[map[string]int]
	pressing    action
	NeedsInit   *core.Signal[bool]

	// Meta OS Space & Inspector state.
	Spaces          *core.Signal[[]*pbApic.Space]
	ActiveSpaceID   *core.Signal[string] // "" = All Spaces
	CreateSpaceOpen *core.Signal[bool]
	InspectorOpen   *core.Signal[bool]

	// Core identity, devices, people, machines, apps, tasks.
	UserInfo       *core.Signal[*pbApic.GetUserInfoResponse]
	DeviceInvite   *core.Signal[*pbApic.StartDeviceInviteResponse]
	Organisations  *core.Signal[[]*pbApic.Organisation]
	Nearby         *core.Signal[[]*pbApic.NearbyOrganisation]
	Devices        *core.Signal[[]*pbApic.UserDevice]
	People         *core.Signal[[]*pbApic.Person]
	SSHKey         *core.Signal[*pbApic.GetLocalSSHKeyResponse]
	Apps           *core.Signal[[]*pbApic.App]
	AppCatalog     *core.Signal[[]*pbApic.AppCatalogItem]
	AppGrants      *core.Signal[[]*pbApic.AppGrant]
	SupportedProvs *core.Signal[[]*pbApic.ProvisionerType]
	Provisioners   *core.Signal[[]*pbApic.Provisioner]
	Instances      *core.Signal[[]*pbApic.CloudInstance]
	Tasks          *core.Signal[[]*pbApic.Task]
	SelectedTaskID *core.Signal[string]
	TaskEvents     *core.Signal[[]*pbApic.TaskEvent]
	TaskLiveUpdate *core.Signal[*pbApic.TaskProgressUpdate]
	NetworkState   *core.Signal[*pbApic.NetworkState]
	ExitRoutes     *core.Signal[[]*pbApic.ExitRoute]
	Releases       *core.Signal[[]*pbApic.Release]
	ProvImages     *core.Signal[[]imageEntry]
	RuntimeState   *core.Signal[*pbApic.RuntimeState]
	RuntimePeers   *core.Signal[[]*pbApic.RuntimePeerStatus]
	LocalCommits   *core.Signal[[]*pbApic.Commit]
	CommitGraph    *core.Signal[*pbApic.CommitGraph]
	SystemStatus   *core.Signal[*pbApic.SystemStatus]
	DeployOptions  *core.Signal[*pbApic.GetInstanceDeployOptionsResponse]
	OutputText     *core.Signal[string]

	// SwarmFS files, Continuity, Personas & Durable Chat.
	SpaceFiles       *core.Signal[[]*pbApic.SpaceFileEntry]
	CurrentFilesPath *core.Signal[string]
	SelectedFilePath *core.Signal[string]
	StorageSummary   *core.Signal[*pbApic.StorageSummary]
	Continuity       *core.Signal[*pbApic.ContinuityStatus]
	Personas         *core.Signal[[]*pbApic.Persona]
	ChatThreads      *core.Signal[[]*pbApic.ChatThread]
	SelectedThreadID *core.Signal[string]
	ChatMessages     *core.Signal[[]*pbApic.ChatMessage]

	// Cross-view selection & tabs.
	Overview        *core.Signal[*pbApic.Overview]
	HistoryTab      *core.Signal[string] // "dag" | "sql"
	HistoryAsOf     *core.Signal[string] // commit hash or "" for HEAD
	MachinesTab     *core.Signal[string] // "machines" | "providers" | "mesh"
	AppsTab         *core.Signal[string] // "installed" | "catalog" | "custom"
	showMain        func()
	prefs           *appPrefs
	SelectedApp     *core.Signal[string]
	SelectedMachine *core.Signal[string]
	InstallOpen     *core.Signal[bool]
	DeployOpen      *core.Signal[bool]
	PaletteOpen     *core.Signal[bool]
	ProviderOpen    *core.Signal[bool]
	watchCancel     context.CancelFunc
	taskWatchCancel context.CancelFunc
	liveTimer       *time.Timer
	pendingTables   map[string]struct{}
	pendingRuntime  bool
	pendingHeartbeat bool
	probeStop       chan struct{}
}

// imageEntry is one provisioner image keyed as the core returns it.
type imageEntry struct {
	Key   string
	Image *pbApic.ProvisionerImage
}

func NewModel(cx *core.Scope, ctx context.Context) *Model {
	return &Model{
		cx:               cx,
		ctx:              ctx,
		Daemon:           sig(cx, DaemonStarting),
		DaemonError:      sig(cx, ""),
		Section:          sig(cx, SectionHome),
		Busy:             sig(cx, 0),
		Toasts:           ui.NewToaster(cx),
		pending:          sig(cx, map[string]int{}),
		Spaces:           sig[[]*pbApic.Space](cx, nil),
		ActiveSpaceID:    sig(cx, "__default__"),
		CreateSpaceOpen:  sig(cx, false),
		InspectorOpen:    sig(cx, false),
		Overview:         sig[*pbApic.Overview](cx, nil),
		HistoryTab:       sig(cx, "dag"),
		HistoryAsOf:      sig(cx, ""),
		MachinesTab:      sig(cx, "machines"),
		AppsTab:          sig(cx, "installed"),
		SelectedApp:      sig(cx, ""),
		SelectedMachine:  sig(cx, ""),
		InstallOpen:      sig(cx, false),
		DeployOpen:       sig(cx, false),
		PaletteOpen:      sig(cx, false),
		ProviderOpen:     sig(cx, false),
		NeedsInit:        sig(cx, false),
		UserInfo:         sig[*pbApic.GetUserInfoResponse](cx, nil),
		DeviceInvite:     sig[*pbApic.StartDeviceInviteResponse](cx, nil),
		Organisations:    sig[[]*pbApic.Organisation](cx, nil),
		Nearby:           sig[[]*pbApic.NearbyOrganisation](cx, nil),
		Devices:          sig[[]*pbApic.UserDevice](cx, nil),
		People:           sig[[]*pbApic.Person](cx, nil),
		SSHKey:           sig[*pbApic.GetLocalSSHKeyResponse](cx, nil),
		Apps:             sig[[]*pbApic.App](cx, nil),
		AppCatalog:       sig[[]*pbApic.AppCatalogItem](cx, nil),
		AppGrants:        sig[[]*pbApic.AppGrant](cx, nil),
		SupportedProvs:   sig[[]*pbApic.ProvisionerType](cx, nil),
		Provisioners:     sig[[]*pbApic.Provisioner](cx, nil),
		Instances:        sig[[]*pbApic.CloudInstance](cx, nil),
		Tasks:            sig[[]*pbApic.Task](cx, nil),
		SelectedTaskID:   sig(cx, ""),
		TaskEvents:       sig[[]*pbApic.TaskEvent](cx, nil),
		TaskLiveUpdate:   sig[*pbApic.TaskProgressUpdate](cx, nil),
		NetworkState:     sig[*pbApic.NetworkState](cx, nil),
		ExitRoutes:       sig[[]*pbApic.ExitRoute](cx, nil),
		Releases:         sig[[]*pbApic.Release](cx, nil),
		ProvImages:       sig[[]imageEntry](cx, nil),
		RuntimeState:     sig[*pbApic.RuntimeState](cx, nil),
		RuntimePeers:     sig[[]*pbApic.RuntimePeerStatus](cx, nil),
		LocalCommits:     sig[[]*pbApic.Commit](cx, nil),
		CommitGraph:      sig[*pbApic.CommitGraph](cx, nil),
		SystemStatus:     sig[*pbApic.SystemStatus](cx, nil),
		DeployOptions:    sig[*pbApic.GetInstanceDeployOptionsResponse](cx, nil),
		OutputText:       sig(cx, ""),
		SpaceFiles:       sig[[]*pbApic.SpaceFileEntry](cx, nil),
		CurrentFilesPath: sig(cx, ""),
		SelectedFilePath: sig(cx, ""),
		StorageSummary:   sig[*pbApic.StorageSummary](cx, nil),
		Continuity:       sig[*pbApic.ContinuityStatus](cx, nil),
		Personas:         sig[[]*pbApic.Persona](cx, nil),
		ChatThreads:      sig[[]*pbApic.ChatThread](cx, nil),
		SelectedThreadID: sig(cx, ""),
		ChatMessages:     sig[[]*pbApic.ChatMessage](cx, nil),
		pendingTables:    map[string]struct{}{},
	}
}

// API returns the typed core client, or nil before the core started.
func (m *Model) API() pbApic.ProtosClientApiClient {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sess == nil {
		return nil
	}
	return m.sess.api
}

func (m *Model) post(fn func()) { m.cx.Post(fn) }

// readOnGraph safely reads reactive signals from a background goroutine by
// hopping onto the NSGo UI graph thread.
func (m *Model) readOnGraph(ctx context.Context, fn func()) bool {
	done := make(chan struct{})
	m.post(func() {
		fn()
		close(done)
	})
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return false
	}
}

func (m *Model) IsBusy() bool  { return m.Busy.Get() > 0 }
func (m *Model) Running() bool { return m.Daemon.Get() == DaemonRunning }

// ActiveSpace returns the selected Space or nil when viewing All Spaces.
func (m *Model) ActiveSpace() *pbApic.Space {
	id := strings.TrimSpace(m.ActiveSpaceID.Get())
	if id == "" {
		return nil
	}
	list := m.Spaces.Get()
	if id == "__default__" && len(list) > 0 {
		return list[0]
	}
	for _, sp := range list {
		if sp.GetId() == id {
			return sp
		}
	}
	return nil
}

// EffectiveSpaceID returns the active Space ID or falls back to the first known Space
// for operations that require a concrete Space (such as SwarmFS Files or creating a Thread).
func (m *Model) EffectiveSpaceID() string {
	if sp := m.ActiveSpace(); sp != nil {
		return sp.GetId()
	}
	if list := m.Spaces.Get(); len(list) > 0 {
		return list[0].GetId()
	}
	return ""
}

// VisibleApps returns apps filtered by the active Space (or all apps when viewing All Spaces).
func (m *Model) VisibleApps() []*pbApic.App {
	spaceID := strings.TrimSpace(m.ActiveSpaceID.Get())
	all := m.Apps.Get()
	if spaceID == "" {
		return all
	}
	defaultID := ""
	if list := m.Spaces.Get(); len(list) > 0 {
		defaultID = list[0].GetId()
	}
	if spaceID == "__default__" {
		spaceID = defaultID
	}
	var out []*pbApic.App
	for _, a := range all {
		sid := strings.TrimSpace(a.GetSpaceId())
		if sid == "" {
			sid = defaultID
		}
		if sid == spaceID || spaceID == "" {
			out = append(out, a)
		}
	}
	return out
}

// SelectSpace switches the active Space filter and refreshes Space-scoped views.
func (m *Model) SelectSpace(spaceID string) {
	spaceID = strings.TrimSpace(spaceID)
	if m.ActiveSpaceID.Get() == spaceID {
		return
	}
	m.ActiveSpaceID.Set(spaceID)
	m.CurrentFilesPath.Set("")
	m.SelectedFilePath.Set("")
	m.SelectedThreadID.Set("")
	if !m.Running() {
		return
	}
	m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
		_ = m.refreshFiles(ctx, api)
		_ = m.refreshContinuity(ctx, api)
		_ = m.refreshPersonas(ctx, api)
		_ = m.refreshChat(ctx, api)
		return nil
	})
}

type action struct{ Key, Label string }

func (m *Model) Press(a action, onPress func()) {
	prev := m.pressing
	m.pressing = a
	defer func() { m.pressing = prev }()
	onPress()
}

func (m *Model) Pending(key string) bool { return m.pending.Get()[key] > 0 }

func (m *Model) addPending(key string, delta int) {
	if key == "" {
		return
	}
	m.pending.Update(func(p map[string]int) map[string]int {
		next := make(map[string]int, len(p)+1)
		for k, v := range p {
			next[k] = v
		}
		if next[key] += delta; next[key] <= 0 {
			delete(next, key)
		}
		return next
	})
}

func (m *Model) Run(op func(ctx context.Context, api pbApic.ProtosClientApiClient) error) {
	started := m.pressing
	m.Busy.Update(func(n int) int { return n + 1 })
	m.addPending(started.Key, 1)
	api := m.API()
	go func() {
		var err error
		if api == nil {
			err = errors.New("the Protos core is not running")
		} else {
			err = op(m.ctx, api)
		}
		m.post(func() {
			m.Busy.Update(func(n int) int { return max(0, n-1) })
			m.addPending(started.Key, -1)
			if m.ctx.Err() != nil {
				return
			}
			if err != nil {
				log.Printf("Protos operation failed: %v", err)
				m.ShowFailure(failureTitle(started.Label), err)
				return
			}
			if done := successTitle(started.Label); done != "" {
				m.Toasts.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: done})
			}
		})
	}()
}

func (m *Model) ShowError(title, detail string) {
	m.Toasts.Show(ui.ToastContent{ID: "message", Type: ui.ToastError, Title: title, Description: detail,
		Duration: -1, Action: "Copy", OnAction: func() { m.cx.SetClipboard(strings.TrimSpace(title + "\n" + detail)) }})
}

func (m *Model) ShowFailure(title string, err error) {
	f := describe(err)
	if title == "" {
		title = orText(f.Title, "Something went wrong")
	}
	detail := f.Hint
	if f.Title != "" && !strings.EqualFold(f.Title, title) {
		detail = f.Title + ". " + f.Hint
	}
	m.Toasts.Show(ui.ToastContent{ID: "message", Type: ui.ToastError, Title: title, Description: detail,
		Duration: -1, Action: "Copy", OnAction: func() {
			m.cx.SetClipboard(strings.TrimSpace(title + "\n" + detail + "\n\n" + f.Message))
		}})
}

func failureTitle(label string) string {
	if label == "" {
		return "Something went wrong"
	}
	return "Couldn't " + strings.ToLower(label)
}

func successTitle(label string) string {
	return map[string]string{
		"Create": "Created", "Add": "Added", "Start": "Started", "Stop": "Stopped", "Remove": "Removed",
		"Set": "Exit route set", "Clear": "Exit route cleared",
		"Upload": "Upload started", "Remove Old": "Old images removed",
		"Invite user": "Invite started", "Invite device": "Invite started",
		"Start Host Agent": "Host Agent started", "Stop Host Agent": "Host Agent stopped",
		"Join organisation": "Joined the organisation", "Create organisation": "Organisation created",
		"Create Space": "Space created", "Create Snapshot": "Verified snapshot created",
		"Create checkpoint": "Certified epoch checkpoint created",
		"Create Persona": "Persona created", "Install": "App installed",
		"Install from Catalog": "App installed", "Save file": "File saved in SwarmFS",
		"Create folder": "Folder created", "Create note": "Note saved in SwarmFS",
		"Grant access": "Access granted", "Approve": "Action approved", "Deny": "Action denied",
	}[label]
}

func (m *Model) networkRuntime() *pbApic.NetworkRuntimeStatus {
	if status := m.SystemStatus.Get(); status != nil {
		return status.GetNetwork()
	}
	return nil
}

func (m *Model) SupportsNetwork() bool {
	status := m.SystemStatus.Get()
	return m.networkRuntime().GetSupported() || status.GetNetworkEnabled()
}

func (m *Model) NetworkEnabled() bool {
	status := m.SystemStatus.Get()
	return m.networkRuntime().GetEnabled() || status.GetNetworkEnabled()
}

func (m *Model) SupportsHostAgent() bool { return m.SystemStatus.Get().GetHostAgentSupported() }

// Select changes the visible section and loads its data.
func (m *Model) Select(section Section) {
	if m.NeedsInit.Get() && section != SectionPeople {
		return
	}
	if section.IsInspector() && !m.InspectorOpen.Get() {
		m.InspectorOpen.Set(true)
	}
	if m.Section.Get() == section {
		return
	}
	m.Section.Set(section)
	if !m.Running() {
		return
	}
	switch section {
	case SectionHome:
		m.Run(m.refreshHome)
	case SectionChat:
		m.Run(m.refreshChat)
	case SectionApps:
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			_ = m.refreshApps(ctx, api)
			return m.refreshCatalog(ctx, api)
		})
	case SectionFiles:
		m.Run(m.refreshFiles)
	case SectionPeople:
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			_ = m.refreshOverview(ctx, api)
			return m.refreshPersonas(ctx, api)
		})
	case SectionMachines:
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			_ = m.refreshInstances(ctx, api)
			return m.refreshProvisioners(ctx, api)
		})
	case SectionContinuity:
		m.Run(m.refreshContinuity)
	case SectionHistory:
		m.Run(m.refreshHistory)
	case SectionDiagnostics:
		m.Run(m.refreshStatus)
	case SectionActivity:
		m.Run(m.refreshTasks)
	}
}

func (m *Model) Start() {
	m.Busy.Update(func(n int) int { return n + 1 })
	go func() {
		s, err := startSession(m.ctx, startConfig())
		if err != nil {
			m.post(func() {
				m.Busy.Update(func(n int) int { return max(0, n-1) })
				m.Daemon.Set(DaemonFailed)
				m.DaemonError.Set(err.Error())
				m.ShowError("The Protos core didn't start", err.Error())
			})
			return
		}
		m.mu.Lock()
		m.sess = s
		m.mu.Unlock()
		user, userErr := s.api.GetUserInfo(m.ctx, &pbApic.GetUserInfoRequest{})
		m.post(func() {
			m.Busy.Update(func(n int) int { return max(0, n-1) })
			m.Daemon.Set(DaemonRunning)
			if userErr != nil {
				m.enterInitialization()
				return
			}
			m.UserInfo.Set(user)
			m.NeedsInit.Set(false)
			m.Run(m.refreshAll)
			m.startChangeWatcher()
		})
	}()
}

func (m *Model) Stop() error {
	m.stopChangeWatcher()
	m.stopTaskWatcher()
	m.mu.Lock()
	s := m.sess
	m.sess = nil
	m.mu.Unlock()
	return s.stop()
}

func optional[T any](v T, err error) T {
	if err != nil {
		var zero T
		return zero
	}
	return v
}

func (m *Model) refreshAll(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	status := optional(api.GetSystemStatus(ctx, &pbApic.GetSystemStatusRequest{}))
	user := optional(api.GetUserInfo(ctx, &pbApic.GetUserInfoRequest{}))
	orgs := optional(api.ListOrganisations(ctx, &pbApic.ListOrganisationsRequest{}))
	spacesResp := optional(api.ListSpaces(ctx, &pbApic.ListSpacesRequest{}))
	devices := optional(api.GetUserDevices(ctx, &pbApic.GetUserDevicesRequest{}))
	people := optional(api.ListPeople(ctx, &pbApic.ListPeopleRequest{}))
	key := optional(api.GetLocalSSHKey(ctx, &pbApic.GetLocalSSHKeyRequest{}))
	apps := optional(api.GetApps(ctx, &pbApic.GetAppsRequest{}))
	catalogResp := optional(api.ListAppCatalog(ctx, &pbApic.ListAppCatalogRequest{}))
	types := optional(api.GetSupportedProvisioners(ctx, &pbApic.GetSupportedProvisionersRequest{}))
	provs := optional(api.GetProvisioners(ctx, &pbApic.GetProvisionersRequest{}))
	instances := optional(api.GetInstances(ctx, &pbApic.GetInstancesRequest{}))
	tasks := optional(api.GetTasks(ctx, &pbApic.GetTasksRequest{MaxResults: 200}))
	sys := status.GetStatus()
	networkEnabled := sys.GetNetwork().GetEnabled() || sys.GetNetworkEnabled()
	networkSupported := sys.GetNetwork().GetSupported() || sys.GetNetworkEnabled()
	var network *pbApic.GetNetworkStateResponse
	if networkEnabled {
		network = optional(api.GetNetworkState(ctx, &pbApic.GetNetworkStateRequest{}))
	}
	var routes *pbApic.GetExitRoutesResponse
	if networkSupported {
		routes = optional(api.GetExitRoutes(ctx, &pbApic.GetExitRoutesRequest{}))
	}
	runtime := optional(api.GetRuntimeState(ctx, &pbApic.GetRuntimeStateRequest{}))
	commits := optional(api.GetLocalCommits(ctx, &pbApic.GetLocalCommitsRequest{}))
	overview := optional(api.GetOverview(ctx, &pbApic.GetOverviewRequest{}))

	var spaceID string
	m.readOnGraph(ctx, func() { spaceID = m.EffectiveSpaceID() })
	if spacesResp != nil && len(spacesResp.GetSpaces()) > 0 {
		found := false
		for _, sp := range spacesResp.GetSpaces() {
			if sp.GetId() == spaceID {
				found = true
				break
			}
		}
		if !found {
			spaceID = spacesResp.GetSpaces()[0].GetId()
		}
	}
	filesResp := optional(api.ListSpaceFiles(ctx, &pbApic.ListSpaceFilesRequest{SpaceId: spaceID, Path: ""}))
	storageResp := optional(api.GetStorageSummary(ctx, &pbApic.GetStorageSummaryRequest{SpaceId: spaceID}))
	continuityResp := optional(api.GetContinuityStatus(ctx, &pbApic.GetContinuityStatusRequest{SpaceId: spaceID}))
	personasResp := optional(api.ListPersonas(ctx, &pbApic.ListPersonasRequest{SpaceId: ""}))
	threadsResp := optional(api.ListChatThreads(ctx, &pbApic.ListChatThreadsRequest{SpaceId: ""}))
	var messagesResp *pbApic.ListChatMessagesResponse
	var initialThreadID string
	if threadsResp != nil && len(threadsResp.GetThreads()) > 0 {
		initialThreadID = threadsResp.GetThreads()[0].GetId()
		messagesResp = optional(api.ListChatMessages(ctx, &pbApic.ListChatMessagesRequest{ThreadId: initialThreadID}))
	}

	m.post(func() {
		m.Overview.Set(overview.GetOverview())
		m.SystemStatus.Set(sys)
		m.UserInfo.Set(user)
		m.Organisations.Set(orgs.GetOrganisations())
		if spacesResp != nil {
			m.Spaces.Set(spacesResp.GetSpaces())
			if m.ActiveSpaceID.Get() == "__default__" && len(spacesResp.GetSpaces()) > 0 {
				m.ActiveSpaceID.Set(spacesResp.GetSpaces()[0].GetId())
			}
		}
		m.Devices.Set(devices.GetDevices())
		m.People.Set(people.GetPeople())
		m.SSHKey.Set(key)
		m.Apps.Set(apps.GetApps())
		if catalogResp != nil {
			m.AppCatalog.Set(catalogResp.GetItems())
		}
		m.SupportedProvs.Set(types.GetProvisionerTypes())
		m.Provisioners.Set(provs.GetProvisioners())
		m.Instances.Set(instances.GetInstances())
		m.setTasks(tasks.GetTasks())
		m.NetworkState.Set(network.GetState())
		m.ExitRoutes.Set(routes.GetRoutes())
		m.setRuntimeState(runtime.GetState())
		m.LocalCommits.Set(commits.GetCommits())
		m.CommitGraph.Set(commits.GetGraph())
		if filesResp != nil {
			m.SpaceFiles.Set(filesResp.GetEntries())
		}
		if storageResp != nil {
			m.StorageSummary.Set(storageResp.GetSummary())
		}
		if continuityResp != nil {
			m.Continuity.Set(continuityResp.GetStatus())
		}
		if personasResp != nil {
			m.Personas.Set(personasResp.GetPersonas())
		}
		if threadsResp != nil {
			m.ChatThreads.Set(threadsResp.GetThreads())
			if m.SelectedThreadID.Get() == "" && initialThreadID != "" {
				m.SelectedThreadID.Set(initialThreadID)
			}
		}
		if messagesResp != nil && (m.SelectedThreadID.Get() == "" || m.SelectedThreadID.Get() == initialThreadID) {
			m.ChatMessages.Set(messagesResp.GetMessages())
		}
	})
	return nil
}

func (m *Model) refreshSpaces(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	resp, err := api.ListSpaces(ctx, &pbApic.ListSpacesRequest{})
	if err != nil {
		return err
	}
	m.post(func() { m.Spaces.Set(resp.GetSpaces()) })
	return nil
}

func (m *Model) refreshFiles(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	var spaceID, curPath string
	if !m.readOnGraph(ctx, func() {
		spaceID = m.EffectiveSpaceID()
		curPath = m.CurrentFilesPath.Get()
	}) {
		return ctx.Err()
	}
	entriesResp, err := api.ListSpaceFiles(ctx, &pbApic.ListSpaceFilesRequest{SpaceId: spaceID, Path: curPath})
	if err != nil {
		return err
	}
	summaryResp := optional(api.GetStorageSummary(ctx, &pbApic.GetStorageSummaryRequest{SpaceId: spaceID}))
	m.post(func() {
		m.SpaceFiles.Set(entriesResp.GetEntries())
		if summaryResp != nil {
			m.StorageSummary.Set(summaryResp.GetSummary())
		}
	})
	return nil
}

func (m *Model) refreshContinuity(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	var spaceID string
	if !m.readOnGraph(ctx, func() { spaceID = m.EffectiveSpaceID() }) {
		return ctx.Err()
	}
	resp, err := api.GetContinuityStatus(ctx, &pbApic.GetContinuityStatusRequest{SpaceId: spaceID})
	if err != nil {
		return err
	}
	m.post(func() { m.Continuity.Set(resp.GetStatus()) })
	return nil
}

func (m *Model) refreshCatalog(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	resp, err := api.ListAppCatalog(ctx, &pbApic.ListAppCatalogRequest{})
	if err != nil {
		return err
	}
	m.post(func() { m.AppCatalog.Set(resp.GetItems()) })
	return nil
}

func (m *Model) refreshAppGrants(appID string) func(context.Context, pbApic.ProtosClientApiClient) error {
	return func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
		resp, err := api.ListAppGrants(ctx, &pbApic.ListAppGrantsRequest{AppId: appID})
		if err != nil {
			return err
		}
		m.post(func() { m.AppGrants.Set(resp.GetGrants()) })
		return nil
	}
}

func (m *Model) refreshPersonas(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	var spaceID string
	if !m.readOnGraph(ctx, func() {
		spaceID = m.ActiveSpaceID.Get()
		if spaceID == "__default__" {
			spaceID = m.EffectiveSpaceID()
		}
	}) {
		return ctx.Err()
	}
	resp, err := api.ListPersonas(ctx, &pbApic.ListPersonasRequest{SpaceId: spaceID})
	if err != nil {
		return err
	}
	m.post(func() { m.Personas.Set(resp.GetPersonas()) })
	return nil
}

func (m *Model) refreshChat(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	var spaceID, selected string
	if !m.readOnGraph(ctx, func() {
		spaceID = m.ActiveSpaceID.Get()
		if spaceID == "__default__" {
			spaceID = m.EffectiveSpaceID()
		}
		selected = m.SelectedThreadID.Get()
	}) {
		return ctx.Err()
	}
	threadsResp, err := api.ListChatThreads(ctx, &pbApic.ListChatThreadsRequest{SpaceId: spaceID})
	if err != nil {
		return err
	}
	threads := threadsResp.GetThreads()
	found := false
	for _, th := range threads {
		if th.GetId() == selected {
			found = true
			break
		}
	}
	if !found {
		if len(threads) > 0 {
			selected = threads[0].GetId()
		} else {
			selected = ""
		}
	}
	var msgs []*pbApic.ChatMessage
	if selected != "" {
		if msgResp, err := api.ListChatMessages(ctx, &pbApic.ListChatMessagesRequest{ThreadId: selected}); err == nil {
			msgs = msgResp.GetMessages()
		}
	}
	m.post(func() {
		m.ChatThreads.Set(threads)
		m.SelectedThreadID.Set(selected)
		m.ChatMessages.Set(msgs)
	})
	return nil
}

func (m *Model) SelectThread(threadID string) {
	m.SelectedThreadID.Set(threadID)
	if threadID == "" {
		m.ChatMessages.Set(nil)
		return
	}
	m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
		resp, err := api.ListChatMessages(ctx, &pbApic.ListChatMessagesRequest{ThreadId: threadID})
		if err != nil {
			return err
		}
		m.post(func() {
			if m.SelectedThreadID.Get() == threadID {
				m.ChatMessages.Set(resp.GetMessages())
			}
		})
		return nil
	})
}

func (m *Model) refreshOverview(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	user := optional(api.GetUserInfo(ctx, &pbApic.GetUserInfoRequest{}))
	orgs := optional(api.ListOrganisations(ctx, &pbApic.ListOrganisationsRequest{}))
	devices := optional(api.GetUserDevices(ctx, &pbApic.GetUserDevicesRequest{}))
	people := optional(api.ListPeople(ctx, &pbApic.ListPeopleRequest{}))
	key := optional(api.GetLocalSSHKey(ctx, &pbApic.GetLocalSSHKeyRequest{}))
	m.post(func() {
		m.People.Set(people.GetPeople())
		m.UserInfo.Set(user)
		m.Organisations.Set(orgs.GetOrganisations())
		m.Devices.Set(devices.GetDevices())
		m.SSHKey.Set(key)
	})
	return nil
}

func (m *Model) refreshHome(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	resp, err := api.GetOverview(ctx, &pbApic.GetOverviewRequest{})
	if err != nil {
		return err
	}
	tasks := optional(api.GetTasks(ctx, &pbApic.GetTasksRequest{MaxResults: 200}))
	spacesResp := optional(api.ListSpaces(ctx, &pbApic.ListSpacesRequest{}))
	m.post(func() {
		o := resp.GetOverview()
		m.Overview.Set(o)
		m.Apps.Set(o.GetApps())
		if tasks != nil {
			m.setTasks(tasks.GetTasks())
		}
		if spacesResp != nil {
			m.Spaces.Set(spacesResp.GetSpaces())
			if m.ActiveSpaceID.Get() == "__default__" && len(spacesResp.GetSpaces()) > 0 {
				m.ActiveSpaceID.Set(spacesResp.GetSpaces()[0].GetId())
			}
		}
	})
	return nil
}

func (m *Model) refreshApps(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	resp, err := api.GetApps(ctx, &pbApic.GetAppsRequest{})
	if err != nil {
		return err
	}
	m.post(func() { m.Apps.Set(resp.GetApps()) })
	return nil
}

func (m *Model) refreshProvisioners(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	types := optional(api.GetSupportedProvisioners(ctx, &pbApic.GetSupportedProvisionersRequest{}))
	provs := optional(api.GetProvisioners(ctx, &pbApic.GetProvisionersRequest{}))
	m.post(func() {
		m.SupportedProvs.Set(types.GetProvisionerTypes())
		m.Provisioners.Set(provs.GetProvisioners())
	})
	return nil
}

func (m *Model) refreshInstances(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	resp, err := api.GetInstances(ctx, &pbApic.GetInstancesRequest{})
	if err != nil {
		return err
	}
	m.post(func() { m.Instances.Set(resp.GetInstances()) })
	return nil
}

func (m *Model) refreshNetworkFor(instance string, supported, enabled bool) func(context.Context, pbApic.ProtosClientApiClient) error {
	return func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
		if !supported || !enabled {
			m.post(func() {
				m.NetworkState.Set(nil)
				m.ExitRoutes.Set(nil)
			})
			return nil
		}
		state, err := api.GetNetworkState(ctx, &pbApic.GetNetworkStateRequest{Instance: instance})
		if err != nil {
			return err
		}
		routes, err := api.GetExitRoutes(ctx, &pbApic.GetExitRoutesRequest{Instance: instance})
		if err != nil {
			return err
		}
		m.post(func() {
			m.NetworkState.Set(state.GetState())
			m.ExitRoutes.Set(routes.GetRoutes())
		})
		return nil
	}
}

func (m *Model) refreshTasks(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	resp, err := api.GetTasks(ctx, &pbApic.GetTasksRequest{MaxResults: 200})
	if err != nil {
		return err
	}
	done := make(chan string, 1)
	m.post(func() {
		m.setTasks(resp.GetTasks())
		done <- m.SelectedTaskID.Get()
	})
	select {
	case id := <-done:
		if id != "" {
			return m.loadTaskDetail(ctx, api, id)
		}
	case <-ctx.Done():
	}
	return nil
}

func (m *Model) loadTaskDetail(ctx context.Context, api pbApic.ProtosClientApiClient, id string) error {
	resp, err := api.GetTask(ctx, &pbApic.GetTaskRequest{Id: id, IncludeEvents: true})
	if err != nil {
		return err
	}
	m.post(func() {
		if m.SelectedTaskID.Get() != id {
			return
		}
		if resp.GetTask() != nil {
			m.upsertTask(resp.GetTask())
		}
		m.TaskEvents.Set(resp.GetEvents())
	})
	return nil
}

func (m *Model) followTask(id, title string) {
	if strings.TrimSpace(id) == "" {
		return
	}
	m.Toasts.Show(ui.ToastContent{ID: "task-" + id, Type: ui.ToastInfo, Title: title, Description: "This runs in the background.",
		Action: "View progress", OnAction: func() {
			m.Select(SectionActivity)
			m.SelectTask(id)
		}})
}

func (m *Model) SelectTask(id string) {
	m.stopTaskWatcher()
	id = strings.TrimSpace(id)
	m.SelectedTaskID.Set(id)
	m.TaskEvents.Set(nil)
	m.TaskLiveUpdate.Set(nil)
	if id == "" {
		return
	}
	m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
		if err := m.loadTaskDetail(ctx, api, id); err != nil {
			return err
		}
		m.post(func() { m.startTaskWatcher(id) })
		return nil
	})
}

func (m *Model) SelectedTask() *pbApic.Task {
	id := m.SelectedTaskID.Get()
	for _, task := range m.Tasks.Get() {
		if task.GetId() == id {
			return task
		}
	}
	return nil
}

func (m *Model) setTasks(tasks []*pbApic.Task) {
	m.Tasks.Set(tasks)
	id := m.SelectedTaskID.Get()
	if id == "" {
		return
	}
	if slices.ContainsFunc(tasks, func(t *pbApic.Task) bool { return t.GetId() == id }) {
		return
	}
	m.stopTaskWatcher()
	m.SelectedTaskID.Set("")
	m.TaskEvents.Set(nil)
	m.TaskLiveUpdate.Set(nil)
}

func (m *Model) upsertTask(task *pbApic.Task) {
	tasks := slices.Clone(m.Tasks.Get())
	for i, existing := range tasks {
		if existing.GetId() == task.GetId() {
			tasks[i] = task
			m.Tasks.Set(tasks)
			return
		}
	}
	m.Tasks.Set(append([]*pbApic.Task{task}, tasks...))
}

func (m *Model) refreshDeployOptions(provisioner, location string, then func(*pbApic.GetInstanceDeployOptionsResponse)) func(context.Context, pbApic.ProtosClientApiClient) error {
	return func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
		resp, err := api.GetInstanceDeployOptions(ctx, &pbApic.GetInstanceDeployOptionsRequest{Provisioner: provisioner, Location: location})
		if err != nil {
			return err
		}
		m.post(func() {
			m.DeployOptions.Set(resp)
			if then != nil {
				then(resp)
			}
		})
		return nil
	}
}

func (m *Model) refreshHistory(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	runtime, err := api.GetRuntimeState(ctx, &pbApic.GetRuntimeStateRequest{})
	if err != nil {
		return err
	}
	commits, err := api.GetLocalCommits(ctx, &pbApic.GetLocalCommitsRequest{})
	if err != nil {
		return err
	}
	m.post(func() {
		m.setRuntimeState(runtime.GetState())
		m.LocalCommits.Set(commits.GetCommits())
		m.CommitGraph.Set(commits.GetGraph())
	})
	return nil
}

func (m *Model) refreshStatus(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	resp, err := api.GetSystemStatus(ctx, &pbApic.GetSystemStatusRequest{})
	if err != nil {
		return err
	}
	m.post(func() { m.SystemStatus.Set(resp.GetStatus()) })
	return nil
}

func (m *Model) setRuntimeState(state *pbApic.RuntimeState) {
	m.RuntimeState.Set(state)
	peers := slices.Clone(state.GetPeerStatuses())
	sort.SliceStable(peers, func(i, j int) bool {
		if peers[i].GetRouted() != peers[j].GetRouted() {
			return peers[i].GetRouted()
		}
		return peers[i].GetPeerId() < peers[j].GetPeerId()
	})
	m.RuntimePeers.Set(peers)
}

func (m *Model) SetProvisionerImages(images map[string]*pbApic.ProvisionerImage) {
	entries := make([]imageEntry, 0, len(images))
	for key, image := range images {
		entries = append(entries, imageEntry{Key: key, Image: image})
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i].Image, entries[j].Image
		if a.GetUpdatedAtUnix() != b.GetUpdatedAtUnix() {
			return a.GetUpdatedAtUnix() > b.GetUpdatedAtUnix()
		}
		return orText(a.GetName(), entries[i].Key) < orText(b.GetName(), entries[j].Key)
	})
	m.ProvImages.Set(entries)
}

// Initialization mode: shown until the core reports a user.

func (m *Model) enterInitialization() {
	m.NeedsInit.Set(true)
	m.Section.Set(SectionPeople)
	m.Toasts.DismissAll()
	m.clearLoadedData()
	m.stopChangeWatcher()
	m.startInitializationProbe()
}

func (m *Model) LeaveInitialization() {
	m.NeedsInit.Set(false)
	m.Section.Set(SectionHome)
	m.stopInitializationProbe()
	m.Run(m.refreshAll)
	m.startChangeWatcher()
}

func (m *Model) CheckInitialization(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	user, err := api.GetUserInfo(ctx, &pbApic.GetUserInfoRequest{})
	if err != nil {
		return err
	}
	m.post(func() {
		m.UserInfo.Set(user)
		m.LeaveInitialization()
	})
	return nil
}

func (m *Model) startInitializationProbe() {
	if m.probeStop != nil {
		return
	}
	stop := make(chan struct{})
	m.probeStop = stop
	go func() {
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-m.ctx.Done():
				return
			case <-ticker.C:
				m.post(func() {
					if !m.NeedsInit.Get() || m.IsBusy() || !m.Running() {
						return
					}
					api := m.API()
					go func() {
						if user, err := api.GetUserInfo(m.ctx, &pbApic.GetUserInfoRequest{}); err == nil {
							m.post(func() {
								if m.NeedsInit.Get() {
									m.UserInfo.Set(user)
									m.LeaveInitialization()
								}
							})
						}
					}()
				})
			}
		}
	}()
}

func (m *Model) stopInitializationProbe() {
	if m.probeStop != nil {
		close(m.probeStop)
		m.probeStop = nil
	}
}

func (m *Model) clearLoadedData() {
	m.stopTaskWatcher()
	m.Spaces.Set(nil)
	m.UserInfo.Set(nil)
	m.Devices.Set(nil)
	m.SSHKey.Set(nil)
	m.Apps.Set(nil)
	m.AppCatalog.Set(nil)
	m.AppGrants.Set(nil)
	m.SupportedProvs.Set(nil)
	m.Provisioners.Set(nil)
	m.Instances.Set(nil)
	m.Tasks.Set(nil)
	m.SelectedTaskID.Set("")
	m.TaskEvents.Set(nil)
	m.TaskLiveUpdate.Set(nil)
	m.NetworkState.Set(nil)
	m.ExitRoutes.Set(nil)
	m.Releases.Set(nil)
	m.ProvImages.Set(nil)
	m.setRuntimeState(nil)
	m.LocalCommits.Set(nil)
	m.CommitGraph.Set(nil)
	m.SystemStatus.Set(nil)
	m.DeployOptions.Set(nil)
	m.OutputText.Set("")
	m.Overview.Set(nil)
	m.SpaceFiles.Set(nil)
	m.CurrentFilesPath.Set("")
	m.SelectedFilePath.Set("")
	m.StorageSummary.Set(nil)
	m.Continuity.Set(nil)
	m.Personas.Set(nil)
	m.ChatThreads.Set(nil)
	m.SelectedThreadID.Set("")
	m.ChatMessages.Set(nil)
}

// Live refresh: WatchChanges with a 3 s heartbeat, debounced by 500 ms.

func (m *Model) startChangeWatcher() {
	if m.NeedsInit.Get() || m.watchCancel != nil {
		return
	}
	api := m.API()
	if api == nil {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.watchCancel = cancel
	go func() {
		stream, err := api.WatchChanges(ctx, &pbApic.WatchChangesRequest{HeartbeatIntervalMs: 3000})
		if err == nil {
			for {
				change, recvErr := stream.Recv()
				if recvErr != nil {
					err = recvErr
					break
				}
				m.post(func() { m.scheduleLiveRefresh(change) })
			}
		}
		m.post(func() {
			m.watchCancel = nil
			if ctx.Err() == nil && !errors.Is(err, io.EOF) {
				m.ShowFailure("Live refresh stopped", err)
			}
		})
	}()
}

func (m *Model) stopChangeWatcher() {
	if m.watchCancel != nil {
		m.watchCancel()
		m.watchCancel = nil
	}
	if m.liveTimer != nil {
		m.liveTimer.Stop()
		m.liveTimer = nil
	}
	clear(m.pendingTables)
	m.pendingRuntime, m.pendingHeartbeat = false, false
}

func (m *Model) scheduleLiveRefresh(change *pbApic.WatchChangesResponse) {
	if m.NeedsInit.Get() {
		return
	}
	heartbeat := change.GetReason() == "heartbeat"
	section := m.Section.Get()
	if heartbeat && section != SectionHistory && section != SectionDiagnostics && section != SectionActivity && section != SectionContinuity {
		return
	}
	for _, table := range change.GetTableNames() {
		m.pendingTables[table] = struct{}{}
	}
	m.pendingRuntime = m.pendingRuntime || change.GetRuntimeChanged()
	m.pendingHeartbeat = m.pendingHeartbeat || heartbeat
	if m.liveTimer == nil {
		m.liveTimer = time.AfterFunc(500*time.Millisecond, func() { m.post(m.performLiveRefresh) })
	}
}

func (m *Model) performLiveRefresh() {
	m.liveTimer = nil
	if m.NeedsInit.Get() {
		return
	}
	tables := m.pendingTables
	m.pendingTables = map[string]struct{}{}
	runtimeChanged, heartbeat := m.pendingRuntime, m.pendingHeartbeat
	m.pendingRuntime, m.pendingHeartbeat = false, false
	dataOnly := heartbeat || (runtimeChanged && len(tables) == 0)
	_, tasksChanged := tables["tasks"]
	_, eventsChanged := tables["task_events"]
	_, spacesChanged := tables["spaces"]

	var refresh func(context.Context, pbApic.ProtosClientApiClient) error
	switch m.Section.Get() {
	case SectionHome:
		if !heartbeat {
			refresh = m.refreshHome
		}
	case SectionChat:
		if !dataOnly {
			refresh = m.refreshChat
		}
	case SectionPeople:
		if !dataOnly {
			refresh = func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				_ = m.refreshOverview(ctx, api)
				return m.refreshPersonas(ctx, api)
			}
		}
	case SectionApps:
		if !dataOnly {
			refresh = m.refreshApps
		}
	case SectionFiles:
		if !dataOnly {
			refresh = m.refreshFiles
		}
	case SectionMachines:
		if !dataOnly {
			switch m.MachinesTab.Get() {
			case "providers":
				refresh = m.refreshProvisioners
			case "mesh":
				if m.SupportsNetwork() {
					refresh = m.refreshNetworkFor("", true, m.NetworkEnabled())
				}
			default:
				refresh = m.refreshInstances
			}
		}
	case SectionContinuity:
		if heartbeat || runtimeChanged || len(tables) > 0 {
			refresh = m.refreshContinuity
		}
	case SectionHistory:
		if heartbeat || runtimeChanged || len(tables) > 0 {
			refresh = m.refreshHistory
		}
	case SectionActivity:
		if heartbeat || runtimeChanged || tasksChanged || eventsChanged {
			refresh = m.refreshTasks
		}
	case SectionDiagnostics:
		if heartbeat || runtimeChanged || len(tables) > 0 {
			refresh = m.refreshStatus
		}
	}

	if spacesChanged {
		api := m.API()
		go func() { _ = m.refreshSpaces(m.ctx, api) }()
	}
	if !heartbeat && m.Section.Get() != SectionHome {
		api := m.API()
		go func() {
			if resp, err := api.GetOverview(m.ctx, &pbApic.GetOverviewRequest{}); err == nil {
				m.post(func() { m.Overview.Set(resp.GetOverview()) })
			}
		}()
	}
	if (tasksChanged || runtimeChanged) && m.Section.Get() != SectionHome && m.Section.Get() != SectionActivity {
		api := m.API()
		go func() { _ = m.refreshTasks(m.ctx, api) }()
	}
	if refresh == nil {
		return
	}
	api := m.API()
	go func() {
		if err := refresh(m.ctx, api); err != nil && m.ctx.Err() == nil {
			m.post(func() { m.ShowFailure("Refresh failed", err) })
		}
	}()
}

// Task watch: live progress of the selected task.

func (m *Model) startTaskWatcher(id string) {
	if m.taskWatchCancel != nil || id == "" || m.SelectedTaskID.Get() != id {
		return
	}
	api := m.API()
	if api == nil {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.taskWatchCancel = cancel
	go func() {
		stream, err := api.WatchTask(ctx, &pbApic.WatchTaskRequest{Id: id, IncludeSnapshot: true, HeartbeatIntervalMs: 5000})
		if err == nil {
			for {
				resp, recvErr := stream.Recv()
				if recvErr != nil {
					err = recvErr
					break
				}
				m.post(func() { m.applyTaskWatch(id, resp) })
			}
		}
		m.post(func() {
			if ctx.Err() != nil {
				return
			}
			m.taskWatchCancel = nil
			if !errors.Is(err, io.EOF) && m.SelectedTaskID.Get() == id {
				m.ShowFailure("Task progress stopped", err)
			}
		})
	}()
}

func (m *Model) stopTaskWatcher() {
	if m.taskWatchCancel != nil {
		m.taskWatchCancel()
		m.taskWatchCancel = nil
	}
}

func (m *Model) applyTaskWatch(id string, resp *pbApic.WatchTaskResponse) {
	if m.SelectedTaskID.Get() != id {
		return
	}
	if task := resp.GetTask(); task != nil && task.GetId() == id {
		m.upsertTask(task)
	}
	update := resp.GetUpdate()
	if update == nil || update.GetTaskId() != id {
		return
	}
	m.TaskLiveUpdate.Set(update)
	for _, task := range m.Tasks.Get() {
		if task.GetId() == id {
			next := cloneTask(task)
			next.Status, next.Message, next.Progress, next.UpdatedAt = update.GetStatus(), update.GetMessage(), update.GetProgress(), update.GetCreatedAt()
			m.upsertTask(next)
			break
		}
	}
	if update.GetDurable() {
		event := &pbApic.TaskEvent{TaskId: update.GetTaskId(), Status: update.GetStatus(), Message: update.GetMessage(),
			Progress: update.GetProgress(), DetailsJson: update.GetDetailsJson(), CreatedAt: update.GetCreatedAt()}
		events := m.TaskEvents.Get()
		for _, existing := range events {
			if existing.GetTaskId() == event.TaskId && existing.GetStatus() == event.Status && existing.GetProgress() == event.Progress &&
				existing.GetMessage() == event.Message && existing.GetDetailsJson() == event.DetailsJson && existing.GetCreatedAt() == event.CreatedAt {
				return
			}
		}
		m.TaskEvents.Set(append(slices.Clone(events), event))
	}
}
