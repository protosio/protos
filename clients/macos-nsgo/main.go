// Command protos-macos is the Protos Sovereign Meta OS client on NSGo. It links
// the Go core in-process and builds with CGO_ENABLED=0, acting as a thin shell
// over Protos core APIC RPCs (Swarmion + SwarmFS + Vault + Chat + Continuity).
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

func main() { nsgo.Run(Root, nsgo.WindowSize(1280, 820)) }

func Root(cx *core.Scope) core.Node {
	cx.SetTheme(protosTheme())
	ctx, cancel := context.WithCancel(context.Background())
	m := NewModel(cx, ctx)
	m.Start()
	if os.Getenv("PROTOS_NO_TRAY") == "" {
		installTray(cx, m)
	}

	cx.Cleanup(func() {
		cancel()
		_ = m.Stop()
	})
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		select {
		case <-signals:
			cx.Post(func() { desktop.RequestQuit(cx) })
		case <-ctx.Done():
		}
	}()
	desktop.OnQuitRequest(cx, func(q *desktop.QuitRequest) {
		done := q.Defer()
		cancel()
		go func() {
			_ = m.Stop()
			done(true)
		}()
	})

	colors := ui.ColorsOf(cx)
	return core.View{Style: core.Style{Width: core.Pct(100), Height: core.Pct(100)}, StyleFunc: func() core.Style { return core.Style{Background: colors.Background()} }, Children: []core.Node{
		core.Show{When: m.NeedsInit.Get, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
				headerBar(cx, m, func() string { return "Set up Protos" }),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{initializationView(cx, m)}},
			}}
		}, Else: func(cx *core.Scope) core.Node { return shell(cx, m) }},
		ui.Toasts{Toaster: m.Toasts, Placement: ui.ToastBottomEnd, CloseLabel: "Dismiss", TestID: "toasts"},
	}}
}

func shell(cx *core.Scope, m *Model) core.Node {
	colors := ui.ColorsOf(cx)
	open := core.NewSignal(cx, true)
	selected := func() string { return string(m.Section.Get()) }
	item := func(section Section) ui.SidebarItem {
		return ui.SidebarItem{ID: string(section), Text: section.Label(), Icon: sectionIcon(section), TestID: "nav-" + string(section),
			Content: sidebarContent(cx, m, section)}
	}
	sections := func() []ui.SidebarSection {
		everyday := make([]ui.SidebarItem, 0, len(mainSections))
		for _, section := range mainSections {
			everyday = append(everyday, item(section))
		}
		compute := make([]ui.SidebarItem, 0, len(computeSections))
		for _, section := range computeSections {
			compute = append(compute, item(section))
		}
		inspector := make([]ui.SidebarItem, 0, len(inspectorSections))
		for _, section := range inspectorSections {
			inspector = append(inspector, item(section))
		}
		return []ui.SidebarSection{
			{Title: "", Items: everyday},
			{Title: "Compute & State", Items: compute},
			{
				Title:        "System Inspector",
				Items:        inspector,
				Collapsible:  true,
				Open:         m.InspectorOpen.Get,
				OnOpenChange: m.InspectorOpen.Set,
				TestID:       "nav-inspector",
			},
		}
	}
	connection := func() string {
		switch m.Daemon.Get() {
		case DaemonRunning:
			epoch := m.Overview.Get().GetEpochSeq()
			if n := len(m.Instances.Get()); n > 0 {
				return fmt.Sprintf("Synced · Epoch %d · %d machines", epoch, n)
			}
			return fmt.Sprintf("Synced · Epoch %d", epoch)
		case DaemonFailed:
			return "Core stopped"
		}
		return "Starting core…"
	}
	connectionTone := func() tone {
		switch m.Daemon.Get() {
		case DaemonRunning:
			return toneOK
		case DaemonFailed:
			return toneBad
		}
		return toneBusy
	}
	cx.OnKey("mod+k", func() { m.PaletteOpen.Set(true) })
	cx.OnKey("mod+r", func() { m.Run(m.refreshAll) })
	return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		ui.SidebarShell{Variant: ui.SidebarShellInset, Open: open.Get, OnOpenChange: open.Set,
			ToggleLabel: "Toggle sidebar", ResizeLabel: "Resize sidebar", DefaultWidth: 238,
			Sidebar: []core.Node{
				spaceSwitcher(cx, m),
				ui.Sidebar{TestID: "sidebar", SectionsFunc: sections, Selected: selected,
					OnSelect: func(id string) { m.Select(Section(id)) }},
			},
			SidebarActions: []core.Node{
				ui.IconButton{Icon: lucide.RefreshCw, Label: "Refresh", TestID: "btn-refresh", Variant: ui.IconButtonGhost,
					Disabled: func() bool { return m.Pending("btn-refresh") },
					OnPress:  func() { m.Press(action{Key: "btn-refresh", Label: "Refresh"}, func() { m.Run(m.refreshAll) }) }},
			},
			SidebarFooter: []core.Node{core.View{
				TestID: "connection", Role: core.RoleButton, Label: "Open History",
				OnPress: func(core.PressEvent) { m.Select(SectionHistory) },
				Style:   core.Style{Padding: core.Symmetric(10, 12)},
				Children: []core.Node{
					dotLabel(cx, connectionTone, connection),
				},
			}},
			Header: []core.Node{core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12, FlexGrow: 1}, Children: []core.Node{
				headerTitle(m, func() string { return m.Section.Get().Label() }),
				core.Show{When: func() bool { return m.ActiveSpace() != nil }, Then: func(cx *core.Scope) core.Node {
					return core.View{StyleFunc: func() core.Style {
						return core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6, Padding: core.Symmetric(3, 9), CornerRadius: 11, BorderWidth: 1, BorderColor: colors.Line(), Background: colors.Inset()}
					}, Children: []core.Node{
						colorDot(func() core.Color {
							if sp := m.ActiveSpace(); sp != nil {
								return parseHexColor(sp.GetColor(), cx.Palette().Success)
							}
							return cx.Palette().Accent
						}, 7),
						caption(cx, func() string {
							if sp := m.ActiveSpace(); sp != nil {
								return sp.GetName()
							}
							return "All Spaces"
						}),
					}}
				}},
				core.View{Style: core.Style{FlexGrow: 1}},
				core.Show{When: func() bool { return m.Overview.Get().GetPendingApprovals() > 0 }, Then: func(cx *core.Scope) core.Node {
					return ui.Button{
						TestID: "btn-pending-approvals", Variant: ui.ButtonOutline, Icon: lucide.ShieldCheck,
						TextFunc: func() string {
							return fmt.Sprintf("%d approval", m.Overview.Get().GetPendingApprovals())
						},
						OnPress: func() { m.Select(SectionChat) },
					}
				}},
				activityButton(cx, m),
				searchField(cx, m),
			}}},
			Content: []core.Node{core.View{StyleFunc: func() core.Style {
				return core.Style{FlexGrow: 1, FlexShrink: 1, Height: core.Pct(100), MinHeight: core.Pt(0), Background: colors.Background()}
			}, Children: []core.Node{
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{sectionBody(m)}},
			}}},
		},
		commandPalette(m),
		createSpaceSheet(m),
	}}
}

