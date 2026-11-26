// Command protos-macos is the Protos macOS client on NSGo. It links the Go
// core in-process and builds with CGO_ENABLED=0: NSGo reaches AppKit through
// purego, so there is no FFI bridge and no dylib. Its views follow the
// Flutter client's feature for feature.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
)

func main() { nsgo.Run(Root, nsgo.WindowSize(1280, 820)) }

func Root(cx *core.Scope) core.Node {
	ctx, cancel := context.WithCancel(context.Background())
	m := NewModel(cx, ctx)
	m.Start()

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

	return core.View{Style: core.Style{Width: core.Pct(100), Height: core.Pct(100)}, Children: []core.Node{
		core.Show{When: m.NeedsInit.Get, Then: func(cx *core.Scope) core.Node {
			return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
				headerBar(cx, m, func() string { return "Set up Protos" }),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{initializationView(cx, m)}},
				messageBar(m),
			}}
		}, Else: func(cx *core.Scope) core.Node { return shell(cx, m) }},
	}}
}

func shell(cx *core.Scope, m *Model) core.Node {
	colors := ui.ColorsOf(cx)
	open := core.NewSignal(cx, true)
	selected := func() string { return string(m.Section.Get()) }
	sections := func() []ui.SidebarSection {
		items := make([]ui.SidebarItem, 0, len(allSections))
		for _, section := range allSections {
			if section == SectionNetwork && !m.SupportsNetwork() {
				continue
			}
			items = append(items, ui.SidebarItem{ID: string(section), Text: section.Label(), TestID: "nav-" + string(section)})
		}
		return []ui.SidebarSection{{Title: "Protos", Items: items}}
	}
	connection := func() string {
		switch m.Daemon.Get() {
		case DaemonRunning:
			return "● Connected"
		case DaemonFailed:
			return "● Disconnected"
		}
		return "● Connecting"
	}
	connectionColor := func() core.Color {
		if m.Daemon.Get() == DaemonRunning {
			return cx.Palette().Success
		}
		return cx.Palette().Danger
	}
	return ui.SidebarShell{Variant: ui.SidebarShellInset, Open: open.Get, OnOpenChange: open.Set,
		ToggleLabel: "Toggle sidebar", ResizeLabel: "Resize sidebar", DefaultWidth: 232,
		Sidebar: []core.Node{ui.Sidebar{TestID: "sidebar", SectionsFunc: sections, Selected: selected,
			OnSelect: func(id string) { m.Select(Section(id)) }}},
		SidebarActions: []core.Node{
			button("Refresh", ui.ButtonGhost, m.IsBusy, func() { m.Run(m.refreshAll) }),
		},
		SidebarFooter: []core.Node{core.Text{ContentFunc: connection, TestID: "connection",
			StyleFunc: func() core.Style {
				return ui.TypeCaption.Merge(core.Style{Color: connectionColor(), Padding: core.All(12), FontWeight: core.FontWeightSemibold})
			}}},
		Header: []core.Node{headerTitle(m, func() string { return m.Section.Get().Label() })},
		Content: []core.Node{core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, Height: core.Pct(100), MinHeight: core.Pt(0), Background: colors.Background()}, Children: []core.Node{
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{sectionBody(m)}},
			messageBar(m),
		}}},
	}
}

func headerTitle(m *Model, title func() string) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter}, Children: []core.Node{
		core.Text{ContentFunc: title, TestID: "title", Style: core.Style{FontWeight: core.FontWeightSemibold}},
		core.Show{When: m.IsBusy, Then: func(*core.Scope) core.Node { return ui.Spinner{Size: 16, Label: "Working"} }},
	}}
}

func headerBar(cx *core.Scope, m *Model, title func() string) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{Style: core.Style{Padding: core.Symmetric(14, 24), Borders: core.Edges{Bottom: 1}, BorderColor: colors.Border()},
		Children: []core.Node{headerTitle(m, title)}}
}

func sectionBody(m *Model) core.Node {
	views := map[Section]func(*core.Scope, *Model) core.Node{
		SectionOverview:     overviewView,
		SectionApps:         appsView,
		SectionProvisioners: provisionersView,
		SectionInstances:    instancesView,
		SectionTasks:        tasksView,
		SectionNetwork:      networkView,
		SectionReleases:     releasesView,
		SectionDvc:          dvcView,
		SectionStatus:       statusView,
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
