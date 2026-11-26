package main

import (
	"context"
	"sort"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// appsView lists apps and creates, starts, stops, removes and inspects them.
func appsView(cx *core.Scope, m *Model) core.Node {
	name := core.NewSignal(cx, "")
	installer := core.NewSignal(cx, "")
	instance := core.NewSignal(cx, "")
	persistence := core.NewSignal(cx, false)
	selected := core.NewSignal(cx, "")
	hasSelection := func() bool { return nonEmpty(selected.Get()) != "" }
	appAction := func(do func(context.Context, pbApic.ProtosClientApiClient, string) error) func(context.Context, pbApic.ProtosClientApiClient) error {
		target := selected.Get()
		return func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if err := do(ctx, api, target); err != nil {
				return err
			}
			return m.refreshApps(ctx, api)
		}
	}
	return page(
		rows[*pbApic.App]{Rows: m.Apps.Get, Empty: "No apps", ID: (*pbApic.App).GetName, Selected: selected.Get, OnSelect: selected.Set, TestID: "apps",
			Columns: []column[*pbApic.App]{
				col("Name", (*pbApic.App).GetName),
				col("Instance", (*pbApic.App).GetInstanceName),
				col("Status", (*pbApic.App).GetStatus),
				col("IP", (*pbApic.App).GetIp),
				col("Installer", (*pbApic.App).GetInstaller),
			}},
		sectionGap(),
		wrap(
			field(cx, "Name", name, 180),
			field(cx, "Installer", installer, 180),
			field(cx, "Instance", instance, 180),
			toggleBox("Persistent", persistence),
			button("Create", ui.ButtonPrimary, func() bool {
				return nonEmpty(name.Get()) == "" || nonEmpty(installer.Get()) == "" || nonEmpty(instance.Get()) == "" || m.IsBusy()
			}, func() {
				req := &pbApic.CreateAppRequest{Name: name.Get(), InstallerId: installer.Get(), InstanceId: instance.Get(), Persistence: persistence.Get()}
				m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
					if _, err := api.CreateApp(ctx, req); err != nil {
						return err
					}
					return m.refreshApps(ctx, api)
				})
			}),
		),
		space(12),
		row(8,
			button("Start", ui.ButtonOutline, func() bool { return !hasSelection() || m.IsBusy() }, func() {
				m.Run(appAction(func(ctx context.Context, api pbApic.ProtosClientApiClient, n string) error {
					_, err := api.StartApp(ctx, &pbApic.StartAppRequest{Name: n})
					return err
				}))
			}),
			button("Stop", ui.ButtonOutline, func() bool { return !hasSelection() || m.IsBusy() }, func() {
				m.Run(appAction(func(ctx context.Context, api pbApic.ProtosClientApiClient, n string) error {
					_, err := api.StopApp(ctx, &pbApic.StopAppRequest{Name: n})
					return err
				}))
			}),
			button("Remove", ui.ButtonDanger, func() bool { return !hasSelection() || m.IsBusy() }, func() {
				m.Run(appAction(func(ctx context.Context, api pbApic.ProtosClientApiClient, n string) error {
					_, err := api.RemoveApp(ctx, &pbApic.RemoveAppRequest{Name: n})
					return err
				}))
			}),
			button("Logs", ui.ButtonOutline, func() bool { return !hasSelection() || m.IsBusy() }, func() {
				target := selected.Get()
				m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
					resp, err := api.GetAppLogs(ctx, &pbApic.GetAppLogsRequest{Name: target})
					if err != nil {
						return err
					}
					logs := strings.ToValidUTF8(string(resp.GetLogs()), "�")
					m.post(func() { m.OutputText.Set(logs) })
					return nil
				})
			}),
		),
		space(12),
		outputPane(m, 160),
	)
}

