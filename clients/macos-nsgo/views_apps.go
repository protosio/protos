package main

import (
	"context"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// appsView provides Installed apps (with default-deny Access Grants), curated
// CUE Sovereign App Catalog (Always-on / Always-on + App / On this device),
// and Custom container/local installs.
func appsView(cx *core.Scope, m *Model) core.Node {
	return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 14, Left: 20, Right: 20, Bottom: 8}}, Children: []core.Node{
			toolbarRow(
				[]core.Node{
					segmented([]kv{{"installed", "Installed"}, {"catalog", "Catalog"}, {"custom", "Custom"}}, m.AppsTab, nil, nil),
				},
				button(m, "Install app", ui.ButtonPrimary, nil, func() { m.InstallOpen.Set(true) }),
			),
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch m.AppsTab.Get() {
			case "catalog":
				return appsCatalogView(cx, m)
			case "custom":
				return appsCustomView(cx, m)
			}
			return appsInstalledView(cx, m)
		}),
		installSheet(m),
	}}
}

func appsInstalledView(cx *core.Scope, m *Model) core.Node {
	filter := core.NewSignal(cx, "all")
	visible := func() []*pbApic.App {
		var out []*pbApic.App
		for _, app := range m.VisibleApps() {
			running := toneOf(appState(app)) == toneOK
			if filter.Get() == "running" && !running || filter.Get() == "stopped" && running {
				continue
			}
			out = append(out, app)
		}
		return out
	}
	selected := func() *pbApic.App {
		for _, app := range m.Apps.Get() {
			if app.GetName() == m.SelectedApp.Get() {
				return app
			}
		}
		return nil
	}

	// Reload default-deny grants whenever the selected app changes.
	cx.Effect(func() {
		app := selected()
		core.Untracked(cx, func() struct{} {
			if app != nil && m.Running() {
				m.Run(m.refreshAppGrants(app.GetId()))
			} else {
				m.AppGrants.Set(nil)
			}
			return struct{}{}
		})
	})

	list := core.Dynamic(func(cx *core.Scope) core.Node {
		apps := visible()
		if len(apps) == 0 {
			if len(m.VisibleApps()) == 0 {
				return emptyState(cx, lucide.LayoutGrid, "No apps in this Space yet",
					"Install a curated app from the Catalog (including local On-this-device apps) or any container image.",
					ui.Button{Text: "Browse Catalog", Variant: ui.ButtonPrimary, TestID: "btn-empty-catalog", OnPress: func() { m.AppsTab.Set("catalog") }},
					button(m, "Install app", ui.ButtonOutline, nil, func() { m.InstallOpen.Set(true) }))
			}
			return emptyState(cx, lucide.LayoutGrid, "No apps match", "Change the filter to see the other apps.")
		}
		rows := make([]core.Node, 0, len(apps))
		for _, app := range apps {
			app := app
			name := app.GetName()
			place := orText(app.GetInstanceName(), "This Mac")
			if app.GetAppMode() == "on_device" {
				place = "On this device"
			}
			rows = append(rows, listRow{TestID: "app-" + name, Label: name,
				Selected: func() bool { return m.SelectedApp.Get() == name },
				OnPress:  func() { m.SelectedApp.Set(name) },
				Children: []core.Node{
					monogram(name, 34),
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
						strong(func() string { return name }),
						caption(cx, func() string { return appSubtitle(app) }),
					}},
					chip(cx, lucide.Server, func() string { return place }),
					ui.Badge{Text: appModeLabel(app.GetAppMode()), Variant: ui.BadgeNeutral},
					statusBadgeOf(func() string { return appState(app) }),
				}})
		}
		return core.View{TestID: "app-list", Style: core.Style{Gap: 2}, Children: rows}
	})

	left := core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Left: 16, Right: 16, Bottom: 6}}, Children: []core.Node{
			segmented([]kv{{"all", "All"}, {"running", "Running"}, {"stopped", "Stopped"}}, filter, nil, nil),
		}},
		ui.ScrollView{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
			core.View{TestID: "apps", Style: core.Style{Padding: core.Symmetric(4, 12)}, Children: []core.Node{list}},
		}},
	}}

	return split(cx, left, core.Dynamic(func(cx *core.Scope) core.Node {
		app := selected()
		if app == nil {
			return emptyState(cx, lucide.MousePointerClick, "Select an app", "Its mode, default-deny access grants, address, and logs show here.")
		}
		return appInspector(cx, m, app)
	}), 390)
}

