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

// appsView lists apps beside an inspector that starts, stops, removes and
// shows the logs of the selected one. Install opens a sheet.
func appsView(cx *core.Scope, m *Model) core.Node {
	filter := core.NewSignal(cx, "all")
	visible := func() []*pbApic.App {
		var out []*pbApic.App
		for _, app := range m.Apps.Get() {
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

	list := core.Dynamic(func(cx *core.Scope) core.Node {
		apps := visible()
		if len(apps) == 0 {
			if len(m.Apps.Get()) == 0 {
				return emptyState(cx, lucide.LayoutGrid, "No apps yet", "Install an app from an installer image. It runs on one of your machines and is reachable over the mesh.",
					button(m, "Install app", ui.ButtonPrimary, nil, func() { m.InstallOpen.Set(true) }))
			}
			return emptyState(cx, lucide.LayoutGrid, "No apps match", "Change the filter to see the other apps.")
		}
		rows := make([]core.Node, 0, len(apps))
		for _, app := range apps {
			app := app
			name := app.GetName()
			rows = append(rows, listRow{TestID: "app-" + name, Label: name,
				Selected: func() bool { return m.SelectedApp.Get() == name },
				OnPress:  func() { m.SelectedApp.Set(name) },
				Children: []core.Node{
					monogram(name, 34),
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
						strong(func() string { return name }),
						caption(cx, func() string { return appSubtitle(app) }),
					}},
					chip(cx, lucide.Server, func() string { return orText(app.GetInstanceName(), "unplaced") }),
					statusBadgeOf(func() string { return appState(app) }),
				}})
		}
		return core.View{TestID: "app-list", Style: core.Style{Gap: 2}, Children: rows}
	})

	return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 14, Left: 20, Right: 20, Bottom: 8}}, Children: []core.Node{
			toolbarRow([]core.Node{segmented([]kv{{"all", "All"}, {"running", "Running"}, {"stopped", "Stopped"}}, filter, nil, nil)},
				button(m, "Install app", ui.ButtonPrimary, nil, func() { m.InstallOpen.Set(true) })),
		}},
		split(cx, ui.ScrollView{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
			core.View{TestID: "apps", Style: core.Style{Padding: core.Symmetric(6, 12)}, Children: []core.Node{list}},
		}}, core.Dynamic(func(cx *core.Scope) core.Node {
			app := selected()
			if app == nil {
				return emptyState(cx, lucide.MousePointerClick, "Select an app", "Its status, address and logs show here.")
			}
			return appInspector(cx, m, app)
		}), 360),
		installSheet(m),
	}}
}

func appSubtitle(app *pbApic.App) string {
	parts := []string{orText(app.GetInstaller(), "no installer")}
	if app.GetPersistence() {
		parts = append(parts, "persistent")
	}
	return strings.Join(parts, " · ")
}