// provisionersView lists configured and supported provisioners and adds or
// removes them.
func provisionersView(cx *core.Scope, m *Model) core.Node {
	name := core.NewSignal(cx, "")
	kind := core.NewSignal(cx, "local_macos")
	credentials := core.NewSignal(cx, "")
	selected := core.NewSignal(cx, "")
	return page(
		core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 18}, Children: []core.Node{
			core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(360)}, Children: []core.Node{
				heading("Provisioners"),
				rows[*pbApic.Provisioner]{Rows: m.Provisioners.Get, Empty: "No provisioners", ID: (*pbApic.Provisioner).GetName,
					Selected: selected.Get, OnSelect: selected.Set, TestID: "provisioners",
					Columns: []column[*pbApic.Provisioner]{
						col("Name", (*pbApic.Provisioner).GetName),
						col("Type", func(r *pbApic.Provisioner) string { return r.GetType().GetName() }),
						colFlex("Locations", 2, func(r *pbApic.Provisioner) string { return strings.Join(r.GetSupportedLocations(), ", ") }),
					}},
			}},
			core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(360)}, Children: []core.Node{
				heading("Supported"),
				rows[*pbApic.ProvisionerType]{Rows: m.SupportedProvs.Get, Empty: "No types", ID: (*pbApic.ProvisionerType).GetName, TestID: "provisioner-types",
					Columns: []column[*pbApic.ProvisionerType]{
						col("Type", (*pbApic.ProvisionerType).GetName),
						colFlex("Fields", 2, func(r *pbApic.ProvisionerType) string { return strings.Join(r.GetAuthenticationFields(), ", ") }),
					}},
			}},
		}},
		sectionGap(),
		wrap(
			field(cx, "Name", name, 180),
			field(cx, "Type", kind, 170),
			field(cx, "Credentials: KEY=value", credentials, 330, multiline(2)),
			button("Add", ui.ButtonPrimary, func() bool { return nonEmpty(name.Get()) == "" || nonEmpty(kind.Get()) == "" || m.IsBusy() }, func() {
				req := &pbApic.AddProvisionerRequest{Name: name.Get(), Type: kind.Get(), Credentials: credentialPairs(credentials.Get())}
				m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
					if _, err := api.AddProvisioner(ctx, req); err != nil {
						return err
					}
					return m.refreshProvisioners(ctx, api)
				})
			}),
		),
		space(12),
		row(8, button("Remove", ui.ButtonDanger, func() bool { return nonEmpty(selected.Get()) == "" || m.IsBusy() }, func() {
			target := selected.Get()
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				if _, err := api.RemoveProvisioner(ctx, &pbApic.RemoveProvisionerRequest{Name: target}); err != nil {
					return err
				}
				return m.refreshProvisioners(ctx, api)
			})
		})),
	)
}

