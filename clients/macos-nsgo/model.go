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
	pbApic "github.com/protosio/protos/apic/proto"
)

// Section is a sidebar destination, in the Flutter client's order.
type Section string

const (
	SectionOverview     Section = "overview"
	SectionApps         Section = "apps"
	SectionProvisioners Section = "provisioners"
	SectionInstances    Section = "instances"
	SectionTasks        Section = "tasks"
	SectionNetwork      Section = "network"
	SectionReleases     Section = "releases"
	SectionDvc          Section = "dvc"
	SectionStatus       Section = "status"
)

var allSections = []Section{
	SectionOverview, SectionApps, SectionProvisioners, SectionInstances, SectionTasks,
	SectionNetwork, SectionReleases, SectionDvc, SectionStatus,
}

func (s Section) Label() string {
	switch s {
	case SectionOverview:
		return "Overview"
	case SectionApps:
		return "Apps"
	case SectionProvisioners:
		return "Provisioners"
	case SectionInstances:
		return "Instances"
	case SectionTasks:
		return "Tasks"
	case SectionNetwork:
		return "Network"
	case SectionReleases:
		return "Releases"
	case SectionDvc:
		return "P2P DVC"
	case SectionStatus:
		return "Status"
	}
	return string(s)
}

type DaemonStatus int

const (
	DaemonStarting DaemonStatus = iota
	DaemonRunning
	DaemonFailed
)

func sig[T any](cx *core.Scope, v T) *core.Signal[T] { return core.NewSignalFunc(cx, v, nil) }

// Model is the client state, ported from the Flutter AppModel. Every API call
// runs on a goroutine and posts its result back to the graph.
type Model struct {
	cx  *core.Scope
	ctx context.Context

	mu   sync.Mutex
	sess *session

	Daemon      *core.Signal[DaemonStatus]
	DaemonError *core.Signal[string]
	Section     *core.Signal[Section]
	Message     *core.Signal[string]
	Busy        *core.Signal[int]
	NeedsInit   *core.Signal[bool]

	UserInfo         *core.Signal[*pbApic.GetUserInfoResponse]
	DeviceInvite     *core.Signal[*pbApic.StartDeviceInviteResponse]
	Organisations    *core.Signal[[]*pbApic.Organisation]
	Nearby           *core.Signal[[]*pbApic.NearbyOrganisation]
	Devices          *core.Signal[[]*pbApic.UserDevice]
	SSHKey           *core.Signal[*pbApic.GetLocalSSHKeyResponse]
	Apps             *core.Signal[[]*pbApic.App]
	SupportedProvs   *core.Signal[[]*pbApic.ProvisionerType]
	Provisioners     *core.Signal[[]*pbApic.Provisioner]
	Instances        *core.Signal[[]*pbApic.CloudInstance]
	Tasks            *core.Signal[[]*pbApic.Task]
	SelectedTaskID   *core.Signal[string]
	TaskEvents       *core.Signal[[]*pbApic.TaskEvent]
	TaskLiveUpdate   *core.Signal[*pbApic.TaskProgressUpdate]
	NetworkState     *core.Signal[*pbApic.NetworkState]
	ExitRoutes       *core.Signal[[]*pbApic.ExitRoute]
	Releases         *core.Signal[[]*pbApic.Release]
	ProvImages       *core.Signal[[]imageEntry]
	RuntimeState     *core.Signal[*pbApic.RuntimeState]
	RuntimePeers     *core.Signal[[]*pbApic.RuntimePeerStatus]
	LocalCommits     *core.Signal[[]*pbApic.Commit]
	SystemStatus     *core.Signal[*pbApic.SystemStatus]
	DeployOptions    *core.Signal[*pbApic.GetInstanceDeployOptionsResponse]
	OutputText       *core.Signal[string]
	watchCancel      context.CancelFunc
	taskWatchCancel  context.CancelFunc
	liveTimer        *time.Timer
	pendingTables    map[string]struct{}
	pendingRuntime   bool
	pendingHeartbeat bool
	probeStop        chan struct{}
}

// imageEntry is one provisioner image keyed as the core returns it.
type imageEntry struct {
	Key   string
	Image *pbApic.ProvisionerImage
}

