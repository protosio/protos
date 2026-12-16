package main

import (
	"context"
	"sort"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// machinesView unifies Machines, Cloud Accounts (Providers), and Mesh & Exit
// under a single Compute & State destination.
func machinesView(cx *core.Scope, m *Model) core.Node {
	return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 14, Left: 20, Right: 20, Bottom: 8}}, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				tabs := []kv{{"machines", "Machines"}, {"providers", "Cloud Accounts"}}
				if m.SupportsNetwork() {
					tabs = append(tabs, kv{"mesh", "Mesh & Exit"})
				}
				var right []core.Node
				switch m.MachinesTab.Get() {
				case "providers":
					right = append(right, button(m, "Add provider", ui.ButtonPrimary, nil, func() { m.ProviderOpen.Set(true) }))
				case "machines":
					right = append(right, button(m, "Add machine", ui.ButtonPrimary, nil, func() { m.DeployOpen.Set(true) }))
				}
				return toolbarRow([]core.Node{
					segmented(tabs, m.MachinesTab, nil, func(v string) {
						switch v {
						case "providers":
							m.Run(m.refreshProvisioners)
						case "mesh":
							if m.SupportsNetwork() {
								m.Run(m.refreshNetworkFor("", true, m.NetworkEnabled()))
							}
						default:
							m.Run(m.refreshInstances)
						}
					}),
				}, right...)
			}),
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch m.MachinesTab.Get() {
			case "providers":
				return provisionersView(cx, m)
			case "mesh":
				if m.SupportsNetwork() {
					return networkView(cx, m)
				}
			}
			return machinesGridView(cx, m)
		}),
		deploySheet(m),
		providerSheet(m),
	}}
}

func machinesGridView(cx *core.Scope, m *Model) core.Node {
	detailOf := sig[*pbApic.CloudInstance](cx, nil)
	loadingFor := core.NewSignal(cx, "")

	loadDetail := func(ctx context.Context, api pbApic.ProtosClientApiClient, id string) error {
		resp, err := api.GetInstance(ctx, &pbApic.GetInstanceRequest{Name: id})
		m.post(func() {
			if m.SelectedMachine.Get() != id {
				return
			}
			loadingFor.Set("")
			if err == nil {
				detailOf.Set(resp.GetInstance())
			}
		})
		return err
	}
	open := func(id string) {
		if id == "" {
			return
		}
		detailOf.Set(nil)
		loadingFor.Set(id)
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error { return loadDetail(ctx, api, id) })
	}
	// The palette and the deploy sheet select machines through the model.
	cx.Effect(func() {
		id := m.SelectedMachine.Get()
		core.Untracked(cx, func() struct{} {
			if d := detailOf.Get(); d == nil || d.GetName() != id {
				open(id)
			}
			return struct{}{}
		})
	})
	lifecycle := func(do func(context.Context, pbApic.ProtosClientApiClient, string) (string, error), removed bool) func() {
		return func() {
			target := m.SelectedMachine.Get()
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				taskID, err := do(ctx, api, target)
				if err != nil {
					return err
				}
				if nonEmpty(taskID) != "" {
					m.post(func() { m.SelectTask(taskID) })
				}
				if err := m.refreshInstances(ctx, api); err != nil {
					return err
				}
				if removed {
					m.post(func() {
						m.SelectedMachine.Set("")
						detailOf.Set(nil)
					})
					return nil
				}
				return loadDetail(ctx, api, target)
			})
		}
	}
	appsOn := func(machine string) []string {
		var names []string
		for _, app := range m.Apps.Get() {
			if app.GetInstanceName() == machine {
				names = append(names, app.GetName())
			}
		}
		return names
	}

	grid := core.Dynamic(func(cx *core.Scope) core.Node {
		instances := m.Instances.Get()
		if len(instances) == 0 {
			return emptyState(cx, lucide.Server, "No machines yet", "Add a machine at a cloud provider or on this Mac. Apps run on machines, and machines keep each other in sync.",
				button(m, "Add machine", ui.ButtonPrimary, nil, func() { m.DeployOpen.Set(true) }))
		}
		cards := make([]core.Node, 0, len(instances))
		for _, inst := range instances {
			inst := inst
			name := inst.GetName()
			state := orText(inst.GetProviderStatus(), inst.GetStatus())
			cards = append(cards, card{TestID: "machine-" + name, Label: name,
				Selected: func() bool { return m.SelectedMachine.Get() == name },
				OnPress:  func() { m.SelectedMachine.Set(name) },
				Style:    core.Style{Width: core.Pt(300)},
				Children: []core.Node{
					core.View{Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter}, Children: []core.Node{
						machineGlyph(cx, m, inst),
						core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
							strong(func() string { return name }),
							caption(cx, func() string { return machinePlace(inst) }),
						}},
						statusBadgeOf(func() string { return state }),
					}},
					core.View{Style: core.Style{Direction: core.Row, Gap: 14, Wrap: core.Wrap}, Children: []core.Node{
						dotLabel(cx, func() tone { return toneOf(inst.GetAdminApiReachability()) }, func() string { return "Admin API" }),
						dotLabel(cx, func() tone { return toneOf(instanceReplicationText(inst)) }, func() string { return humanize(instanceReplicationText(inst)) }),
					}},
					hairline(cx),
					caption(cx, func() string {
						if apps := appsOn(name); len(apps) > 0 {
							return strings.Join(apps, " · ")
						}
						return "No apps"
					}),
				}})
		}
		return core.View{TestID: "machine-grid", Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 12}, Children: cards}
	})

	inspector := core.Dynamic(func(cx *core.Scope) core.Node {
		id := m.SelectedMachine.Get()
		switch {
		case id == "":
			return emptyState(cx, lucide.MousePointerClick, "Select a machine", "Its health, placement, addresses and peers show here.")
		case loadingFor.Get() == id:
			return core.View{Style: core.Style{Height: core.Pt(200), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
				Children: []core.Node{ui.Spinner{Size: 20, Label: "Loading machine"}}}
		}
		inst := detailOf.Get()
		if inst == nil {
			return emptyState(cx, lucide.TriangleAlert, "Couldn't load "+id, "Refresh to try again.")
		}
		return machineInspector(cx, m, inst, lifecycle)
	})

	return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.Show{When: func() bool { return len(m.Instances.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{Padding: core.Edges{Left: 20, Right: 20, Bottom: 6}}, Children: []core.Node{
				caption(cx, func() string { return machineSummary(m.Instances.Get()) }),
			}}
		}},
		split(cx, scrollBody(0, core.View{TestID: "instances", Children: []core.Node{grid}}), inspector, 380),
	}}
}

