package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// tasksView lists background tasks and follows the selected one live.
func tasksView(cx *core.Scope, m *Model) core.Node {
	return page(
		headingRow("Background Tasks", button("Refresh", ui.ButtonOutline, m.IsBusy, func() { m.Run(m.refreshTasks) })),
		rows[*pbApic.Task]{Rows: m.Tasks.Get, Empty: "No tasks", Height: 280, ID: (*pbApic.Task).GetId, TestID: "tasks",
			Selected: m.SelectedTaskID.Get, OnSelect: m.SelectTask,
			Columns: []column[*pbApic.Task]{
				colFlex("Title", 2, taskTitle),
				col("Status", func(r *pbApic.Task) string { return taskStatusValue(r.GetStatus()) }),
				col("Owner", func(r *pbApic.Task) string { return shortPeerID(r.GetOwnerPeerId()) }),
				col("Progress", func(r *pbApic.Task) string { return progressLabel(r.GetProgress()) }),
				colFlex("Updated", 2, func(r *pbApic.Task) string { return taskDateLabel(r.GetUpdatedAt()) }),
				colFlex("Message", 2, (*pbApic.Task).GetMessage),
			}},
		sectionGap(),
		core.Show{When: func() bool { return m.SelectedTask() == nil }, Then: func(cx *core.Scope) core.Node {
			return monoPane(cx, func() string { return "Select a task to inspect its progress and details." }, 64)
		}, Else: func(cx *core.Scope) core.Node { return taskDetail(cx, m) }},
	)
}

func taskDetail(cx *core.Scope, m *Model) core.Node {
	task := func() *pbApic.Task { return m.SelectedTask() }
	return core.View{Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Margin: core.Edges{Bottom: 8}}, Children: []core.Node{
			core.View{Style: core.Style{FlexGrow: 1}, Children: []core.Node{
				core.Text{ContentFunc: func() string { return taskTitle(task()) }, Style: ui.TypeTitle, TestID: "task-title"},
			}},
			statusBadge(func() string { return task().GetStatus() }),
		}},
		ui.Progress{Value: func() float32 { return progressValue(task().GetProgress()) }, Label: "Task progress"},
		core.Show{When: func() bool { return m.TaskLiveUpdate.Get() != nil }, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{Margin: core.Edges{Top: 12}}, Children: []core.Node{taskLiveUpdate(cx, m)}}
		}},
		space(12),
		core.Dynamic(func(cx *core.Scope) core.Node {
			t := task()
			return kvWrap(cx, kv{"ID", t.GetId()}, kv{"Stream", t.GetStream()}, kv{"Subject", taskSubjectLabel(t)},
				kv{"Owner", shortPeerID(t.GetOwnerPeerId())}, kv{"Status", taskStatusValue(t.GetStatus())},
				kv{"Progress", progressLabel(t.GetProgress())}, kv{"Attempts", taskAttemptsLabel(t)},
				kv{"Created", taskDateLabel(t.GetCreatedAt())}, kv{"Updated", taskDateLabel(t.GetUpdatedAt())},
				kv{"Started", taskDateLabel(t.GetStartedAt())}, kv{"Finished", taskDateLabel(t.GetFinishedAt())})
		}),
		core.Dynamic(func(cx *core.Scope) core.Node {
			t := task()
			var lines []string
			if msg := nonEmpty(t.GetMessage()); msg != "" {
				lines = append(lines, msg)
			}
			if errText := nonEmpty(t.GetErrorMessage()); errText != "" {
				lines = append(lines, "Error: "+errText)
			}
			if len(lines) == 0 {
				return nil
			}
			text := strings.Join(lines, "\n")
			return core.View{Style: core.Style{Margin: core.Edges{Top: 18}}, Children: []core.Node{
				heading("Message"),
				monoPane(cx, func() string { return text }, 72),
			}}
		}),
		space(18),
		core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 18}, Children: []core.Node{
			core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(320)}, Children: []core.Node{
				heading("Payload"),
				monoPane(cx, func() string { return prettyJSON(task().GetPayloadJson()) }, 92),
			}},
			core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(320)}, Children: []core.Node{
				heading("Result"),
				monoPane(cx, func() string { return prettyJSON(task().GetResultJson()) }, 92),
			}},
		}},
		sectionGap(),
		heading("Events"),
		rows[*pbApic.TaskEvent]{Rows: m.TaskEvents.Get, Empty: "No events", Height: 240, TestID: "task-events",
			ID: func(r *pbApic.TaskEvent) string {
				return fmt.Sprintf("%s|%s|%d|%s", r.GetCreatedAt(), r.GetStatus(), r.GetProgress(), r.GetMessage())
			},
			Columns: []column[*pbApic.TaskEvent]{
				col("Status", func(r *pbApic.TaskEvent) string { return taskStatusValue(r.GetStatus()) }),
				col("Progress", func(r *pbApic.TaskEvent) string { return progressLabel(r.GetProgress()) }),
				colFlex("Created", 2, func(r *pbApic.TaskEvent) string { return taskDateLabel(r.GetCreatedAt()) }),
				colFlex("Message", 2, (*pbApic.TaskEvent).GetMessage),
				colFlex("Details", 2, func(r *pbApic.TaskEvent) string { return taskDetailsSummary(r.GetDetailsJson()) }),
			}},
	}}
}