func NewModel(cx *core.Scope, ctx context.Context) *Model {
	return &Model{
		cx:             cx,
		ctx:            ctx,
		Daemon:         sig(cx, DaemonStarting),
		DaemonError:    sig(cx, ""),
		Section:        sig(cx, SectionOverview),
		Message:        sig(cx, ""),
		Busy:           sig(cx, 0),
		NeedsInit:      sig(cx, false),
		UserInfo:       sig[*pbApic.GetUserInfoResponse](cx, nil),
		DeviceInvite:   sig[*pbApic.StartDeviceInviteResponse](cx, nil),
		Organisations:  sig[[]*pbApic.Organisation](cx, nil),
		Nearby:         sig[[]*pbApic.NearbyOrganisation](cx, nil),
		Devices:        sig[[]*pbApic.UserDevice](cx, nil),
		SSHKey:         sig[*pbApic.GetLocalSSHKeyResponse](cx, nil),
		Apps:           sig[[]*pbApic.App](cx, nil),
		SupportedProvs: sig[[]*pbApic.ProvisionerType](cx, nil),
		Provisioners:   sig[[]*pbApic.Provisioner](cx, nil),
		Instances:      sig[[]*pbApic.CloudInstance](cx, nil),
		Tasks:          sig[[]*pbApic.Task](cx, nil),
		SelectedTaskID: sig(cx, ""),
		TaskEvents:     sig[[]*pbApic.TaskEvent](cx, nil),
		TaskLiveUpdate: sig[*pbApic.TaskProgressUpdate](cx, nil),
		NetworkState:   sig[*pbApic.NetworkState](cx, nil),
		ExitRoutes:     sig[[]*pbApic.ExitRoute](cx, nil),
		Releases:       sig[[]*pbApic.Release](cx, nil),
		ProvImages:     sig[[]imageEntry](cx, nil),
		RuntimeState:   sig[*pbApic.RuntimeState](cx, nil),
		RuntimePeers:   sig[[]*pbApic.RuntimePeerStatus](cx, nil),
		LocalCommits:   sig[[]*pbApic.Commit](cx, nil),
		SystemStatus:   sig[*pbApic.SystemStatus](cx, nil),
		DeployOptions:  sig[*pbApic.GetInstanceDeployOptionsResponse](cx, nil),
		OutputText:     sig(cx, ""),
		pendingTables:  map[string]struct{}{},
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

// IsBusy reports whether any operation is running.
func (m *Model) IsBusy() bool { return m.Busy.Get() > 0 }

func (m *Model) Running() bool { return m.Daemon.Get() == DaemonRunning }

// Run executes op off the graph, tracking busy state and showing its error
// in the message bar, as the Flutter model's run does. Call it on the graph.
func (m *Model) Run(op func(ctx context.Context, api pbApic.ProtosClientApiClient) error) {
	m.Busy.Update(func(n int) int { return n + 1 })
	m.Message.Set("")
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
			if err != nil && m.ctx.Err() == nil {
				log.Printf("Protos operation failed: %v", err)
				m.Message.Set(apiError(err).Error())
			}
		})
	}()
}

// network capability, from the last system status.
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

// Select changes the visible section, with the Flutter rules.
func (m *Model) Select(section Section) {
	if m.NeedsInit.Get() && section != SectionOverview {
		return
	}
	if section == SectionNetwork && !m.SupportsNetwork() {
		return
	}
	if m.Section.Get() == section {
		return
	}
	m.Section.Set(section)
	if !m.Running() {
		return
	}
	switch section {
	case SectionDvc:
		m.Run(m.refreshDvc)
	case SectionStatus:
		m.Run(m.refreshStatus)
	case SectionTasks:
		m.Run(m.refreshTasks)
	}
}