func machineSummary(instances []*pbApic.CloudInstance) string {
	if len(instances) == 0 {
		return ""
	}
	healthy := 0
	for _, inst := range instances {
		if toneOf(inst.GetAdminApiReachability()) == toneOK {
			healthy++
		}
	}
	return itoa(len(instances)) + " machines · " + itoa(healthy) + " reachable"
}

func machinePlace(inst *pbApic.CloudInstance) string {
	return joinNonEmpty(" · ", orText(inst.GetCloudName(), inst.GetCloudType()), inst.GetLocation(), inst.GetArchitecture())
}

func joinNonEmpty(sep string, parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p = nonEmpty(p); p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, sep)
}

// machineGlyph is a progress ring while the machine changes state, else a
// server or laptop tile.
func machineGlyph(cx *core.Scope, m *Model, inst *pbApic.CloudInstance) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		// A running task about this machine shows its real progress.
		if t := machineTask(m.Tasks.Get(), inst); t != nil {
			return ui.ProgressRing{Size: 34, LineWidth: 3.5, Value: func() float32 { return progressValue(t.GetProgress()) }, Label: taskTitle(t)}
		}
		if toneOf(orText(inst.GetProviderStatus(), inst.GetStatus())) == toneBusy {
			return ui.ProgressRing{Size: 34, Indeterminate: func() bool { return true }, Label: "Changing state"}
		}
		icon := lucide.Server
		if strings.Contains(strings.ToLower(inst.GetCloudType()), "local") {
			icon = lucide.Laptop
		}
		return iconTile(cx, icon, 34)
	})
}

// machineTask is the running task whose subject is inst, if any.
func machineTask(tasks []*pbApic.Task, inst *pbApic.CloudInstance) *pbApic.Task {
	for _, t := range tasks {
		if toneOf(t.GetStatus()) != toneBusy {
			continue
		}
		if id := t.GetSubjectId(); id != "" && (id == inst.GetName() || id == inst.GetVmId() || id == inst.GetPeerId()) {
			return t
		}
	}
	return nil
}