func appsCatalogView(cx *core.Scope, m *Model) core.Node {
	selectedID := core.NewSignal(cx, "")
	chosenMachine := core.NewSignal(cx, "")
	customName := core.NewSignal(cx, "")
	manifestOpen := core.NewSignal(cx, false)

	// Select the first catalog entry by default.
	cx.Effect(func() {
		items := m.AppCatalog.Get()
		core.Untracked(cx, func() struct{} {
			if selectedID.Get() == "" && len(items) > 0 {
				selectedID.Set(items[0].GetId())
				customName.Set(items[0].GetId())
			}
			return struct{}{}
		})
	})

	selectedItem := func() *pbApic.AppCatalogItem {
		id := selectedID.Get()
		for _, it := range m.AppCatalog.Get() {
			if it.GetId() == id {
				return it
			}
		}
		return nil
	}

	grid := core.Dynamic(func(cx *core.Scope) core.Node {
		items := m.AppCatalog.Get()
		if len(items) == 0 {
			return emptyState(cx, lucide.LayoutGrid, "Loading catalog…", "Curated CUE-validated sovereign apps load from the core.")
		}
		cards := make([]core.Node, 0, len(items))
		for _, it := range items {
			it := it
			id := it.GetId()
			modeVariant := ui.BadgeNeutral
			if it.GetMode() == "on_device" {
				modeVariant = ui.BadgeSuccess
			} else if it.GetMode() == "always_on_plus_app" {
				modeVariant = ui.BadgeAccent
			}
			cards = append(cards, card{
				TestID:   "catalog-" + id,
				Label:    it.GetName(),
				Selected: func() bool { return selectedID.Get() == id },
				OnPress: func() {
					selectedID.Set(id)
					customName.Set(id)
				},
				Style: core.Style{Width: core.Pt(270), Gap: 8},
				Children: []core.Node{
					core.View{Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter}, Children: []core.Node{
						monogram(it.GetName(), 34),
						core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
							strong(func() string { return it.GetName() }),
							caption(cx, func() string { return it.GetCategory() }),
						}},
					}},
					para(cx, it.GetSummary(), false),
					core.View{Style: core.Style{Direction: core.Row, Gap: 6, Wrap: core.Wrap}, Children: []core.Node{
						ui.Badge{Text: appModeLabel(it.GetMode()), Variant: modeVariant},
						ui.Badge{Text: "Default-deny", Variant: ui.BadgeNeutral},
					}},
				},
			})
		}
		return core.View{TestID: "catalog-grid", Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 12}, Children: cards}
	})

	inspector := core.Dynamic(func(cx *core.Scope) core.Node {
		it := selectedItem()
		if it == nil {
			return emptyState(cx, lucide.Sparkles, "Pick an app", "Review its Permission Card and CUE manifest before installing.")
		}
		isLocal := it.GetMode() == "on_device"
		permNodes := make([]core.Node, 0, len(it.GetPermissions()))
		for _, p := range it.GetPermissions() {
			p := p
			permNodes = append(permNodes, core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
				core.Icon{SVG: lucide.Lock(), Style: core.Style{Width: core.Pt(13), Height: core.Pt(13), Color: cx.Palette().Success}},
				core.Text{Content: p, Style: core.Style{FontSize: 12.5}},
			}})
		}

		canInstall := func() bool {
			if nonEmpty(customName.Get()) == "" {
				return false
			}
			if !isLocal && chosenMachine.Get() == "" {
				return false
			}
			return true
		}

		installCatalog := func() {
			req := &pbApic.CreateAppRequest{
				Name:        nonEmpty(customName.Get()),
				InstallerId: it.GetInstallerRef(),
				InstanceId:  chosenMachine.Get(),
				Persistence: it.GetPersistence(),
				WebPort:     it.GetWebPort(),
				SpaceId:     m.EffectiveSpaceID(),
				AppMode:     it.GetMode(),
				CatalogId:   it.GetId(),
				ManifestCue: it.GetManifestCue(),
			}
			if isLocal {
				req.InstanceId = ""
			}
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				if _, err := api.CreateApp(ctx, req); err != nil {
					return err
				}
				m.post(func() {
					m.SelectedApp.Set(req.Name)
					m.AppsTab.Set("installed")
				})
				_ = m.refreshApps(ctx, api)
				return m.refreshHome(ctx, api)
			})
		}

		nodes := []core.Node{
			core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter}, Children: []core.Node{
				monogram(it.GetName(), 42),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
					title(func() string { return it.GetName() }),
					caption(cx, func() string { return joinNonEmpty(" · ", it.GetCategory(), appModeLabel(it.GetMode())) }),
				}},
			}},
			para(cx, it.GetSummary(), false),
			card{TestID: "permission-card", Style: core.Style{Gap: 8, Padding: core.All(12)}, Children: append([]core.Node{
				core.View{Style: core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter}, Children: []core.Node{
					core.Icon{SVG: lucide.ShieldCheck(), Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: cx.Palette().Success}},
					strong(func() string { return "Permission Card (Default-Deny)" }),
				}},
				caption(cx, func() string { return "Isolated Ed25519 identity + deterministic IPv6. No other app or person can reach it unless granted." }),
			}, permNodes...)},
			field(cx, "App name", customName, 0),
		}

		if isLocal {
			nodes = append(nodes, card{Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter, Padding: core.Symmetric(10, 12)}, Children: []core.Node{
				iconTile(cx, lucide.Laptop, 30),
				core.View{Style: core.Style{FlexGrow: 1, Gap: 2}, Children: []core.Node{
					strong(func() string { return "Runs directly on this Mac" }),
					caption(cx, func() string { return "No cloud machine required — backed by Space SwarmFS." }),
				}},
			}})
		} else {
			nodes = append(nodes, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
				caption(cx, func() string { return "Target machine (Always-on)" }),
				ui.Select[string]{
					TestID: "catalog-select-machine", Value: chosenMachine.Get, OnChange: chosenMachine.Set, Placeholder: "Choose a machine",
					OptionsFunc: func() []ui.Option[string] {
						var opts []ui.Option[string]
						for _, inst := range m.Instances.Get() {
							opts = append(opts, ui.Option[string]{Value: inst.GetName(), Label: inst.GetName() + " · " + orText(inst.GetLocation(), inst.GetCloudType())})
						}
						return opts
					},
				},
				core.Show{When: func() bool { return len(m.Instances.Get()) == 0 }, Then: func(cx *core.Scope) core.Node {
					return caption(cx, func() string { return "Add a machine under Machines & Mesh to deploy Always-on apps." })
				}},
			}})
		}

		nodes = append(nodes,
			button(m, "Install from Catalog", ui.ButtonPrimary, func() bool { return !canInstall() }, installCatalog),
			ui.Collapsible{
				Open:         manifestOpen.Get,
				OnOpenChange: manifestOpen.Set,
				Text:         "Inspect CUE Manifest",
				TestID:       "catalog-cue-toggle",
				Content:      monoPane(cx, func() string { return orText(it.GetManifestCue(), "// CUE manifest") }, 120),
			},
		)

		return core.View{TestID: "catalog-inspector", Style: core.Style{Gap: 14}, Children: nodes}
	})

	return split(cx, scrollBody(12, grid), inspector, 400)
}