// Start opens the core and loads the first state.
func (m *Model) Start() {
	m.Busy.Update(func(n int) int { return n + 1 })
	go func() {
		s, err := startSession(m.ctx, startConfig())
		if err != nil {
			m.post(func() {
				m.Busy.Update(func(n int) int { return max(0, n-1) })
				m.Daemon.Set(DaemonFailed)
				m.DaemonError.Set(err.Error())
				m.Message.Set(err.Error())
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

// Stop closes the core, as the app quits.
func (m *Model) Stop() error {
	m.stopChangeWatcher()
	m.stopTaskWatcher()
	m.mu.Lock()
	s := m.sess
	m.sess = nil
	m.mu.Unlock()
	return s.stop()
}

// optional ignores a failed read, as the Flutter refreshAll does.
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
	devices := optional(api.GetUserDevices(ctx, &pbApic.GetUserDevicesRequest{}))
	key := optional(api.GetLocalSSHKey(ctx, &pbApic.GetLocalSSHKeyRequest{}))
	apps := optional(api.GetApps(ctx, &pbApic.GetAppsRequest{}))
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
	m.post(func() {
		m.SystemStatus.Set(sys)
		m.UserInfo.Set(user)
		m.Organisations.Set(orgs.GetOrganisations())
		m.Devices.Set(devices.GetDevices())
		m.SSHKey.Set(key)
		m.Apps.Set(apps.GetApps())
		m.SupportedProvs.Set(types.GetProvisionerTypes())
		m.Provisioners.Set(provs.GetProvisioners())
		m.Instances.Set(instances.GetInstances())
		m.setTasks(tasks.GetTasks())
		m.NetworkState.Set(network.GetState())
		m.ExitRoutes.Set(routes.GetRoutes())
		m.setRuntimeState(runtime.GetState())
		m.LocalCommits.Set(commits.GetCommits())
	})
	return nil
}

func (m *Model) refreshOverview(ctx context.Context, api pbApic.ProtosClientApiClient) error {
	user := optional(api.GetUserInfo(ctx, &pbApic.GetUserInfoRequest{}))
	orgs := optional(api.ListOrganisations(ctx, &pbApic.ListOrganisationsRequest{}))
	devices := optional(api.GetUserDevices(ctx, &pbApic.GetUserDevicesRequest{}))
	key := optional(api.GetLocalSSHKey(ctx, &pbApic.GetLocalSSHKeyRequest{}))
	m.post(func() {
		m.UserInfo.Set(user)
		m.Organisations.Set(orgs.GetOrganisations())
		m.Devices.Set(devices.GetDevices())
		m.SSHKey.Set(key)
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

// refreshNetworkFor loads the network view, optionally of another instance.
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

// SelectTask shows a task's detail and follows its live progress.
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

// SelectedTask is the selected task's latest record.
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

func (m *Model) refreshDvc(ctx context.Context, api pbApic.ProtosClientApiClient) error {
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
	m.Section.Set(SectionOverview)
	m.Message.Set("")
	m.clearLoadedData()
	m.stopChangeWatcher()
	m.startInitializationProbe()
}

// LeaveInitialization loads everything once the core has a user.
func (m *Model) LeaveInitialization() {
	m.NeedsInit.Set(false)
	m.Section.Set(SectionOverview)
	m.stopInitializationProbe()
	m.Run(m.refreshAll)
	m.startChangeWatcher()
}

// CheckInitialization leaves initialization once a user exists.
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
	m.UserInfo.Set(nil)
	m.Devices.Set(nil)
	m.SSHKey.Set(nil)
	m.Apps.Set(nil)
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
	m.SystemStatus.Set(nil)
	m.DeployOptions.Set(nil)
	m.OutputText.Set("")
}

// Live refresh: WatchChanges with a 3 s heartbeat, debounced by 500 ms, and
// refreshing only the visible section, with the Flutter client's rules.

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
				m.Message.Set("Live refresh stopped: " + apiError(err).Error())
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
	if heartbeat && section != SectionDvc && section != SectionStatus && section != SectionTasks {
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
	var refresh func(context.Context, pbApic.ProtosClientApiClient) error
	switch m.Section.Get() {
	case SectionOverview:
		if !dataOnly {
			refresh = m.refreshOverview
		}
	case SectionApps:
		if !dataOnly {
			refresh = m.refreshApps
		}
	case SectionProvisioners:
		if !dataOnly {
			refresh = m.refreshProvisioners
		}
	case SectionInstances:
		if !dataOnly {
			refresh = m.refreshInstances
		}
	case SectionTasks:
		if heartbeat || runtimeChanged || tasksChanged || eventsChanged {
			refresh = m.refreshTasks
		}
	case SectionNetwork:
		if !heartbeat && m.SupportsNetwork() {
			refresh = m.refreshNetworkFor("", true, m.NetworkEnabled())
		}
	case SectionDvc:
		if heartbeat || runtimeChanged || len(tables) > 0 {
			refresh = m.refreshDvc
		}
	case SectionStatus:
		if heartbeat || runtimeChanged || len(tables) > 0 {
			refresh = m.refreshStatus
		}
	}
	if refresh == nil {
		return
	}
	// Live refreshes do not show the busy spinner, as in Flutter's
	// unawaited background refresh; errors still reach the message bar.
	api := m.API()
	go func() {
		if err := refresh(m.ctx, api); err != nil && m.ctx.Err() == nil {
			m.post(func() { m.Message.Set(apiError(err).Error()) })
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
				m.Message.Set("Task progress stopped: " + apiError(err).Error())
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