func machineInspector(cx *core.Scope, m *Model, inst *pbApic.CloudInstance,
	lifecycle func(func(context.Context, pbApic.ProtosClientApiClient, string) (string, error), bool) func()) core.Node {
	name := inst.GetName()
	state := orText(inst.GetProviderStatus(), inst.GetStatus())
	peers := make([]kv, 0, len(inst.GetPeers()))
	for peer, status := range inst.GetPeers() {
		peers = append(peers, kv{peer, status})
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].Label < peers[j].Label })
	peerRows := make([]core.Node, 0, len(peers))
	for _, p := range peers {
		p := p
		peerRows = append(peerRows, core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
			dot(cx, func() tone { return toneOf(p.Value) }),
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
				core.Text{Content: shortPeerID(p.Label), Style: monoStyle()},
			}},
			caption(cx, func() string { return p.Value }),
		}})
	}
	holdRemove := ui.HoldToConfirm{Text: "Hold to delete the VM at " + orText(inst.GetCloudName(), "its provider"), ConfirmedText: "Deleting…",
		Variant: ui.HoldDanger, Icon: lucide.Trash, TestID: "hold-remove",
		Disabled: func() bool { return m.Pending("btn-remove") },
		OnConfirm: func() {
			m.Press(action{Key: "btn-remove", Label: "Remove"}, lifecycle(func(ctx context.Context, api pbApic.ProtosClientApiClient, n string) (string, error) {
				resp, err := api.RemoveInstance(ctx, &pbApic.RemoveInstanceRequest{Name: n, LocalOnly: false})
				return resp.GetTaskId(), err
			}, true))
		}}

	nodes := []core.Node{
		core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter}, Children: []core.Node{
			machineGlyph(cx, m, inst),
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 3}, Children: []core.Node{
				title(func() string { return name }),
				caption(cx, func() string { return machinePlace(inst) }),
			}},
			statusBadgeOf(func() string { return state }),
		}},
		core.View{Style: core.Style{Direction: core.Row, Gap: 8}, Children: []core.Node{
			button(m, "Start", ui.ButtonOutline, nil, lifecycle(func(ctx context.Context, api pbApic.ProtosClientApiClient, n string) (string, error) {
				resp, err := api.StartInstance(ctx, &pbApic.StartInstanceRequest{Name: n})
				return resp.GetTaskId(), err
			}, false)),
			button(m, "Stop", ui.ButtonOutline, nil, lifecycle(func(ctx context.Context, api pbApic.ProtosClientApiClient, n string) (string, error) {
				resp, err := api.StopInstance(ctx, &pbApic.StopInstanceRequest{Name: n})
				return resp.GetTaskId(), err
			}, false)),
		}},
		group(cx, "Health", details(cx,
			detail{Label: "Admin API", Value: inst.GetAdminApiReachability()},
			detail{Label: "Last seen", Value: inst.GetAdminLastSeen()},
			detail{Label: "Last error", Value: inst.GetAdminLastError()},
			detail{Label: "Replication", Value: instanceReplicationText(inst)},
			detail{Label: "Status", Value: inst.GetStatus()},
		)),
		group(cx, "Placement", details(cx,
			detail{Label: "Provider", Value: inst.GetCloudName()},
			detail{Label: "Type", Value: inst.GetCloudType()},
			detail{Label: "Location", Value: inst.GetLocation()},
			detail{Label: "Architecture", Value: inst.GetArchitecture()},
			detail{Label: "Protos", Value: inst.GetProtosVersion()},
		)),
		group(cx, "Network", details(cx,
			detail{Label: "Public IP", Value: inst.GetPublicIp(), Mono: true, Copy: true},
			detail{Label: "Internal IP", Value: inst.GetInternalIp(), Mono: true, Copy: true},
		)),
		group(cx, "Identity", details(cx,
			detail{Label: "Peer ID", Value: inst.GetPeerId(), Mono: true, Copy: true},
			detail{Label: "VM ID", Value: inst.GetVmId(), Mono: true, Copy: true},
			detail{Label: "WireGuard", Value: inst.GetPublicKeyWireguard(), Mono: true, Copy: true},
			detail{Label: "Public key", Value: inst.GetPublicKey(), Mono: true, Copy: true},
		)),
	}
	if len(peerRows) > 0 {
		nodes = append(nodes, group(cx, "Peers", core.View{TestID: "instance-peers", Style: core.Style{Gap: 6}, Children: peerRows}))
	}
	var stopping []string
	for _, app := range m.Apps.Get() {
		if app.GetInstanceName() == name {
			stopping = append(stopping, app.GetName())
		}
	}
	consequence := "This deletes the VM and its disk. No apps run on it."
	if len(stopping) > 0 {
		consequence = "This deletes the VM and its disk. " + strings.Join(stopping, ", ") + " stop with it."
	}
	nodes = append(nodes, hairline(cx), para(cx, consequence, false), holdRemove)
	return core.View{TestID: "machine-inspector", Style: core.Style{Gap: 18}, Children: nodes}
}