func appsCustomView(cx *core.Scope, m *Model) core.Node {
	return scrollBody(16,
		card{Style: core.Style{Gap: 12, MaxWidth: core.Pt(560)}, Children: []core.Node{
			strong(func() string { return "Install a custom container or local app" }),
			para(cx, "Bring any OCI container image for an Always-on machine, or register an On-this-device local app inside the active Space.", false),
			button(m, "Install app", ui.ButtonPrimary, nil, func() { m.InstallOpen.Set(true) }),
		}},
	)
}

func appSubtitle(app *pbApic.App) string {
	parts := []string{orText(app.GetInstaller(), "local app")}
	if app.GetPersistence() {
		parts = append(parts, "persistent")
	}
	if sid := nonEmpty(app.GetSpaceId()); sid != "" {
		parts = append(parts, sid)
	}
	return strings.Join(parts, " · ")
}

func appInspector(cx *core.Scope, m *Model, app *pbApic.App) core.Node {
	name := app.GetName()
	appID := app.GetId()
	tab := core.NewSignal(cx, "overview")
	logs := core.NewSignal(cx, "")
	confirmRemove := core.NewSignal(cx, false)
	grantSubject := core.NewSignal(cx, "")
	grantKind := core.NewSignal(cx, "person")
	grantCap := core.NewSignal(cx, "use")

	act := func(do func(context.Context, pbApic.ProtosClientApiClient) error) func() {
		return func() {
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				if err := do(ctx, api); err != nil {
					return err
				}
				return m.refreshApps(ctx, api)
			})
		}
	}
	loadLogs := func() {
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			resp, err := api.GetAppLogs(ctx, &pbApic.GetAppLogsRequest{Name: name})
			if err != nil {
				return err
			}
			text := strings.ToValidUTF8(string(resp.GetLogs()), "")
			m.post(func() { logs.Set(orText(text, "No log output yet.")) })
			return nil
		})
	}
	addGrant := func() {
		subj := nonEmpty(grantSubject.Get())
		if subj == "" {
			return
		}
		req := &pbApic.SetAppGrantRequest{
			AppId:       appID,
			SpaceId:     orText(app.GetSpaceId(), m.EffectiveSpaceID()),
			SubjectKind: grantKind.Get(),
			SubjectId:   subj,
			Capability:  grantCap.Get(),
		}
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.SetAppGrant(ctx, req); err != nil {
				return err
			}
			m.post(func() { grantSubject.Set("") })
			return m.refreshAppGrants(appID)(ctx, api)
		})
	}
	revokeGrant := func(grantID string) {
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.RevokeAppGrant(ctx, &pbApic.RevokeAppGrantRequest{GrantId: grantID}); err != nil {
				return err
			}
			return m.refreshAppGrants(appID)(ctx, api)
		})
	}

	running := app.GetDesiredStatus() == "running"
	toggle := button(m, "Start", ui.ButtonPrimary, nil, act(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
		_, err := api.StartApp(ctx, &pbApic.StartAppRequest{Name: name})
		return err
	}))
	if running {
		toggle = button(m, "Stop", ui.ButtonOutline, nil, act(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			_, err := api.StopApp(ctx, &pbApic.StopAppRequest{Name: name})
			return err
		}))
	}

	placeText := "on " + orText(app.GetInstanceName(), "no machine")
	if app.GetAppMode() == "on_device" {
		placeText = "on this device"
	}

	return core.View{TestID: "app-inspector", Style: core.Style{Gap: 16}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter}, Children: []core.Node{
			monogram(name, 44),
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 3}, Children: []core.Node{
				title(func() string { return name }),
				dotLabel(cx, func() tone { return toneOf(appState(app)) }, func() string {
					return orText(humanize(appState(app)), "Unknown") + " " + placeText
				}),
			}},
		}},
		core.View{Style: core.Style{Direction: core.Row}, Children: []core.Node{
			core.View{Style: core.Style{FlexGrow: 1}, Children: []core.Node{openButton(cx, app, false)}},
		}},
		core.View{Style: core.Style{Direction: core.Row, Gap: 8}, Children: []core.Node{
			toggle,
			button(m, "Copy address", ui.ButtonOutline, func() bool { return nonEmpty(app.GetUrl()) == "" }, func() { cx.SetClipboard(app.GetUrl()) }),
			core.View{Style: core.Style{FlexGrow: 1}},
			ui.IconButton{Icon: lucide.Trash, Label: "Remove " + name, Variant: ui.IconButtonGhost, TestID: "btn-remove",
				Tint: func() core.Color { return cx.Palette().Danger }, OnPress: func() { confirmRemove.Set(true) }},
		}},
		ui.Tabs[string]{Variant: ui.TabsUnderline, Value: tab.Get, OnChange: func(v string) {
			tab.Set(v)
			if v == "logs" && logs.Get() == "" {
				m.Press(action{Key: "btn-logs", Label: "Logs"}, loadLogs)
			}
			if v == "access" {
				m.Run(m.refreshAppGrants(appID))
			}
		}, Options: []ui.Option[string]{
			{Value: "overview", Label: "Overview"},
			{Value: "access", Label: "Access"},
			{Value: "logs", Label: "Logs"},
		}, TestID: "app-tabs"},
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch tab.Get() {
			case "access":
				grants := m.AppGrants.Get()
				grantRows := make([]core.Node, 0, len(grants))
				for _, g := range grants {
					g := g
					grantRows = append(grantRows, core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Symmetric(6, 0)}, Children: []core.Node{
						core.Icon{SVG: lucide.Lock(), Style: core.Style{Width: core.Pt(13), Height: core.Pt(13), Color: cx.Palette().Success}},
						core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 1}, Children: []core.Node{
							strong(func() string { return g.GetSubjectId() }),
							caption(cx, func() string { return joinNonEmpty(" · ", capitalize(g.GetSubjectKind()), g.GetCapability()) }),
						}},
						ui.IconButton{Icon: lucide.Trash, Label: "Revoke grant", Variant: ui.IconButtonGhost, Size: 24,
							Tint: func() core.Color { return cx.Palette().Danger }, OnPress: func() { revokeGrant(g.GetId()) }},
					}})
				}
				if len(grantRows) == 0 {
					grantRows = append(grantRows, caption(cx, func() string { return "Default-deny: no external peers or personas are granted access yet." }))
				}
				return core.View{TestID: "app-grants", Style: core.Style{Gap: 12}, Children: []core.Node{
					group(cx, "Active Access Grants", card{Style: core.Style{Gap: 4}, Children: grantRows}),
					group(cx, "Grant Access", card{Style: core.Style{Gap: 10}, Children: []core.Node{
						segmented([]kv{{"person", "Person"}, {"persona", "Persona"}, {"app", "App"}}, grantKind, nil, nil),
						field(cx, "Subject ID", grantSubject, 0, func(in *ui.Input) { in.Placeholder = "username, persona id, or app name" }),
						segmented([]kv{{"use", "Use"}, {"read", "Read"}, {"admin", "Admin"}}, grantCap, nil, nil),
						button(m, "Grant access", ui.ButtonPrimary, func() bool { return nonEmpty(grantSubject.Get()) == "" }, addGrant),
					}}),
				}}
			case "logs":
				return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
					core.View{Style: core.Style{Direction: core.Row, Gap: 8}, Children: []core.Node{
						button(m, "Logs", ui.ButtonOutline, nil, loadLogs),
						button(m, "Copy", ui.ButtonGhost, func() bool { return logs.Get() == "" }, func() { cx.SetClipboard(logs.Get()) }),
					}},
					monoPane(cx, func() string { return orText(logs.Get(), "Loading logs…") }, 260),
				}}
			}
			return details(cx,
				detail{Label: "Mode", Value: appModeLabel(app.GetAppMode())},
				detail{Label: "Space", Value: orText(app.GetSpaceId(), "personal")},
				detail{Label: "Address", Value: app.GetUrl(), Mono: true, Copy: true},
				detail{Label: "Mesh IPv6", Value: app.GetIp(), Mono: true, Copy: true},
				detail{Label: "Desired", Value: capitalize(app.GetDesiredStatus())},
				detail{Label: "Reported", Value: capitalize(app.GetRuntimeStatus())},
				detail{Label: "Web port", Value: map[bool]string{true: "", false: strconv.Itoa(int(app.GetWebPort()))}[app.GetWebPort() == 0], Mono: true},
				detail{Label: "Machine", Value: orText(app.GetInstanceName(), "This Mac")},
				detail{Label: "Installer", Value: app.GetInstaller(), Mono: true, Copy: true},
				detail{Label: "Storage", Value: map[bool]string{true: "Persistent volume", false: "Ephemeral"}[app.GetPersistence()]},
				detail{Label: "ID", Value: app.GetId(), Mono: true, Copy: true},
			)
		}),
		ui.AlertDialog{Open: confirmRemove.Get, OnOpenChange: func(open bool, _ base.Reason) { confirmRemove.Set(open) },
			Title: "Remove " + name + "?", Description: "The app stops and is removed from " + orText(app.GetInstanceName(), "this Space") + ".",
			Actions: []ui.AlertAction{
				{Text: "Cancel", Role: core.AlertCancel, TestID: "btn-cancel-remove"},
				{Text: "Remove", Role: core.AlertDestructive, Variant: ui.ButtonDanger, TestID: "btn-confirm-remove", OnPress: func() {
					m.Press(action{Key: "btn-remove", Label: "Remove"}, act(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
						if _, err := api.RemoveApp(ctx, &pbApic.RemoveAppRequest{Name: name}); err != nil {
							return err
						}
						m.post(func() { m.SelectedApp.Set("") })
						return nil
					}))
				}},
			}},
	}}
}