func taskLiveUpdate(cx *core.Scope, m *Model) core.Node {
	colors := ui.ColorsOf(cx)
	update := m.TaskLiveUpdate.Get
	return core.View{TestID: "task-live", Style: core.Style{Padding: core.All(12), Gap: 10, CornerRadius: 8, BorderWidth: 1,
		BorderColor: colors.Border(), Background: colors.Raised()}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
			core.View{Style: core.Style{FlexGrow: 1}, Children: []core.Node{
				core.Text{Content: "Latest Update", Style: core.Style{FontWeight: core.FontWeightBold}},
			}},
			statusBadge(func() string { return update().GetStatus() }),
			ui.Badge{TextFunc: func() string {
				if update().GetDurable() {
					return "Saved"
				}
				return "Live"
			}, VariantFunc: func() ui.BadgeVariant {
				if update().GetDurable() {
					return ui.BadgeSuccess
				}
				return ui.BadgeAccent
			}},
		}},
		ui.Progress{Value: func() float32 { return progressValue(update().GetProgress()) }, Label: "Live progress"},
		core.Dynamic(func(cx *core.Scope) core.Node {
			u := update()
			return kvWrap(cx, kv{"Progress", progressLabel(u.GetProgress())}, kv{"Updated", taskDateLabel(u.GetCreatedAt())},
				kv{"Message", u.GetMessage()}, kv{"Details", taskDetailsSummary(u.GetDetailsJson())})
		}),
	}}
}