func searchField(cx *core.Scope, m *Model) core.Node {
	colors := ui.ColorsOf(cx)
	hover := core.NewSignal(cx, false)
	return core.View{TestID: "search", Role: core.RoleButton, Label: "Search and run commands",
		OnPress:      func(core.PressEvent) { m.PaletteOpen.Set(true) },
		OnMouseEnter: func(core.MouseEvent) { hover.Set(true) },
		OnMouseLeave: func(core.MouseEvent) { hover.Set(false) },
		StyleFunc: func() core.Style {
			border := colors.Line()
			if hover.Get() {
				border = colors.Border()
			}
			return core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Width: core.Pt(250), Height: core.Pt(30),
				Padding: core.Symmetric(0, 10), CornerRadius: 8, Background: colors.Inset(), BorderWidth: 1, BorderColor: border, Color: colors.Faint()}
		}, Children: []core.Node{
			core.Icon{SVG: lucide.Search(), Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)}},
			core.View{Style: core.Style{FlexGrow: 1}, Children: []core.Node{
				core.Text{Content: "Ask, switch Space, or jump", MaxLines: 1, StyleFunc: func() core.Style { return core.Style{Color: colors.Faint()} }},
			}},
			core.Text{Content: "⌘K", StyleFunc: func() core.Style { return monoStyle().Merge(core.Style{Color: colors.Faint()}) }},
		}}
}

func sectionIcon(section Section) func() *core.SVG {
	switch section {
	case SectionHome:
		return lucide.House
	case SectionChat:
		return lucide.MessageSquare
	case SectionApps:
		return lucide.LayoutGrid
	case SectionFiles:
		return lucide.Folder
	case SectionPeople:
		return lucide.Users
	case SectionMachines:
		return lucide.Server
	case SectionContinuity:
		return lucide.ShieldCheck
	case SectionHistory:
		return lucide.GitBranch
	case SectionActivity:
		return lucide.Activity
	case SectionReleases:
		return lucide.Tag
	case SectionDiagnostics:
		return lucide.Stethoscope
	}
	return nil
}

func headerTitle(m *Model, title func() string) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter}, Children: []core.Node{
		core.Text{ContentFunc: title, TestID: "title", Style: core.Style{FontWeight: core.FontWeightSemibold}},
		core.Show{When: m.IsBusy, Then: func(*core.Scope) core.Node { return ui.Spinner{Size: 16, Label: "Working"} }},
	}}
}

func headerBar(cx *core.Scope, m *Model, title func() string) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{Style: core.Style{Padding: core.Edges{Top: 14, Bottom: 14, Left: 88, Right: 24}, Borders: core.Edges{Bottom: 1}, BorderColor: colors.Border()},
		Children: []core.Node{headerTitle(m, title)}}
}

func sectionBody(m *Model) core.Node {
	views := map[Section]func(*core.Scope, *Model) core.Node{
		SectionHome:        homeView,
		SectionChat:        chatView,
		SectionApps:        appsView,
		SectionFiles:       filesView,
		SectionPeople:      peopleView,
		SectionMachines:    machinesView,
		SectionContinuity:  continuityView,
		SectionHistory:     historyView,
		SectionActivity:    tasksView,
		SectionReleases:    releasesView,
		SectionDiagnostics: statusView,
	}
	nodes := make([]core.Node, 0, len(allSections))
	for _, section := range allSections {
		section, view := section, views[section]
		nodes = append(nodes, core.Show{When: func() bool { return m.Section.Get() == section }, Then: func(cx *core.Scope) core.Node {
			return core.View{TestID: "section-" + string(section), Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{view(cx, m)}}
		}})
	}
	return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: nodes}
}