// instancesView lists instances, runs lifecycle commands, shows the
// selected instance and hosts the deploy flow.
func instancesView(cx *core.Scope, m *Model) core.Node {
	selected := core.NewSignal(cx, "")
	detail := sig[*pbApic.CloudInstance](cx, nil)
	loadingFor := core.NewSignal(cx, "")
	deploying := core.NewSignal(cx, false)

	loadDetail := func(ctx context.Context, api pbApic.ProtosClientApiClient, id string) error {
		resp, err := api.GetInstance(ctx, &pbApic.GetInstanceRequest{Name: id})
		if err != nil {
			m.post(func() {
				if selected.Get() == id {
					loadingFor.Set("")
				}
			})
			return err
		}
		m.post(func() {
			if selected.Get() != id {
				return
			}
			detail.Set(resp.GetInstance())
			loadingFor.Set("")
		})
		return nil
	}
	selectInstance := func(id string) {
		selected.Set(id)
		detail.Set(nil)
		loadingFor.Set(id)
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error { return loadDetail(ctx, api, id) })
	}
	lifecycle := func(do func(context.Context, pbApic.ProtosClientApiClient, string) (string, error), removed bool) func() {
		return func() {
			target := selected.Get()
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
						selected.Set("")
						loadingFor.Set("")
						detail.Set(nil)
					})
					return nil
				}
				return loadDetail(ctx, api, target)
			})
		}
	}
	noSelection := func() bool { return nonEmpty(selected.Get()) == "" || m.IsBusy() }
	onDeployed := func(name string) {
		deploying.Set(false)
		selected.Set(name)
		detail.Set(nil)
		loadingFor.Set(name)
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error { return loadDetail(ctx, api, name) })
	}

	return core.Show{When: deploying.Get, Then: func(cx *core.Scope) core.Node {
		return deployFlow(cx, m, func() { deploying.Set(false) }, onDeployed)
	}, Else: func(cx *core.Scope) core.Node {
		return page(
			headingRow("Instances", button("New VM", ui.ButtonPrimary, nil, func() {
				deploying.Set(true)
				m.Run(m.refreshDeployOptions("", "", nil))
			})),
			rows[*pbApic.CloudInstance]{Rows: m.Instances.Get, Empty: "No instances", ID: (*pbApic.CloudInstance).GetName,
				Selected: selected.Get, OnSelect: selectInstance, TestID: "instances",
				Columns: []column[*pbApic.CloudInstance]{
					col("Name", (*pbApic.CloudInstance).GetName),
					col("Provisioner", (*pbApic.CloudInstance).GetCloudName),
					col("Location", (*pbApic.CloudInstance).GetLocation),
					col("Provider", func(r *pbApic.CloudInstance) string { return orText(r.GetProviderStatus(), r.GetStatus()) }),
					col("Admin", func(r *pbApic.CloudInstance) string { return orText(r.GetAdminApiReachability(), "unknown") }),
					col("Replication", instanceReplicationText),
					col("Public IP", (*pbApic.CloudInstance).GetPublicIp),
					col("Internal IP", (*pbApic.CloudInstance).GetInternalIp),
				}},
			space(12),
			row(8,
				button("Start", ui.ButtonOutline, noSelection, lifecycle(func(ctx context.Context, api pbApic.ProtosClientApiClient, n string) (string, error) {
					resp, err := api.StartInstance(ctx, &pbApic.StartInstanceRequest{Name: n})
					return resp.GetTaskId(), err
				}, false)),
				button("Stop", ui.ButtonOutline, noSelection, lifecycle(func(ctx context.Context, api pbApic.ProtosClientApiClient, n string) (string, error) {
					resp, err := api.StopInstance(ctx, &pbApic.StopInstanceRequest{Name: n})
					return resp.GetTaskId(), err
				}, false)),
				button("Remove", ui.ButtonDanger, noSelection, lifecycle(func(ctx context.Context, api pbApic.ProtosClientApiClient, n string) (string, error) {
					resp, err := api.RemoveInstance(ctx, &pbApic.RemoveInstanceRequest{Name: n, LocalOnly: false})
					return resp.GetTaskId(), err
				}, true)),
			),
			sectionGap(),
			core.Show{When: func() bool { return selected.Get() != "" && loadingFor.Get() == selected.Get() }, Then: func(*core.Scope) core.Node {
				return core.View{Style: core.Style{Height: core.Pt(72), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter},
					Children: []core.Node{ui.Spinner{Size: 20, Label: "Loading instance"}}}
			}, Else: func(cx *core.Scope) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node { return instanceDetail(cx, detail.Get()) })
			}},
		)
	}}
}