// networkView inspects the local or another instance's network and sets or
// clears this device's exit route.
func networkView(cx *core.Scope, m *Model) core.Node {
	inspect := core.NewSignal(cx, "")
	routeInstance := core.NewSignal(cx, "")
	dns := core.NewSignal(cx, "")
	cidrs := core.NewSignal(cx, "")
	state := func() *pbApic.NetworkState { return m.NetworkState.Get() }
	reload := func(ctx context.Context, api pbApic.ProtosClientApiClient, target string, supported, enabled bool) error {
		return m.refreshNetworkFor(target, supported, enabled)(ctx, api)
	}

	return core.Show{When: func() bool { return m.SupportsNetwork() && !m.NetworkEnabled() }, Then: func(cx *core.Scope) core.Node {
		return page(
			heading("Network"),
			core.Dynamic(func(cx *core.Scope) core.Node {
				runtime := m.networkRuntime()
				return kvWrap(cx, kv{"Status", runtime.GetState()}, kv{"Message", runtime.GetMessage()})
			}),
		)
	}, Else: func(cx *core.Scope) core.Node {
		return page(
			wrap(
				field(cx, "Target instance", inspect, 240),
				button("Load", ui.ButtonPrimary, m.IsBusy, func() {
					target, supported, enabled := nonEmpty(inspect.Get()), m.SupportsNetwork(), m.NetworkEnabled()
					m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
						return reload(ctx, api, target, supported, enabled)
					})
				}),
			),
			sectionGap(),
			heading("Summary"),
			core.Dynamic(func(cx *core.Scope) core.Node {
				s := state()
				status := ""
				if s != nil {
					status = "down"
					if s.GetUp() {
						status = "up"
					}
				}
				return kvWrap(cx, kv{"Module", s.GetModule()}, kv{"Status", status}, kv{"Interface", s.GetInterfaceName()},
					kv{"Messages", strings.Join(s.GetMessages(), ", ")})
			}),
			sectionGap(),
			heading("Exit Routes"),
			rows[*pbApic.ExitRoute]{Rows: m.ExitRoutes.Get, Empty: "No exit routes", TestID: "exit-routes",
				ID: func(r *pbApic.ExitRoute) string { return orText(r.GetId(), r.GetDeviceId()+":"+r.GetInstanceId()) },
				Columns: []column[*pbApic.ExitRoute]{
					col("Device", (*pbApic.ExitRoute).GetDeviceId),
					col("Instance", (*pbApic.ExitRoute).GetInstanceId),
					col("Name", (*pbApic.ExitRoute).GetInstanceName),
					col("Public IP", (*pbApic.ExitRoute).GetPublicIp),
					col("Location", (*pbApic.ExitRoute).GetLocation),
					colFlex("CIDRs", 2, func(r *pbApic.ExitRoute) string { return strings.Join(r.GetCidrs(), ", ") }),
					col("DNS", func(r *pbApic.ExitRoute) string { return orText(r.GetDnsServer(), "default") }),
					col("Status", (*pbApic.ExitRoute).GetStatus),
				}},
			space(12),
			wrap(
				field(cx, "Instance", routeInstance, 180),
				field(cx, "DNS server", dns, 150),
				field(cx, "CIDRs", cidrs, 280, multiline(2)),
				button("Set", ui.ButtonPrimary, func() bool { return nonEmpty(routeInstance.Get()) == "" || m.IsBusy() }, func() {
					req := &pbApic.SetExitRouteRequest{Instance: routeInstance.Get(), DnsServer: nonEmpty(dns.Get()), Cidrs: routeCIDRs(cidrs.Get())}
					target, supported, enabled := nonEmpty(inspect.Get()), m.SupportsNetwork(), m.NetworkEnabled()
					m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
						resp, err := api.SetExitRoute(ctx, req)
						if err != nil {
							return err
						}
						out := routeOutput(resp.GetRoute())
						m.post(func() { m.OutputText.Set(out) })
						return reload(ctx, api, target, supported, enabled)
					})
				}),
				button("Clear", ui.ButtonOutline, m.IsBusy, func() {
					target, supported, enabled := nonEmpty(inspect.Get()), m.SupportsNetwork(), m.NetworkEnabled()
					m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
						if _, err := api.ClearExitRoute(ctx, &pbApic.ClearExitRouteRequest{}); err != nil {
							return err
						}
						m.post(func() { m.OutputText.Set("Exit route disabled") })
						return reload(ctx, api, target, supported, enabled)
					})
				}),
			),
			sectionGap(),
			heading("Observed Routes"),
			rows[*pbApic.NetworkRoute]{Rows: func() []*pbApic.NetworkRoute { return state().GetRoutes() }, Empty: "No observed routes", TestID: "routes",
				ID: func(r *pbApic.NetworkRoute) string {
					return strings.Join([]string{r.GetDestination(), r.GetGateway(), r.GetInterfaceName(), r.GetSource(), r.GetPriority()}, "|")
				},
				Columns: []column[*pbApic.NetworkRoute]{
					col("Destination", func(r *pbApic.NetworkRoute) string { return orText(r.GetDestination(), "default") }),
					col("Gateway", (*pbApic.NetworkRoute).GetGateway),
					col("Interface", (*pbApic.NetworkRoute).GetInterfaceName),
					col("Source", (*pbApic.NetworkRoute).GetSource),
					col("Family", (*pbApic.NetworkRoute).GetFamily),
					col("Kind", (*pbApic.NetworkRoute).GetKind),
					col("Priority", (*pbApic.NetworkRoute).GetPriority),
				}},
			sectionGap(),
			core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 18}, Children: []core.Node{
				core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(320)}, Children: []core.Node{
					heading("Addresses"),
					rows[*pbApic.NetworkAddress]{Rows: func() []*pbApic.NetworkAddress { return state().GetAddresses() }, Empty: "No addresses", TestID: "addresses",
						ID: func(r *pbApic.NetworkAddress) string { return r.GetInterfaceName() + "|" + r.GetCidr() },
						Columns: []column[*pbApic.NetworkAddress]{
							col("Interface", (*pbApic.NetworkAddress).GetInterfaceName),
							col("CIDR", (*pbApic.NetworkAddress).GetCidr),
							col("Scope", (*pbApic.NetworkAddress).GetScope),
						}},
				}},
				core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(320)}, Children: []core.Node{
					heading("DNS"),
					rows[*pbApic.DNSState]{Rows: func() []*pbApic.DNSState { return state().GetDns() }, Empty: "No DNS entries", TestID: "dns",
						ID: func(r *pbApic.DNSState) string {
							return fmt.Sprintf("%s|%s|%s|%d", r.GetScope(), r.GetDomain(), strings.Join(r.GetServers(), ","), r.GetPort())
						},
						Columns: []column[*pbApic.DNSState]{
							col("Scope", (*pbApic.DNSState).GetScope),
							col("Domain", (*pbApic.DNSState).GetDomain),
							colFlex("Servers", 2, func(r *pbApic.DNSState) string { return strings.Join(r.GetServers(), ", ") }),
							col("Port", func(r *pbApic.DNSState) string { return itoa(r.GetPort()) }),
							col("Active", func(r *pbApic.DNSState) string { return yesNo(r.GetActive()) }),
						}},
				}},
			}},
			sectionGap(),
			heading("WireGuard Peers"),
			rows[*pbApic.WireGuardPeer]{Rows: func() []*pbApic.WireGuardPeer { return state().GetWireguardPeers() }, Empty: "No peers", TestID: "wireguard-peers",
				ID: (*pbApic.WireGuardPeer).GetPublicKey,
				Columns: []column[*pbApic.WireGuardPeer]{
					col("Public Key", func(r *pbApic.WireGuardPeer) string { return shortHash(r.GetPublicKey(), 18) }),
					col("Endpoint", (*pbApic.WireGuardPeer).GetEndpoint),
					colFlex("Allowed IPs", 2, func(r *pbApic.WireGuardPeer) string { return strings.Join(r.GetAllowedIps(), ", ") }),
					col("Handshake", (*pbApic.WireGuardPeer).GetLatestHandshake),
					col("RX", func(r *pbApic.WireGuardPeer) string { return itoa(r.GetRxBytes()) }),
					col("TX", func(r *pbApic.WireGuardPeer) string { return itoa(r.GetTxBytes()) }),
				}},
			space(12),
			outputPane(m, 100),
		)
	}}
}

