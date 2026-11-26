package main

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// initializationView is the guided setup: create an organisation here, or
// join one nearby as a new device or a new user.
func initializationView(cx *core.Scope, m *Model) core.Node {
	colors := ui.ColorsOf(cx)
	username := core.NewSignal(cx, "")
	name := core.NewSignal(cx, "")
	organisation := core.NewSignal(cx, "home")
	code := core.NewSignal(cx, "")
	mode := core.NewSignal(cx, "create")
	intent := core.NewSignal(cx, joinModeNewDevice)
	selectedNearby := core.NewSignal(cx, "")

	nearbyRows := func() []*pbApic.NearbyOrganisation {
		if mode.Get() != "join" {
			return nil
		}
		var rows []*pbApic.NearbyOrganisation
		for _, org := range m.Nearby.Get() {
			if joinModeMatches(org.GetJoinMode(), intent.Get()) {
				rows = append(rows, org)
			}
		}
		return rows
	}
	selected := func() *pbApic.NearbyOrganisation {
		for _, org := range nearbyRows() {
			if nearbyRowID(org) == selectedNearby.Get() {
				return org
			}
		}
		return nil
	}
	requiresUser := func() bool { return mode.Get() == "create" || intent.Get() == joinModeNewUser }
	ready := func() bool { return m.Running() && !m.IsBusy() }
	canCreate := func() bool {
		return nonEmpty(username.Get()) != "" && nonEmpty(name.Get()) != "" && nonEmpty(organisation.Get()) != "" && ready()
	}
	canJoin := func() bool {
		return (!requiresUser() || (nonEmpty(username.Get()) != "" && nonEmpty(name.Get()) != "")) &&
			nonEmpty(code.Get()) != "" && selected() != nil && ready()
	}
	scan := func() {
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			resp, err := api.ListNearbyOrganisations(ctx, &pbApic.ListNearbyOrganisationsRequest{Channel: "mdns"})
			if err != nil {
				return err
			}
			m.post(func() { m.Nearby.Set(resp.GetOrganisations()) })
			return nil
		})
	}
	create := func() {
		if !canCreate() {
			return
		}
		req := &pbApic.InitRequest{Username: nonEmpty(username.Get()), Name: nonEmpty(name.Get()), Organisation: nonEmpty(organisation.Get())}
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.Init(ctx, req); err != nil {
				return err
			}
			m.post(m.LeaveInitialization)
			return nil
		})
	}
	join := func() {
		org := selected()
		if org == nil || !canJoin() {
			return
		}
		newUser := intent.Get() == joinModeNewUser
		req := &pbApic.JoinOrganisationRequest{OrganisationId: org.GetOrganisationId(), PeerId: org.GetPeerId(), InviteId: org.GetInviteId(),
			Channel: orText(org.GetChannel(), "mdns"), VerificationCode: nonEmpty(code.Get()), JoinMode: intent.Get()}
		if newUser {
			req.Username, req.Name = nonEmpty(username.Get()), nonEmpty(name.Get())
		}
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.JoinOrganisation(ctx, req); err != nil {
				return err
			}
			m.post(m.LeaveInitialization)
			return nil
		})
	}
	usernameLabel := func() string {
		if mode.Get() != "join" {
			return "Username"
		}
		if intent.Get() == joinModeNewUser {
			return "New username"
		}
		return "Existing username"
	}

	return ui.ScrollView{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{AlignItems: core.AlignCenter, Padding: core.Edges{Top: 42, Left: 24, Right: 24, Bottom: 24}}, Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(520), Gap: 12}, Children: []core.Node{
				core.Text{Content: "Set up Protos", Style: ui.TypeHeading},
				core.Text{Content: "Create an organisation here or join one nearby.", Style: core.Style{Color: colors.Muted()}},
				space(6),
				segmented([]kv{{"create", "Create"}, {"join", "Join"}}, mode, m.IsBusy, func(v string) {
					selectedNearby.Set("")
					if v == "join" {
						scan()
					}
				}),
				space(6),
				core.Show{When: requiresUser, Then: func(cx *core.Scope) core.Node {
					return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
						core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
							core.Text{ContentFunc: usernameLabel, Style: ui.TypeCaption.Merge(core.Style{Color: colors.Muted()})},
							ui.Input{Value: username.Get, OnChange: username.Set, PlaceholderFunc: usernameLabel, TestID: "init-username"},
						}},
						field(cx, "Name", name, 0, onSubmit(func() {
							if mode.Get() == "join" {
								join()
							}
						})),
					}}
				}},
				core.Show{When: func() bool { return mode.Get() == "create" }, Then: func(cx *core.Scope) core.Node {
					return core.View{Style: core.Style{Gap: 18}, Children: []core.Node{
						field(cx, "Organisation", organisation, 0, onSubmit(create)),
						core.View{Style: core.Style{AlignItems: core.AlignStart}, Children: []core.Node{
							button("Create", ui.ButtonPrimary, func() bool { return !canCreate() }, create),
						}},
					}}
				}, Else: func(cx *core.Scope) core.Node {
					return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
						segmented([]kv{{joinModeNewDevice, "New device"}, {joinModeNewUser, "New user"}}, intent, nil, func(string) { selectedNearby.Set("") }),
						rows[*pbApic.NearbyOrganisation]{Rows: nearbyRows, Empty: "No matching invites", Height: 170, TestID: "nearby",
							ID: nearbyRowID, Selected: selectedNearby.Get, OnSelect: selectedNearby.Set,
							Columns: []column[*pbApic.NearbyOrganisation]{
								col("Organisation", (*pbApic.NearbyOrganisation).GetOrganisationName),
								col("Device", (*pbApic.NearbyOrganisation).GetDeviceName),
								col("Type", func(r *pbApic.NearbyOrganisation) string { return joinModeLabel(r.GetJoinMode()) }),
								col("Channel", func(r *pbApic.NearbyOrganisation) string { return orText(r.GetChannel(), "mdns") }),
								colFlex("Peer", 2, (*pbApic.NearbyOrganisation).GetPeerId),
							}},
						field(cx, "Invite code", code, 0, onSubmit(join), func(in *ui.Input) { in.KeyboardType = core.KeyboardNumber }),
						row(8,
							button("Scan", ui.ButtonOutline, func() bool { return !ready() }, scan),
							button("Join", ui.ButtonPrimary, func() bool { return !canJoin() }, join),
						),
					}}
				}},
				core.View{Style: core.Style{AlignItems: core.AlignStart}, Children: []core.Node{
					button("Check again", ui.ButtonGhost, func() bool { return !ready() }, func() { m.Run(m.CheckInitialization) }),
				}},
			}},
		}},
	}}
}