func instanceDetail(cx *core.Scope, instance *pbApic.CloudInstance) core.Node {
	if instance == nil {
		return nil
	}
	peers := make([]kv, 0, len(instance.GetPeers()))
	for peer, status := range instance.GetPeers() {
		peers = append(peers, kv{peer, status})
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].Label < peers[j].Label })
	nodes := []core.Node{
		heading("Instance Details"),
		kvWrap(cx,
			kv{"Name", instance.GetName()}, kv{"Status", instance.GetStatus()}, kv{"Provider status", instance.GetProviderStatus()},
			kv{"Admin API", instance.GetAdminApiReachability()}, kv{"Admin last seen", instance.GetAdminLastSeen()},
			kv{"Admin last error", instance.GetAdminLastError()}, kv{"Replication", instanceReplicationText(instance)},
			kv{"Peer ID", instance.GetPeerId()}, kv{"Provisioner", instance.GetCloudName()}, kv{"Type", instance.GetCloudType()},
			kv{"Location", instance.GetLocation()}, kv{"VM ID", instance.GetVmId()}, kv{"Public IP", instance.GetPublicIp()},
			kv{"Internal IP", instance.GetInternalIp()}, kv{"Architecture", instance.GetArchitecture()},
			kv{"WireGuard", instance.GetPublicKeyWireguard()},
		),
		space(12),
		monoPane(cx, func() string { return instance.GetPublicKey() }, 72),
	}
	if len(peers) > 0 {
		nodes = append(nodes, space(18), rows[kv]{Rows: func() []kv { return peers }, Empty: "No peers", Height: 180, TestID: "instance-peers",
			ID: func(r kv) string { return r.Label },
			Columns: []column[kv]{
				col("Peer", func(r kv) string { return r.Label }),
				col("Status", func(r kv) string { return r.Value }),
			}})
	}
	return core.View{Children: nodes}
}

