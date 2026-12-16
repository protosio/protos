package main

import (
	"context"
	"fmt"
	"log"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// installTray puts Protos in the menu bar: what people do every day (open an
// app, route traffic through a machine, see what runs) without the window.
func installTray(cx *core.Scope, m *Model) {
	prefs := newAppPrefs(cx)
	m.prefs = prefs
	panel := desktop.OpenPanel(cx, desktop.PanelOptions{Width: 320, Height: 460, HideOnBlur: true},
		func(cx *core.Scope) core.Node {
			cx.SetTheme(protosTheme())
			return trayPanel(cx, m)
		})
	showMain := func() {
		panel.Hide()
		if w := desktop.MainWindow(cx); w != nil {
			w.Show()
			w.Focus()
		}
	}
	m.showMain = showMain
	// Opened at login, Protos waits in the menu bar instead of opening its window.
	if desktop.LaunchedAtLogin(cx) {
		if w := desktop.MainWindow(cx); w != nil {
			w.Hide()
		}
	}
	desktop.NewTray(cx, desktop.TrayOptions{
		Tooltip: "Protos",
		Width:   26,
		View:    func(cx *core.Scope) core.Node { return trayIcon(cx, m) },
		Panel:   panel,
		Menu: func() []desktop.MenuItem {
			items := []desktop.MenuItem{{Label: "Open Protos", OnSelect: showMain}, {Separator: true}}
			for _, app := range m.Apps.Get() {
				if url := app.GetUrl(); url != "" {
					items = append(items, desktop.MenuItem{Label: "Open " + app.GetName(), OnSelect: func() { cx.OpenURL(url, nil) }})
				}
			}
			return append(items, desktop.MenuItem{Separator: true},
				desktop.MenuItem{Label: "Show in Dock", Checked: prefs.dock.Get(), OnSelect: func() { prefs.setDockVisible(!prefs.dock.Get()) }},
				desktop.MenuItem{Label: "Open at Login", Checked: prefs.atLogin.Get(), OnSelect: func() { prefs.setAtLogin(!prefs.atLogin.Get()) }},
				desktop.MenuItem{Separator: true},
				desktop.MenuItem{Label: "Quit Protos", Role: desktop.MenuQuit})
		},
	})
}

// trayIcon is a globe in the menu bar's colours, with a dot while something
// needs attention.
func trayIcon(cx *core.Scope, m *Model) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Height: core.Pct(100), Gap: 2}, Children: []core.Node{
		core.Icon{SVG: lucide.Globe(), StyleFunc: func() core.Style {
			c := core.RGB(0x000000)
			if cx.Dark() {
				c = core.RGB(0xffffff)
			}
			return core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: c}
		}},
		core.Show{When: func() bool {
			return m.Daemon.Get() != DaemonRunning || m.Overview.Get().GetTasksRunning() > 0 || m.Overview.Get().GetPendingApprovals() > 0
		}, Then: func(cx *core.Scope) core.Node {
			return core.View{StyleFunc: func() core.Style {
				c := cx.Palette().Accent
				if m.Daemon.Get() == DaemonFailed {
					c = cx.Palette().Danger
				}
				return core.Style{Width: core.Pt(5), Height: core.Pt(5), CornerRadius: 2.5, Background: c, AlignSelf: core.AlignStart, Margin: core.Edges{Top: 5}}
			}}
		}},
	}}
}