// overviewView shows the user, invites, devices and the local SSH key.
func overviewView(cx *core.Scope, m *Model) core.Node {
	invite := func(joinMode string) func(context.Context, pbApic.ProtosClientApiClient) error {
		orgID := m.UserInfo.Get().GetOrganisationId()
		return func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			resp, err := api.StartDeviceInvite(ctx, &pbApic.StartDeviceInviteRequest{OrganisationId: orgID, Channel: "mdns", JoinMode: joinMode})
			if err != nil {
				return err
			}
			m.post(func() { m.DeviceInvite.Set(resp) })
			return nil
		}
	}
	hasOrg := func() bool { return nonEmpty(m.UserInfo.Get().GetOrganisationId()) != "" }
	inviteText := func(joinMode string) core.Node {
		return core.Dynamic(func(*core.Scope) core.Node {
			current := m.DeviceInvite.Get()
			if current == nil || inviteMode(current) != joinMode {
				return nil
			}
			return core.Text{Content: inviteActiveText(current), TestID: "invite-" + joinMode, Style: core.Style{FontWeight: core.FontWeightSemibold}}
		})
	}
	return page(
		heading("User"),
		core.Dynamic(func(cx *core.Scope) core.Node {
			user := m.UserInfo.Get()
			role := ""
			if user != nil {
				role = "User"
				if user.GetIsAdmin() {
					role = "Admin"
				}
			}
			return kvWrap(cx, kv{"Username", user.GetUsername()}, kv{"Name", user.GetName()}, kv{"Organisation", user.GetOrganisationName()},
				kv{"Organisation ID", user.GetOrganisationId()}, kv{"Role", role})
		}),
		space(12),
		row(12,
			button("Invite user", ui.ButtonOutline, func() bool { return !hasOrg() || m.IsBusy() }, func() { m.Run(invite(joinModeNewUser)) }),
			inviteText(joinModeNewUser),
		),
		sectionGap(),
		heading("Devices"),
		row(12,
			button("Invite device", ui.ButtonOutline, func() bool { return !hasOrg() || m.IsBusy() }, func() { m.Run(invite(joinModeNewDevice)) }),
			inviteText(joinModeNewDevice),
		),
		space(12),
		rows[*pbApic.UserDevice]{Rows: m.Devices.Get, Empty: "No devices", ID: (*pbApic.UserDevice).GetId, TestID: "devices",
			Columns: []column[*pbApic.UserDevice]{
				col("Name", (*pbApic.UserDevice).GetName),
				col("ID", (*pbApic.UserDevice).GetId),
				colFlex("WireGuard", 2, (*pbApic.UserDevice).GetPublicKeyWireguard),
			}},
		sectionGap(),
		heading("Local SSH Key"),
		monoPane(cx, func() string { return m.SSHKey.Get().GetPublic() }, 90),
	)
}