// deploySheet adds a machine in steps: provider, place and size, version,
// review. It reads its choices from the core's deploy options.
func deploySheet(m *Model) core.Node {
	return core.Show{When: m.DeployOpen.Get, Then: func(cx *core.Scope) core.Node {
		colors := ui.ColorsOf(cx)
		step := core.NewSignal(cx, 0)
		name := core.NewSignal(cx, "")
		provisioner := core.NewSignal(cx, "")
		location := core.NewSignal(cx, "")
		machine := core.NewSignal(cx, "")
		version := core.NewSignal(cx, "")
		image := core.NewSignal(cx, "")
		fields := func() map[string]*pbApic.InstanceDeployField { return deployFieldsByName(m.DeployOptions.Get()) }
		applyDefaults := func(options *pbApic.GetInstanceDeployOptionsResponse) {
			f := deployFieldsByName(options)
			location.Set(preferredFieldValue(f["cloud_location"], location.Get()))
			machine.Set(preferredFieldValue(f["machine_type"], machine.Get()))
			version.Set(preferredFieldValue(f["protos_version"], version.Get()))
			image.Set(preferredFieldValue(f["dev_img"], image.Get()))
		}
		m.Run(m.refreshDeployOptions("", "", nil))
		chooseProvisioner := func(value string) {
			provisioner.Set(value)
			location.Set("")
			machine.Set("")
			version.Set("")
			image.Set("")
			step.Set(1)
			m.Run(m.refreshDeployOptions(value, "", applyDefaults))
		}
		setLocation := func(value string) {
			location.Set(value)
			machine.Set("")
			image.Set("")
			m.Run(m.refreshDeployOptions(provisioner.Get(), value, applyDefaults))
		}
		placeReady := func() bool {
			f := fields()
			return nonEmpty(name.Get()) != "" && location.Get() != "" && machine.Get() != "" && hasOptions(f["cloud_location"]) && hasOptions(f["machine_type"])
		}
		versionReady := func() bool {
			f := fields()
			return (!f["protos_version"].GetVisible() || (version.Get() != "" && hasOptions(f["protos_version"]))) &&
				(!f["dev_img"].GetVisible() || (image.Get() != "" && hasOptions(f["dev_img"])))
		}
		closeSheet := func() { m.DeployOpen.Set(false) }
		deploy := func() {
			instanceName := nonEmpty(name.Get())
			req := &pbApic.DeployInstanceRequest{Name: instanceName, CloudName: provisioner.Get(), CloudLocation: location.Get(),
				MachineType: machine.Get(), DevImg: image.Get()}
			if image.Get() == "" {
				req.ProtosVersion = version.Get()
			}
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				resp, err := api.DeployInstance(ctx, req)
				if err != nil {
					return err
				}
				if err := m.refreshInstances(ctx, api); err != nil {
					return err
				}
				m.post(func() {
					m.DeployOpen.Set(false)
					m.SelectedMachine.Set(instanceName)
					m.followTask(resp.GetTaskId(), "Deploying "+instanceName)
				})
				return nil
			})
		}
		choiceCards := func(key string, value func() string, choose func(string), width core.Points) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				f := fields()[key]
				if !hasOptions(f) {
					return caption(cx, func() string { return orText(f.GetHelper(), "No options available") })
				}
				nodes := make([]core.Node, 0, len(f.GetOptions()))
				for _, option := range f.GetOptions() {
					option := option
					nodes = append(nodes, card{TestID: key + "-" + option.GetValue(), Label: option.GetLabel(),
						Selected: func() bool { return value() == option.GetValue() },
						OnPress:  func() { choose(option.GetValue()) },
						Style:    core.Style{Width: core.Pt(width), Padding: core.Symmetric(10, 12), Gap: 2},
						Children: []core.Node{
							strong(func() string { return fallbackText(option.GetLabel()) }),
							caption(cx, func() string { return orText(option.GetDescription(), option.GetValue()) }),
						}})
				}
				return core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 8}, Children: nodes}
			})
		}
		body := core.Dynamic(func(cx *core.Scope) core.Node {
			switch step.Get() {
			case 0:
				return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
					core.Text{Content: "Choose a provider", Style: core.Style{FontWeight: core.FontWeightSemibold}},
					choiceCards("cloud_name", provisioner.Get, chooseProvisioner, 200),
					core.Show{When: func() bool { return !hasOptions(fields()["cloud_name"]) }, Then: func(cx *core.Scope) core.Node {
						return button(m, "Add a provider", ui.ButtonOutline, nil, func() {
							m.DeployOpen.Set(false)
							m.MachinesTab.Set("providers")
							m.Select(SectionMachines)
							m.ProviderOpen.Set(true)
						})
					}},
				}}
			case 1:
				return core.View{Style: core.Style{Gap: 14}, Children: []core.Node{
					field(cx, "Name", name, 0),
					core.View{Style: core.Style{Gap: 6}, Children: []core.Node{label(cx, "Location"), choiceCards("cloud_location", location.Get, setLocation, 150)}},
					core.View{Style: core.Style{Gap: 6}, Children: []core.Node{label(cx, "Size"), choiceCards("machine_type", machine.Get, machine.Set, 150)}},
				}}
			case 2:
				return core.View{Style: core.Style{Gap: 14}, Children: []core.Node{
					core.Show{When: func() bool { return fields()["protos_version"].GetVisible() }, Then: func(cx *core.Scope) core.Node {
						return optionField(cx, 320, func() *pbApic.InstanceDeployField { return fields()["protos_version"] }, version.Get, version.Set)
					}},
					core.Show{When: func() bool { return fields()["dev_img"].GetVisible() }, Then: func(cx *core.Scope) core.Node {
						return optionField(cx, 320, func() *pbApic.InstanceDeployField { return fields()["dev_img"] }, image.Get, image.Set)
					}},
					core.Show{When: func() bool { return !fields()["protos_version"].GetVisible() && !fields()["dev_img"].GetVisible() }, Then: func(cx *core.Scope) core.Node {
						return caption(cx, func() string { return "This provider has no version to choose." })
					}},
				}}
			}
			f := fields()
			versionLabel := selectedOption(f["protos_version"], version.Get()).GetLabel()
			if image.Get() != "" {
				versionLabel = selectedOption(f["dev_img"], image.Get()).GetLabel()
			}
			return details(cx,
				detail{Label: "Name", Value: name.Get()},
				detail{Label: "Provider", Value: orText(selectedOption(f["cloud_name"], provisioner.Get()).GetLabel(), provisioner.Get())},
				detail{Label: "Location", Value: selectedOption(f["cloud_location"], location.Get()).GetLabel()},
				detail{Label: "Size", Value: optionDisplay(selectedOption(f["machine_type"], machine.Get()))},
				detail{Label: "Version", Value: versionLabel},
			)
		})
		nextReady := func() bool {
			switch step.Get() {
			case 0:
				return provisioner.Get() != ""
			case 1:
				return placeReady()
			case 2:
				return versionReady()
			}
			return true
		}
		return ui.Dialog{Open: m.DeployOpen.Get, OnOpenChange: func(open bool, _ base.Reason) { m.DeployOpen.Set(open) }, TestID: "deploy-sheet",
			Title: "Add machine", Style: core.Style{Width: core.Pt(640)},
			Children: []core.Node{core.View{Style: core.Style{Gap: 18, MinHeight: core.Pt(320)}, Children: []core.Node{
				ui.Stepper{Current: step.Get, Label: "Add machine", Steps: []ui.StepperStep{
					{Label: "Provider"}, {Label: "Place & size"}, {Label: "Version"}, {Label: "Review"},
				}, OnSelect: func(i int) {
					if i < step.Get() {
						step.Set(i)
					}
				}},
				core.View{StyleFunc: func() core.Style { return core.Style{Height: core.Pt(1), Background: colors.Line()} }},
				body,
			}}},
			Footer: []core.Node{
				button(m, "Cancel", ui.ButtonGhost, nil, closeSheet),
				core.Show{When: func() bool { return step.Get() > 0 }, Then: func(*core.Scope) core.Node {
					return button(m, "Back", ui.ButtonOutline, nil, func() { step.Update(func(i int) int { return i - 1 }) })
				}},
				core.Show{When: func() bool { return step.Get() < 3 }, Then: func(*core.Scope) core.Node {
					return button(m, "Continue", ui.ButtonPrimary, func() bool { return !nextReady() }, func() { step.Update(func(i int) int { return i + 1 }) })
				}, Else: func(*core.Scope) core.Node {
					return button(m, "Deploy", ui.ButtonPrimary, nil, deploy)
				}},
			},
		}
	}}
}