// releasesView loads protosd releases and manages provisioner images.
func releasesView(cx *core.Scope, m *Model) core.Node {
	provisioner := core.NewSignal(cx, "")
	imagePath := core.NewSignal(cx, "")
	imageName := core.NewSignal(cx, "")
	location := core.NewSignal(cx, "local")
	timeout := core.NewSignal(cx, "600")
	retention := core.NewSignal(cx, "30")
	selected := core.NewSignal(cx, "")

	loadImages := func(ctx context.Context, api pbApic.ProtosClientApiClient, name string) error {
		resp, err := api.GetProvisionerImages(ctx, &pbApic.GetProvisionerImagesRequest{Name: name})
		if err != nil {
			return err
		}
		m.post(func() { m.SetProvisionerImages(resp.GetImages()) })
		return nil
	}
	selectedImage := func() *imageEntry {
		for _, entry := range m.ProvImages.Get() {
			if entry.Key == selected.Get() {
				return &entry
			}
		}
		return nil
	}
	retentionDays := func() int {
		days, err := strconv.Atoi(nonEmpty(retention.Get()))
		if err != nil {
			return 0
		}
		return days
	}
	removeImages := func(name string, entries []imageEntry) func(context.Context, pbApic.ProtosClientApiClient) error {
		return func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			for _, entry := range entries {
				if _, err := api.RemoveProvisionerImage(ctx, &pbApic.RemoveProvisionerImageRequest{
					ImageName: orText(entry.Image.GetName(), entry.Image.GetId()), ProvisionerName: name, Location: entry.Image.GetLocation(),
				}); err != nil {
					return err
				}
			}
			return loadImages(ctx, api, name)
		}
	}

	return page(
		headingRow("Available Releases", button("Load", ui.ButtonPrimary, m.IsBusy, func() {
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				resp, err := api.GetProtosdReleases(ctx, &pbApic.GetProtosdReleasesRequest{})
				if err != nil {
					return err
				}
				m.post(func() { m.Releases.Set(resp.GetReleases()) })
				return nil
			})
		})),
		rows[*pbApic.Release]{Rows: m.Releases.Get, Empty: "No releases", ID: (*pbApic.Release).GetVersion, TestID: "releases",
			Columns: []column[*pbApic.Release]{
				col("Version", (*pbApic.Release).GetVersion),
				colFlex("Description", 2, (*pbApic.Release).GetDescription),
				col("Images", func(r *pbApic.Release) string { return itoa(len(r.GetCloudImages())) }),
			}},
		sectionGap(),
		wrap(
			field(cx, "Provisioner", provisioner, 220),
			button("Load Images", ui.ButtonPrimary, func() bool { return nonEmpty(provisioner.Get()) == "" || m.IsBusy() }, func() {
				name := provisioner.Get()
				m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error { return loadImages(ctx, api, name) })
			}),
		),
		space(12),
		rows[imageEntry]{Rows: m.ProvImages.Get, Empty: "No provisioner images", ID: func(r imageEntry) string { return r.Key },
			Selected: selected.Get, OnSelect: selected.Set, TestID: "provisioner-images",
			Columns: []column[imageEntry]{
				col("Name", func(r imageEntry) string { return r.Image.GetName() }),
				col("Logical", func(r imageEntry) string { return r.Image.GetLogicalName() }),
				col("Date", func(r imageEntry) string { return imageDateLabel(r.Image) }),
				col("Age", func(r imageEntry) string { return imageAgeLabel(r.Image) }),
				col("Location", func(r imageEntry) string { return r.Image.GetLocation() }),
				col("ID", func(r imageEntry) string { return r.Image.GetId() }),
			}},
		space(12),
		wrap(
			field(cx, "Image path", imagePath, 240),
			field(cx, "Image name", imageName, 190),
			field(cx, "Location", location, 130),
			field(cx, "Timeout", timeout, 110, func(in *ui.Input) { in.KeyboardType = core.KeyboardNumber }),
			field(cx, "Keep days", retention, 110, func(in *ui.Input) { in.KeyboardType = core.KeyboardNumber }),
			button("Upload", ui.ButtonPrimary, func() bool {
				return nonEmpty(provisioner.Get()) == "" || nonEmpty(imagePath.Get()) == "" || nonEmpty(imageName.Get()) == "" || m.IsBusy()
			}, func() {
				seconds, err := strconv.Atoi(nonEmpty(timeout.Get()))
				if err != nil {
					seconds = 600
				}
				req := &pbApic.UploadProvisionerImageRequest{ImagePath: imagePath.Get(), ImageName: imageName.Get(),
					ProvisionerName: provisioner.Get(), Location: location.Get(), Timeout: int32(seconds)}
				m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
					resp, err := api.UploadProvisionerImage(ctx, req)
					if err != nil {
						return err
					}
					if err := m.refreshTasks(ctx, api); err != nil {
						return err
					}
					if id := resp.GetTaskId(); nonEmpty(id) != "" {
						m.post(func() { m.SelectTask(id) })
					}
					return nil
				})
			}),
			button("Remove", ui.ButtonDanger, func() bool { return selectedImage() == nil || m.IsBusy() }, func() {
				if entry := selectedImage(); entry != nil {
					m.Run(removeImages(provisioner.Get(), []imageEntry{*entry}))
				}
			}),
			button("Remove Old", ui.ButtonDanger, func() bool { return nonEmpty(provisioner.Get()) == "" || retentionDays() <= 0 || m.IsBusy() }, func() {
				days := retentionDays()
				if days <= 0 {
					return
				}
				cutoff := time.Now().AddDate(0, 0, -days).Unix()
				var old []imageEntry
				for _, entry := range m.ProvImages.Get() {
					if entry.Image.GetCanonical() && entry.Image.GetUpdatedAtUnix() > 0 && entry.Image.GetUpdatedAtUnix() < cutoff {
						old = append(old, entry)
					}
				}
				m.Run(removeImages(provisioner.Get(), old))
			}),
		),
	)
}