// statusView shows the embedded core, network support, endpoints and the
// Host Agent controls.
func statusView(cx *core.Scope, m *Model) core.Node {
	hostAgent := func() *pbApic.HostAgentConnectionStatus {
		if !m.SupportsHostAgent() {
			return nil
		}
		return m.SystemStatus.Get().GetHostAgent()
	}
	return page(
		heading("Embedded Core"),
		core.Dynamic(func(cx *core.Scope) core.Node {
			status := m.SystemStatus.Get()
			port := ""
			if status.GetP2PPort() != 0 {
				port = itoa(status.GetP2PPort())
			}
			return kvWrap(cx, kv{"Status", capitalize(status.GetCoreStatus())}, kv{"Work dir", status.GetWorkDir()},
				kv{"Capabilities", status.GetCapabilities()}, kv{"P2P port", port})
		}),
		sectionGap(),
		heading("Network"),
		core.Dynamic(func(cx *core.Scope) core.Node {
			network := m.networkRuntime()
			support := ""
			if network.GetSupported() {
				support = "Available"
			}
			return kvWrap(cx, kv{"Support", support}, kv{"Status", network.GetState()}, kv{"Message", network.GetMessage()})
		}),
		sectionGap(),
		heading("Endpoints"),
		rows[*pbApic.CoreEndpoint]{Rows: func() []*pbApic.CoreEndpoint { return m.SystemStatus.Get().GetEndpoints() }, Empty: "No endpoints", Height: 260,
			ID: func(r *pbApic.CoreEndpoint) string { return r.GetKind() + "|" + r.GetAddress() }, TestID: "endpoints",
			Columns: []column[*pbApic.CoreEndpoint]{
				col("Type", func(r *pbApic.CoreEndpoint) string { return endpointKind(r.GetKind()) }),
				colFlex("Address", 3, (*pbApic.CoreEndpoint).GetAddress),
				col("Active", func(r *pbApic.CoreEndpoint) string { return yesNo(r.GetActive()) }),
				colFlex("Message", 2, (*pbApic.CoreEndpoint).GetMessage),
			}},
		core.Show{When: m.SupportsHostAgent, Then: func(cx *core.Scope) core.Node {
			return core.View{Children: []core.Node{
				sectionGap(),
				heading("Host Agent"),
				core.Dynamic(func(cx *core.Scope) core.Node {
					agent := hostAgent()
					connectivity := ""
					if agent != nil {
						connectivity = "Disconnected"
						if agent.GetConnected() {
							connectivity = "Connected"
						}
					}
					return kvWrap(cx, kv{"Connectivity", connectivity}, kv{"Socket", agent.GetSocket()}, kv{"Message", agent.GetMessage()})
				}),
				space(12),
				row(8,
					button("Start Host Agent", ui.ButtonPrimary, func() bool { return hostAgent() == nil || hostAgent().GetConnected() || m.IsBusy() }, func() {
						m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
							if _, err := api.StartHostAgent(ctx, &pbApic.StartHostAgentRequest{}); err != nil {
								return err
							}
							return m.refreshStatus(ctx, api)
						})
					}),
					button("Stop Host Agent", ui.ButtonOutline, func() bool { return !hostAgent().GetConnected() || m.IsBusy() }, func() {
						m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
							if _, err := api.StopHostAgent(ctx, &pbApic.StopHostAgentRequest{}); err != nil {
								return err
							}
							if err := m.refreshStatus(ctx, api); err != nil {
								return err
							}
							m.post(func() { m.NetworkState.Set(nil) })
							return nil
						})
					}),
					button("Refresh", ui.ButtonOutline, m.IsBusy, func() { m.Run(m.refreshStatus) }),
				),
			}}
		}},
	)
}