// deployFlow chooses a provisioner, then its location, size and version or
// development image, as the Flutter deploy flow.
func deployFlow(cx *core.Scope, m *Model, cancel func(), deployed func(name string)) core.Node {
	colors := ui.ColorsOf(cx)
	name := core.NewSignal(cx, "")
	provisioner := core.NewSignal(cx, "")
	location := core.NewSignal(cx, "")
	machine := core.NewSignal(cx, "")
	version := core.NewSignal(cx, "")
	image := core.NewSignal(cx, "")
	fields := func() map[string]*pbApic.InstanceDeployField { return deployFieldsByName(m.DeployOptions.Get()) }
	fieldFn := func(key string) func() *pbApic.InstanceDeployField {
		return func() *pbApic.InstanceDeployField { return fields()[key] }
	}
	applyDefaults := func(options *pbApic.GetInstanceDeployOptionsResponse) {
		f := deployFieldsByName(options)
		location.Set(preferredFieldValue(f["cloud_location"], location.Get()))
		machine.Set(preferredFieldValue(f["machine_type"], machine.Get()))
		version.Set(preferredFieldValue(f["protos_version"], version.Get()))
		image.Set(preferredFieldValue(f["dev_img"], image.Get()))
	}
	resetChoices := func() {
		location.Set("")
		machine.Set("")
		version.Set("")
		image.Set("")
	}
	chooseProvisioner := func(value string) {
		provisioner.Set(value)
		resetChoices()
		m.Run(m.refreshDeployOptions(value, "", applyDefaults))
	}
	setLocation := func(value string) {
		location.Set(value)
		machine.Set("")
		image.Set("")
		m.Run(m.refreshDeployOptions(provisioner.Get(), value, applyDefaults))
	}
	canDeploy := func() bool {
		f := fields()
		needsVersion := f["protos_version"].GetVisible()
		needsImage := f["dev_img"].GetVisible()
		return nonEmpty(name.Get()) != "" && nonEmpty(provisioner.Get()) != "" && nonEmpty(location.Get()) != "" && nonEmpty(machine.Get()) != "" &&
			hasOptions(f["cloud_location"]) && hasOptions(f["machine_type"]) &&
			(!needsVersion || (nonEmpty(version.Get()) != "" && hasOptions(f["protos_version"]))) &&
			(!needsImage || (nonEmpty(image.Get()) != "" && hasOptions(f["dev_img"])))
	}
	deploy := func() {
		instanceName := nonEmpty(name.Get())
		req := &pbApic.DeployInstanceRequest{Name: instanceName, CloudName: provisioner.Get(), CloudLocation: location.Get(),
			MachineType: machine.Get(), DevImg: image.Get()}
		if image.Get() == "" {
			req.ProtosVersion = version.Get()
		}
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.DeployInstance(ctx, req); err != nil {
				return err
			}
			if err := m.refreshInstances(ctx, api); err != nil {
				return err
			}
			m.post(func() { deployed(instanceName) })
			return nil
		})
	}
	title := func() string {
		if provisioner.Get() == "" {
			return "Choose Provisioner"
		}
		return "New VM"
	}
	return page(
		core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Margin: core.Edges{Bottom: 10}}, Children: []core.Node{
			core.View{Style: core.Style{FlexGrow: 1}, Children: []core.Node{core.Text{ContentFunc: title, Style: ui.TypeTitle}}},
			button("← Instances", ui.ButtonGhost, nil, cancel),
		}},
		core.Show{When: func() bool { return provisioner.Get() == "" }, Then: func(cx *core.Scope) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				field := fields()["cloud_name"]
				if !hasOptions(field) {
					return core.View{Style: core.Style{Padding: core.All(18), CornerRadius: 8, BorderWidth: 1, BorderColor: colors.Border()}, Children: []core.Node{
						core.Text{Content: orText(field.GetHelper(), "No provisioners available"), Style: core.Style{Color: colors.Muted()}},
					}}
				}
				cards := make([]core.Node, 0, len(field.GetOptions()))
				for _, option := range field.GetOptions() {
					option := option
					cards = append(cards, core.View{Role: core.RoleButton, Label: option.GetLabel(), TestID: "provisioner-" + option.GetValue(),
						OnPress: func(core.PressEvent) { chooseProvisioner(option.GetValue()) },
						Style: core.Style{Width: core.Pt(260), Height: core.Pt(96), Padding: core.All(14), Gap: 10, CornerRadius: 8, BorderWidth: 1,
							BorderColor: colors.Border(), Background: colors.Raised()},
						Children: []core.Node{
							core.Text{Content: fallbackText(option.GetLabel()), MaxLines: 1, Style: core.Style{FontWeight: core.FontWeightBold}},
							core.Text{Content: fallbackText(option.GetDescription()), MaxLines: 1, Style: core.Style{Color: colors.Muted()}},
						}})
				}
				return core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 12}, Children: cards}
			})
		}, Else: func(cx *core.Scope) core.Node {
			return core.View{Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node {
					option := selectedOption(fields()["cloud_name"], provisioner.Get())
					return kvWrap(cx, kv{"Provisioner", orText(option.GetLabel(), provisioner.Get())}, kv{"Type", option.GetDescription()})
				}),
				space(12),
				core.View{Style: core.Style{AlignItems: core.AlignStart}, Children: []core.Node{
					button("Change provisioner", ui.ButtonOutline, nil, func() {
						provisioner.Set("")
						resetChoices()
						m.Run(m.refreshDeployOptions("", "", nil))
					}),
				}},
				sectionGap(),
				wrap(
					field(cx, "Name", name, 240),
					optionField(cx, 190, fieldFn("cloud_location"), location.Get, setLocation),
					optionField(cx, 230, fieldFn("machine_type"), machine.Get, machine.Set),
					core.Show{When: func() bool { return fields()["protos_version"].GetVisible() }, Then: func(cx *core.Scope) core.Node {
						return optionField(cx, 210, fieldFn("protos_version"), version.Get, version.Set)
					}},
					core.Show{When: func() bool { return fields()["dev_img"].GetVisible() }, Then: func(cx *core.Scope) core.Node {
						return optionField(cx, 240, fieldFn("dev_img"), image.Get, image.Set)
					}},
					button("Deploy", ui.ButtonPrimary, func() bool { return !canDeploy() || m.IsBusy() }, deploy),
				),
				space(18),
				core.Dynamic(func(cx *core.Scope) core.Node {
					f := fields()
					versionLabel := selectedOption(f["protos_version"], version.Get()).GetLabel()
					if versionLabel == "" {
						versionLabel = selectedOption(f["dev_img"], image.Get()).GetLabel()
					}
					return kvWrap(cx, kv{"Location", selectedOption(f["cloud_location"], location.Get()).GetLabel()},
						kv{"Size", optionDisplay(selectedOption(f["machine_type"], machine.Get()))}, kv{"Version", versionLabel})
				}),
			}}
		}},
	)
}