// dvcView shows the database peers and commits and hosts the SQL shell.
func dvcView(cx *core.Scope, m *Model) core.Node {
	selectedCommit := core.NewSignal(cx, "")
	diffFor := core.NewSignal(cx, "")
	diffMode := core.NewSignal(cx, "cue")
	diff := sig[*pbApic.CommitDiff](cx, nil)
	diffErr := core.NewSignal(cx, "")
	diffLoading := core.NewSignal(cx, false)
	sqlText := core.NewSignal(cx, "SHOW TABLES;")
	sqlResult := sig[*pbApic.ExecuteSqlResponse](cx, nil)
	sqlRunning := core.NewSignal(cx, false)
	sqlOpen := core.NewSignal(cx, false)
	local := func() string { return m.RuntimeState.Get().GetPeerId() }

	selectCommit := func(id string) {
		if selectedCommit.Get() == id && diffFor.Get() == id {
			return
		}
		selectedCommit.Set(id)
		diffFor.Set("")
		diffMode.Set("cue")
		diff.Set(nil)
		diffErr.Set("")
		diffLoading.Set(true)
		api := m.API()
		go func() {
			resp, err := api.GetCommitDiff(m.ctx, &pbApic.GetCommitDiffRequest{CommitHash: id})
			m.post(func() {
				if selectedCommit.Get() != id {
					return
				}
				diffFor.Set(id)
				diffLoading.Set(false)
				if err != nil {
					diff.Set(nil)
					diffErr.Set(apiError(err).Error())
					return
				}
				diff.Set(resp.GetDiff())
				diffErr.Set("")
			})
		}()
	}
	commit := func() *pbApic.Commit {
		for _, c := range m.LocalCommits.Get() {
			if c.GetHash() == selectedCommit.Get() {
				return c
			}
		}
		return nil
	}
	diffText := func() string {
		d := diff.Get()
		if d == nil || diffFor.Get() != selectedCommit.Get() {
			return ""
		}
		if diffMode.Get() == "sql" {
			return orText(d.GetSql(), d.GetMessage())
		}
		return orText(d.GetUnifiedDiff(), d.GetCue(), d.GetMessage())
	}
	runSQL := func() {
		statement := sqlText.Get()
		sqlRunning.Set(true)
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			defer m.post(func() { sqlRunning.Set(false) })
			resp, err := api.ExecuteSql(ctx, &pbApic.ExecuteSqlRequest{Sql: statement, MaxRows: 200})
			if err != nil {
				return err
			}
			m.post(func() { sqlResult.Set(resp) })
			return m.refreshDvc(ctx, api)
		})
	}

	return page(
		heading("Peers"),
		core.Dynamic(func(cx *core.Scope) core.Node {
			state := m.RuntimeState.Get()
			routed := ""
			if state != nil {
				routed = itoa(len(state.GetRoutedPeers()))
			}
			return kvWrap(cx, kv{"Peer ID", state.GetPeerId()}, kv{"Finalized root", shortHash(state.GetCheckpointRootHash(), 12)},
				kv{"Tentative root", shortHash(state.GetTentativeRootHash(), 12)}, kv{"Routed peers", routed},
				kv{"State providers", strings.Join(state.GetStateProviders(), ", ")}, kv{"Materialization", state.GetRuntimeMaterializationPolicy()})
		}),
		space(12),
		rows[*pbApic.RuntimePeerStatus]{Rows: m.RuntimePeers.Get, Empty: "No peers", ID: (*pbApic.RuntimePeerStatus).GetPeerId, TestID: "runtime-peers",
			Columns: []column[*pbApic.RuntimePeerStatus]{
				col("Peer", func(r *pbApic.RuntimePeerStatus) string { return peerLabel(r, local()) }),
				col("Routing", peerRouting),
				colFlex("Roles", 2, func(r *pbApic.RuntimePeerStatus) string { return peerRoles(r, local()) }),
				col("Compatibility", peerCompatibility),
				colFlex("Reason", 2, peerReason),
			}},
		sectionGap(),
		heading("Commits"),
		rows[*pbApic.Commit]{Rows: m.LocalCommits.Get, Empty: "No commits", ID: (*pbApic.Commit).GetHash, Height: 200, TestID: "commits",
			Selected: selectedCommit.Get, OnSelect: selectCommit,
			Columns: []column[*pbApic.Commit]{
				col("Commit", func(r *pbApic.Commit) string { return shortHash(r.GetHash(), 12) }),
				col("State", commitStateLabel),
				col("Committer", (*pbApic.Commit).GetCommitter),
				col("Date", func(r *pbApic.Commit) string { return unixLabel(r.GetDateUnix()) }),
				colFlex("Message", 3, func(r *pbApic.Commit) string { return strings.SplitN(r.GetMessage(), "\n", 2)[0] }),
			}},
		space(12),
		core.Show{When: func() bool { return commit() != nil }, Then: func(cx *core.Scope) core.Node {
			return core.View{Children: []core.Node{
				heading("Commit Details"),
				core.Dynamic(func(cx *core.Scope) core.Node {
					c := commit()
					return kvWrap(cx, kv{"State", commitStateLabel(c)}, kv{"Hash", c.GetHash()}, kv{"Committer", c.GetCommitter()},
						kv{"Date", unixLabel(c.GetDateUnix())}, kv{"Refs", strings.Join(c.GetRefs(), ", ")}, kv{"Parents", commitParentLabel(c)})
				}),
				space(12),
				monoPane(cx, func() string { return orText(commit().GetMessage(), "No commit message") }, 82),
				space(18),
				headingRow("Diff",
					segmented([]kv{{"cue", "CUE"}, {"sql", "SQL"}}, diffMode, nil, nil),
					button("Copy", ui.ButtonOutline, func() bool { return diffText() == "" }, func() { cx.SetClipboard(diffText()) }),
				),
				core.Dynamic(func(cx *core.Scope) core.Node {
					switch {
					case diffLoading.Get():
						return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
							ui.Progress{Indeterminate: func() bool { return true }, Label: "Loading diff"},
							monoPane(cx, func() string { return "Loading diff..." }, 58),
						}}
					case diffErr.Get() != "":
						text := diffErr.Get()
						return monoPane(cx, func() string { return text }, 58)
					case diff.Get() == nil:
						return monoPane(cx, func() string { return "Select a commit to inspect its diff." }, 58)
					}
					d := diff.Get()
					return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
						kvWrap(cx, kv{"Base", shortHash(d.GetBaseHash(), 12)}, kv{"Target", shortHash(d.GetTargetHash(), 12)},
							kv{"Tables", itoa(len(d.GetTables()))}, kv{"Rows", itoa(commitDiffRowCount(d))}, kv{"Status", d.GetMessage()}),
						rows[*pbApic.CommitDiffTable]{Rows: d.GetTables, Empty: orText(d.GetMessage(), "No contract table changes"), Height: 156,
							ID: (*pbApic.CommitDiffTable).GetName, TestID: "diff-tables",
							Columns: []column[*pbApic.CommitDiffTable]{
								colFlex("Table", 2, (*pbApic.CommitDiffTable).GetName),
								col("Rows", func(r *pbApic.CommitDiffTable) string { return itoa(len(r.GetRows())) }),
								colFlex("Operations", 3, commitDiffOperationSummary),
							}},
						monoPane(cx, func() string { return orText(diffText(), "# No diff") }, 180),
					}}
				}),
			}}
		}},
		sectionGap(),
		core.Show{When: sqlOpen.Get, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
				heading("SQL"),
				field(cx, "SQL", sqlText, 0, multiline(4), monospace),
				row(8,
					ui.Button{Text: "Run", Variant: ui.ButtonPrimary, Busy: sqlRunning.Get, TestID: "btn-run-sql",
						Disabled: func() bool { return m.IsBusy() || sqlRunning.Get() }, OnPress: runSQL},
					button("Copy", ui.ButtonOutline, func() bool { return sqlResult.Get() == nil }, func() { cx.SetClipboard(sqlResultTSV(sqlResult.Get())) }),
				),
				core.Dynamic(func(cx *core.Scope) core.Node { return sqlResultPanel(cx, sqlResult.Get()) }),
			}}
		}, Else: func(*core.Scope) core.Node {
			return core.View{Style: core.Style{AlignItems: core.AlignStart}, Children: []core.Node{
				button("Open SQL shell", ui.ButtonOutline, nil, func() { sqlOpen.Set(true) }),
			}}
		}},
	)
}