// trayPanel shows under the menu bar icon.
func trayPanel(cx *core.Scope, m *Model) core.Node {
	colors := ui.ColorsOf(cx)
	setExit := func(machine string) {
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if machine == "" {
				if _, err := api.ClearExitRoute(ctx, &pbApic.ClearExitRouteRequest{}); err != nil {
					return err
				}
			} else if _, err := api.SetExitRoute(ctx, &pbApic.SetExitRouteRequest{Instance: machine}); err != nil {
				return err
			}
			return m.refreshHome(ctx, api)
		})
	}
	return core.View{TestID: "tray-panel", StyleFunc: func() core.Style {
		return core.Style{FlexGrow: 1, Background: colors.Background(), Padding: core.All(12), Gap: 12}
	}, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			o := m.Overview.Get()
			unsynced := 0
			for _, mc := range o.GetMachines() {
				if !mc.GetSyncRouted() && !mc.GetLocal() {
					unsynced++
				}
			}
			state, t := fmt.Sprintf("Continuity %d/100 · Epoch %d", o.GetResilienceScore(), o.GetEpochSeq()), toneOK
			switch {
			case m.Daemon.Get() != DaemonRunning:
				state, t = "The Protos core is not running", toneBad
			case unsynced > 0:
				state, t = fmt.Sprintf("%d of %d machines catching up", unsynced, len(o.GetMachines())), toneWarn
			}
			spaceLabel := orText(o.GetOrganisationName(), "Protos")
			if sp := m.ActiveSpace(); sp != nil {
				spaceLabel = sp.GetName()
			}
			return core.View{Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter}, Children: []core.Node{
				monogram(spaceLabel, 30),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
					strong(func() string { return spaceLabel }),
					dotLabel(cx, func() tone { return t }, func() string { return state }),
				}},
			}}
		}),
		core.Show{When: func() bool { return m.Overview.Get().GetPendingApprovals() > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.Button{
				TextFunc: func() string { return fmt.Sprintf("Review %d pending approval", m.Overview.Get().GetPendingApprovals()) },
				Icon:     lucide.ShieldCheck, Variant: ui.ButtonPrimary, Style: core.Style{Width: core.Pct(100)},
				OnPress: func() {
					m.Select(SectionChat)
					if m.showMain != nil {
						m.showMain()
					}
				},
			}
		}},
		hairline(cx),
		label(cx, "Apps"),
		ui.ScrollView{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				apps := m.Apps.Get()
				if len(apps) == 0 {
					return caption(cx, func() string { return "No apps yet." })
				}
				rows := make([]core.Node, 0, len(apps))
				for _, app := range apps {
					app := app
					rows = append(rows, listRow{Label: "Open " + app.GetName(), OnPress: func() {
						if url := app.GetUrl(); url != "" {
							cx.OpenURL(url, nil)
						}
					}, Children: []core.Node{
						monogram(app.GetName(), 24),
						core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{strong(func() string { return app.GetName() })}},
						dot(cx, func() tone { return toneOf(appState(app)) }),
						caption(cx, func() string { return app.GetInstanceName() }),
					}})
				}
				return core.View{Style: core.Style{Gap: 0}, Children: rows}
			}),
		}},
		hairline(cx),
		core.Dynamic(func(cx *core.Scope) core.Node {
			o := m.Overview.Get()
			var exits []*pbApic.OverviewMachine
			for _, mc := range o.GetMachines() {
				if mc.GetExitCapable() {
					exits = append(exits, mc)
				}
			}
			if len(exits) == 0 {
				return caption(cx, func() string { return "Add a machine with a public IP to route your traffic through it." })
			}
			current := o.GetExitRouteMachine()
			options := []ui.Option[string]{}
			for _, mc := range exits {
				options = append(options, ui.Option[string]{Value: mc.GetName(), Label: joinNonEmpty(" · ", mc.GetName(), mc.GetLocation())})
			}
			chosen := core.NewSignal(cx, orText(current, exits[0].GetName()))
			return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{
					core.View{Style: core.Style{FlexGrow: 1, Gap: 2}, Children: []core.Node{
						strong(func() string { return "Route traffic through" }),
						caption(cx, func() string {
							if current == "" {
								return "Off: traffic leaves from this Mac"
							}
							return "On: traffic leaves from " + current
						}),
					}},
					ui.Switch{Label: "Exit route", TestID: "tray-exit", Checked: func() bool { return current != "" },
						OnChange: func(on bool) {
							if on {
								setExit(chosen.Get())
							} else {
								setExit("")
							}
						}},
				}},
				ui.Select[string]{Value: chosen.Get, Options: options, OnChange: func(v string) {
					chosen.Set(v)
					if current != "" && v != current {
						setExit(v)
					}
				}},
			}}
		}),
		core.Show{When: func() bool { return m.Overview.Get().GetTasksRunning() > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
				ui.Spinner{Size: 14, Label: "Running"},
				caption(cx, func() string { return fmt.Sprintf("%d tasks running", m.Overview.Get().GetTasksRunning()) }),
			}}
		}},
		hairline(cx),
		core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
			ui.Switch{Label: "Show in Dock", TestID: "tray-dock", Checked: m.prefs.dock.Get, OnChange: m.prefs.setDockVisible},
			core.View{Style: core.Style{FlexGrow: 1}, Children: []core.Node{caption(cx, func() string { return "In the Dock" })}},
			ui.Switch{Label: "Open at login", TestID: "tray-login", Checked: m.prefs.atLogin.Get, OnChange: m.prefs.setAtLogin},
			caption(cx, func() string { return "At login" }),
		}},
		ui.Button{Text: "Open Protos", Variant: ui.ButtonOutline, Style: core.Style{Width: core.Pct(100)}, OnPress: func() {
			if m.showMain != nil {
				m.showMain()
			}
		}},
	}}
}

// appPrefs are this Mac's own settings for the app itself, not the
// organisation's: whether it shows in the Dock (remembered here) and whether
// macOS opens it at login (the system keeps that).
type appPrefs struct {
	cx      *core.Scope
	dock    *core.Persisted[bool]
	atLogin *core.Signal[bool]
}

func newAppPrefs(cx *core.Scope) *appPrefs {
	p := &appPrefs{cx: cx, dock: core.NewPersisted(cx, "show-in-dock", true, core.PersistOptions{}), atLogin: core.NewSignal(cx, false)}
	cx.Effect(func() { desktop.SetDockVisible(cx, p.dock.Get()) })
	desktop.LaunchAtLogin(cx, func(on bool) { p.atLogin.Set(on) })
	return p
}

func (p *appPrefs) setDockVisible(on bool) {
	if err := p.dock.Set(on); err != nil {
		log.Printf("remember the Dock setting: %v", err)
	}
}

func (p *appPrefs) setAtLogin(on bool) {
	desktop.SetLaunchAtLogin(p.cx, on)
	p.atLogin.Set(on)
}
