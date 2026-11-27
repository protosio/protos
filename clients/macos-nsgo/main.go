// Command protos-macos is the Protos macOS client on NSGo. It links the Go
// core in-process and builds with CGO_ENABLED=0: NSGo reaches AppKit through
// purego, so there is no FFI bridge and no dylib. Its views follow the
// Flutter client's feature for feature.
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

	// Disposing the root (window closed, test ended) stops the core too.
	cx.Cleanup(func() {
		cancel()
		_ = m.Stop()
	})
	// SIGTERM/SIGINT quit through the normal path, which stops the core.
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
		main := make([]ui.SidebarItem, 0, len(mainSections))
		for _, section := range mainSections {
			if section == SectionNetwork && !m.SupportsNetwork() {
				continue
			}
			main = append(main, item(section))
		}
		system := make([]ui.SidebarItem, 0, len(systemSections))
		for _, section := range systemSections {
			system = append(system, item(section))
		}
		return []ui.SidebarSection{{Title: orgTitle(m), Items: main}, {Title: "System", Items: system}}
	}
	connection := func() string {
		switch m.Daemon.Get() {
		case DaemonRunning:
			if n := len(m.Instances.Get()); n > 0 {
				return fmt.Sprintf("Connected · %d machines", n)
			}
			return "Connected"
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
			ToggleLabel: "Toggle sidebar", ResizeLabel: "Resize sidebar", DefaultWidth: 232,
			Sidebar: []core.Node{ui.Sidebar{TestID: "sidebar", SectionsFunc: sections, Selected: selected,
				OnSelect: func(id string) { m.Select(Section(id)) }}},
			SidebarActions: []core.Node{
				ui.IconButton{Icon: lucide.RefreshCw, Label: "Refresh", TestID: "btn-refresh", Variant: ui.IconButtonGhost,
					Disabled: func() bool { return m.Pending("btn-refresh") },
					OnPress:  func() { m.Press(action{Key: "btn-refresh", Label: "Refresh"}, func() { m.Run(m.refreshAll) }) }},
			},
			SidebarFooter: []core.Node{core.View{TestID: "connection", Style: core.Style{Padding: core.Symmetric(10, 12)}, Children: []core.Node{
				dotLabel(cx, connectionTone, connection),
			}}},
			Header: []core.Node{core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12, FlexGrow: 1}, Children: []core.Node{
				headerTitle(m, func() string { return m.Section.Get().Label() }),
				core.View{Style: core.Style{FlexGrow: 1}},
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
	}}
}

// searchField opens the command palette, showing its shortcut.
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
				core.Text{Content: "Open an app, jump anywhere", MaxLines: 1, StyleFunc: func() core.Style { return core.Style{Color: colors.Faint()} }},
			}},
			core.Text{Content: "⌘K", StyleFunc: func() core.Style { return monoStyle().Merge(core.Style{Color: colors.Faint()}) }},
		}}
}

// orgTitle heads the main places with the organisation's name.
func orgTitle(m *Model) string {
	if name := nonEmpty(m.UserInfo.Get().GetOrganisationName()); name != "" {
		return name
	}
	return "Protos"
}

func sectionIcon(section Section) func() *core.SVG {
	switch section {
	case SectionHome:
		return lucide.House
	case SectionApps:
		return lucide.LayoutGrid
	case SectionMachines:
		return lucide.Server
	case SectionPeople:
		return lucide.Users
	case SectionNetwork:
		return lucide.Globe
	case SectionActivity:
		return lucide.Activity
	case SectionSync:
		return lucide.RefreshCw
	case SectionProviders:
		return lucide.Cloud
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
		SectionPeople:      peopleView,
		SectionHome:        homeView,
		SectionApps:        appsView,
		SectionProviders:   provisionersView,
		SectionMachines:    machinesView,
		SectionActivity:    tasksView,
		SectionNetwork:     networkView,
		SectionReleases:    releasesView,
		SectionSync:        dvcView,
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