// appInspector shows one app: its actions, details and logs.
func appInspector(cx *core.Scope, m *Model, app *pbApic.App) core.Node {
	name := app.GetName()
	tab := core.NewSignal(cx, "overview")
	logs := core.NewSignal(cx, "")
	confirmRemove := core.NewSignal(cx, false)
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
			text := strings.ToValidUTF8(string(resp.GetLogs()), "�")
			m.post(func() { logs.Set(orText(text, "No log output yet.")) })
			return nil
		})
	}
	// The toggle follows what the organisation asked for, so a starting app
	// offers Stop and a stopping one offers Start.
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

	return core.View{TestID: "app-inspector", Style: core.Style{Gap: 16}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter}, Children: []core.Node{
			monogram(name, 44),
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 3}, Children: []core.Node{
				title(func() string { return name }),
				dotLabel(cx, func() tone { return toneOf(appState(app)) }, func() string {
					return orText(humanize(appState(app)), "Unknown") + " on " + orText(app.GetInstanceName(), "no machine")
				}),
			}},
		}},
		core.View{Style: core.Style{Direction: core.Row}, Children: []core.Node{
			core.View{Style: core.Style{FlexGrow: 1}, Children: []core.Node{openButton(cx, app, false)}},
		}},
		card{TestID: "reachability", Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter, Padding: core.Symmetric(10, 12)}, Children: []core.Node{
			core.View{StyleFunc: func() core.Style {
				c := cx.Palette().Success
				if !app.GetReachable() {
					c = cx.Palette().Warning
				}
				return core.Style{Color: c}
			}, Children: []core.Node{core.Icon{SVG: map[bool]*core.SVG{true: lucide.CircleCheck(), false: lucide.TriangleAlert()}[app.GetReachable()],
				Style: core.Style{Width: core.Pt(18), Height: core.Pt(18)}}}},
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
				strong(func() string {
					if app.GetReachable() {
						return "Reachable from this Mac"
					}
					return "Not reachable from this Mac"
				}),
				caption(cx, func() string { return orText(app.GetReachability(), "Unknown") }),
			}},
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
		}, Options: []ui.Option[string]{{Value: "overview", Label: "Overview"}, {Value: "logs", Label: "Logs"}}, TestID: "app-tabs"},
		core.Show{When: func() bool { return tab.Get() == "overview" }, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{Gap: 16}, Children: []core.Node{
				details(cx,
					detail{Label: "Address", Value: app.GetUrl(), Mono: true, Copy: true},
					detail{Label: "Mesh IP", Value: app.GetIp(), Mono: true, Copy: true},
					detail{Label: "Desired", Value: capitalize(app.GetDesiredStatus())},
					detail{Label: "Reported", Value: capitalize(app.GetRuntimeStatus())},
					detail{Label: "Web port", Value: map[bool]string{true: "", false: strconv.Itoa(int(app.GetWebPort()))}[app.GetWebPort() == 0], Mono: true},
					detail{Label: "Machine", Value: app.GetInstanceName()},
					detail{Label: "Installer", Value: app.GetInstaller(), Mono: true, Copy: true},
					detail{Label: "Version", Value: app.GetVersion()},
					detail{Label: "Storage", Value: map[bool]string{true: "Persistent volume", false: "Ephemeral"}[app.GetPersistence()]},
					detail{Label: "ID", Value: app.GetId(), Mono: true, Copy: true},
				),
			}}
		}, Else: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, Gap: 8}, Children: []core.Node{
					button(m, "Logs", ui.ButtonOutline, nil, loadLogs),
					button(m, "Copy", ui.ButtonGhost, func() bool { return logs.Get() == "" }, func() { cx.SetClipboard(logs.Get()) }),
				}},
				monoPane(cx, func() string { return orText(logs.Get(), "Loading logs…") }, 260),
			}}
		}},
		ui.AlertDialog{Open: confirmRemove.Get, OnOpenChange: func(open bool, _ base.Reason) { confirmRemove.Set(open) },
			Title: "Remove " + name + "?", Description: "The app stops and its container is deleted from " + orText(app.GetInstanceName(), "its machine") + ".",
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

// installSheet creates an app on a machine the core lists.
func installSheet(m *Model) core.Node {
	return core.Show{When: m.InstallOpen.Get, Then: func(cx *core.Scope) core.Node {
		name := core.NewSignal(cx, "")
		installer := core.NewSignal(cx, "")
		machine := core.NewSignal(cx, "")
		persistent := core.NewSignal(cx, true)
		port := core.NewSignal(cx, "")
		closeSheet := func() { m.InstallOpen.Set(false) }
		ready := func() bool {
			return nonEmpty(name.Get()) != "" && nonEmpty(installer.Get()) != "" && machine.Get() != ""
		}
		install := func() {
			req := &pbApic.CreateAppRequest{Name: nonEmpty(name.Get()), InstallerId: nonEmpty(installer.Get()), InstanceId: machine.Get(), Persistence: persistent.Get()}
			// The core validates the port; text that isn't a number goes as -1
			// so the core explains it.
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
				})
				return m.refreshApps(ctx, api)
			})
		}
		return ui.Dialog{Open: m.InstallOpen.Get, OnOpenChange: func(open bool, _ base.Reason) { m.InstallOpen.Set(open) }, TestID: "install-sheet",
			Title: "Install an app", Description: "Run a container image on one of your machines.",
			Style: core.Style{Width: core.Pt(480)},
			Children: []core.Node{core.View{Style: core.Style{Gap: 14}, Children: []core.Node{
				field(cx, "Name", name, 0),
				core.View{Style: core.Style{Direction: core.Row, Gap: 10}, Children: []core.Node{
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
						field(cx, "Installer", installer, 0, func(in *ui.Input) { in.Placeholder = "docker.io/library/nginx:latest" }),
					}},
					field(cx, "Web port", port, 96, func(in *ui.Input) { in.Placeholder = "80" }),
				}},
				core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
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
						return caption(cx, func() string { return "No machines yet. Add one under Machines first." })
					}},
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