// installSheet creates an app (Always-on container on a machine, or On-this-device local app).
func installSheet(m *Model) core.Node {
	return core.Show{When: m.InstallOpen.Get, Then: func(cx *core.Scope) core.Node {
		name := core.NewSignal(cx, "")
		mode := core.NewSignal(cx, "always_on")
		installer := core.NewSignal(cx, "")
		machine := core.NewSignal(cx, "")
		persistent := core.NewSignal(cx, true)
		port := core.NewSignal(cx, "")
		closeSheet := func() { m.InstallOpen.Set(false) }
		ready := func() bool {
			if nonEmpty(name.Get()) == "" || nonEmpty(installer.Get()) == "" {
				return false
			}
			if mode.Get() != "on_device" && machine.Get() == "" {
				return false
			}
			return true
		}
		install := func() {
			req := &pbApic.CreateAppRequest{
				Name:        nonEmpty(name.Get()),
				InstallerId: nonEmpty(installer.Get()),
				InstanceId:  machine.Get(),
				Persistence: persistent.Get(),
				SpaceId:     m.EffectiveSpaceID(),
				AppMode:     mode.Get(),
			}
			if mode.Get() == "on_device" {
				req.InstanceId = ""
			}
			if p := nonEmpty(port.Get()); p != "" {
				n, err := strconv.Atoi(p)
				if err != nil {
					n = -1
				}
				req.WebPort = int32(n)
			}
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				if _, err := api.CreateApp(ctx, req); err != nil {
					return err
				}
				m.post(func() {
					m.InstallOpen.Set(false)
					m.SelectedApp.Set(req.Name)
					m.AppsTab.Set("installed")
				})
				return m.refreshApps(ctx, api)
			})
		}
		return ui.Dialog{Open: m.InstallOpen.Get, OnOpenChange: func(open bool, _ base.Reason) { m.InstallOpen.Set(open) }, TestID: "install-sheet",
			Title: "Install an app", Description: "Deploy an Always-on container on a machine or register a local On-this-device app.",
			Style: core.Style{Width: core.Pt(500)},
			Children: []core.Node{core.View{Style: core.Style{Gap: 14}, Children: []core.Node{
				core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
					caption(cx, func() string { return "App mode" }),
					segmented([]kv{{"always_on", "Always-on"}, {"always_on_plus_app", "Always-on + App"}, {"on_device", "On this device"}}, mode, nil, nil),
				}},
				field(cx, "Name", name, 0),
				core.View{Style: core.Style{Direction: core.Row, Gap: 10}, Children: []core.Node{
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
						field(cx, "Installer", installer, 0, func(in *ui.Input) { in.Placeholder = "docker.io/library/nginx:latest" }),
					}},
					field(cx, "Web port", port, 96, func(in *ui.Input) { in.Placeholder = "80" }),
				}},
				core.Show{When: func() bool { return mode.Get() != "on_device" }, Then: func(cx *core.Scope) core.Node {
					return core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
						caption(cx, func() string { return "Machine" }),
						ui.Select[string]{TestID: "select-machine", Value: machine.Get, OnChange: machine.Set, Placeholder: "Choose a machine",
							OptionsFunc: func() []ui.Option[string] {
								var options []ui.Option[string]
								for _, inst := range m.Instances.Get() {
									options = append(options, ui.Option[string]{Value: inst.GetName(), Label: inst.GetName() + " · " + orText(inst.GetLocation(), inst.GetCloudType())})
								}
								return options
							}},
						core.Show{When: func() bool { return len(m.Instances.Get()) == 0 }, Then: func(cx *core.Scope) core.Node {
							return caption(cx, func() string { return "No machines yet. Add one under Machines & Mesh, or switch mode to On this device." })
						}},
					}}
				}},
				core.View{Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter}, Children: []core.Node{
					ui.Switch{Checked: persistent.Get, OnChange: persistent.Set, Label: "Persistent storage"},
					core.Text{Content: "Keep data on a persistent volume"},
				}},
			}}},
			Footer: []core.Node{
				button(m, "Cancel", ui.ButtonGhost, nil, closeSheet),
				button(m, "Install", ui.ButtonPrimary, func() bool { return !ready() }, install),
			},
		}
	}}
}