func sqlResultPanel(cx *core.Scope, result *pbApic.ExecuteSqlResponse) core.Node {
	if result == nil {
		return nil
	}
	colors := ui.ColorsOf(cx)
	var status []string
	if msg := nonEmpty(result.GetMessage()); msg != "" {
		status = append(status, msg)
	} else if len(result.GetColumns()) == 0 {
		status = append(status, fmt.Sprintf("%d rows affected", result.GetRowsAffected()))
	}
	if result.GetTruncated() {
		status = append(status, "truncated")
	}
	statusText := strings.Join(status, " / ")
	if len(result.GetColumns()) == 0 {
		return monoPane(cx, func() string { return orText(statusText, "Done") }, 56)
	}
	columns := make([]column[*pbApic.SqlRow], len(result.GetColumns()))
	for i, name := range result.GetColumns() {
		i := i
		columns[i] = col(name, func(r *pbApic.SqlRow) string { return sqlCellLabel(r, i) })
	}
	return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
		core.Show{When: func() bool { return statusText != "" }, Then: func(*core.Scope) core.Node {
			return core.Text{Content: statusText, Style: core.Style{Color: colors.Muted()}}
		}},
		ui.ScrollView{Horizontal: true, Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(core.Points(max(len(columns), 1) * 180))}, Children: []core.Node{
				rows[*pbApic.SqlRow]{Rows: result.GetRows, Columns: columns, Empty: "No rows", Height: 280, TestID: "sql-result",
					ID: func(r *pbApic.SqlRow) string { return fmt.Sprintf("%p", r) }},
			}},
		}},
	}}
}
