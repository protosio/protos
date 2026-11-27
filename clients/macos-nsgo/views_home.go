package main

import (
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/flow"
	pbApic "github.com/protosio/protos/apic/proto"
)

// homeView answers the two everyday questions first: is my mesh healthy, and
// how do I open my apps. A new organisation sees its first steps instead.
func homeView(cx *core.Scope, m *Model) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		o := m.Overview.Get()
		if o == nil {
			return core.View{Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, Children: []core.Node{
				ui.Spinner{Size: 22, Label: "Loading your mesh"},
			}}
		}
		children := []core.Node{}
		if len(o.GetMachines()) == 0 || len(o.GetApps()) == 0 {
			children = append(children, gettingStarted(cx, m, o))
		}
		if len(o.GetMachines()) > 0 {
			children = append(children, meshCard(cx, m, o))
		}
		children = append(children, launcher(cx, m, o), activityStrip(cx, m))
		return scrollBody(20, children...)
	})
}

// gettingStarted lists the steps from a new organisation to an app people
// use, ticking those already done.
func gettingStarted(cx *core.Scope, m *Model, o *pbApic.Overview) core.Node {
	type step struct {
		title, detail, action string
		done                  bool
		do                    func()
	}
	steps := []step{
		{"Add a provider", "A cloud account or this Mac, where machines are created.", "Add provider", len(m.Provisioners.Get()) > 0,
			func() { m.Select(SectionProviders); m.ProviderOpen.Set(true) }},
		{"Add a machine", "Machines run your apps and keep each other in sync.", "Add machine", len(o.GetMachines()) > 0,
			func() { m.Select(SectionMachines); m.DeployOpen.Set(true) }},
		{"Install an app", "Run a container image on one of your machines.", "Install app", len(o.GetApps()) > 0,
			func() { m.Select(SectionApps); m.InstallOpen.Set(true) }},
		{"Invite someone", "Family or teammates join from their own devices.", "Invite", o.GetDevicesTotal() > 1,
			func() { m.Select(SectionPeople) }},
	}
	next := -1
	for i, s := range steps {
		if !s.done {
			next = i
			break
		}
	}
	rows := make([]core.Node, 0, len(steps)*2)
	for i, s := range steps {
		s, i := s, i
		if i > 0 {
			rows = append(rows, hairline(cx))
		}
		marker := core.View{StyleFunc: func() core.Style {
			p := cx.Palette()
			st := core.Style{Width: core.Pt(24), Height: core.Pt(24), CornerRadius: 12, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, FlexShrink: 0}
			switch {
			case s.done:
				st.Background, st.Color = p.Success, core.RGB(0xffffff)
			case i == next:
				st.BorderWidth, st.BorderColor, st.Color = 1.5, p.Accent, p.Accent
			default:
				st.BorderWidth, st.BorderColor, st.Color = 1, ui.ColorsOf(cx).Border(), ui.ColorsOf(cx).Muted()
			}
			return st
		}, Children: []core.Node{core.Dynamic(func(*core.Scope) core.Node {
			if s.done {
				return core.Icon{SVG: lucide.Check(), Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)}}
			}
			return core.Text{Content: itoa(i + 1), Style: core.Style{FontSize: 12, FontWeight: core.FontWeightSemibold}}
		})}}
		action := core.Node(nil)
		if !s.done {
			variant := ui.ButtonOutline
			if i == next {
				variant = ui.ButtonPrimary
			}
			action = ui.Button{Text: s.action, Variant: variant, TestID: "start-" + strings.ToLower(strings.ReplaceAll(s.action, " ", "-")), OnPress: s.do}
		}
		rows = append(rows, core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter, Padding: core.Symmetric(10, 0)}, Children: []core.Node{
			marker,
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
				strong(func() string { return s.title }),
				caption(cx, func() string { return s.detail }),
			}},
			action,
		}})
	}
	return card{TestID: "getting-started", Style: core.Style{Gap: 4, Padding: core.Symmetric(14, 18)}, Children: append([]core.Node{
		core.Text{Content: "Get started", Style: core.Style{FontSize: 16, FontWeight: core.FontWeightSemibold}},
		caption(cx, func() string { return "From an empty organisation to apps people use." }),
	}, rows...)}
}

// meshCard draws this device and every machine, with lines coloured by sync
// health and the exit route dashed in the accent.
func meshCard(cx *core.Scope, m *Model, o *pbApic.Overview) core.Node {
	colors := ui.ColorsOf(cx)
	machines := o.GetMachines()
	unsynced := 0
	for _, mc := range machines {
		if !mc.GetSyncRouted() && !mc.GetLocal() {
			unsynced++
		}
	}
	data := func() flow.Data {
		p := cx.Palette()
		d := flow.Data{Nodes: []flow.Node{{ID: "this", Label: "This Mac", Width: 150, Height: 50, Content: meshNode(cx, "This Mac", "you", func() tone {
			if o.GetNetworkUp() {
				return toneOK
			}
			return toneWarn
		}, true)}}}
		for _, mc := range machines {
			mc := mc
			d.Nodes = append(d.Nodes, flow.Node{ID: "m:" + mc.GetName(), Label: mc.GetName(), Width: 190, Height: 50,
				Content: meshNode(cx, mc.GetName(), joinNonEmpty(" · ", orText(mc.GetProvider(), mc.GetCloudType()), mc.GetLocation()), func() tone {
					return toneOf(mc.GetAdminApi())
				}, false)})
			edge := flow.Edge{Source: "this", Target: "m:" + mc.GetName(), Color: p.Success.Faded(0.6), Width: 1.5}
			if !mc.GetSyncRouted() && !mc.GetLocal() {
				edge.Color, edge.Label = p.Warning.Faded(0.7), "catching up"
			}
			if mc.GetIsExitRoute() {
				edge.Color, edge.Dashed, edge.Width, edge.Label = p.Accent, true, 2, "exit route"
			}
			d.Edges = append(d.Edges, edge)
		}
		return d
	}
	status := ui.Badge{Text: "All in sync", Variant: ui.BadgeSuccess}
	if unsynced > 0 {
		status = ui.Badge{Text: fmt.Sprintf("%d catching up", unsynced), Variant: ui.BadgeWarn}
	}
	return card{TestID: "mesh", Style: core.Style{Padding: core.All(0), Gap: 0}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Padding: core.Edges{Top: 14, Left: 16, Right: 16}}, Children: []core.Node{
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, Gap: 2}, Children: []core.Node{
				strong(func() string { return "Your mesh" }),
				caption(cx, func() string {
					return fmt.Sprintf("%d machines · %d devices · %d of %d peers routed", len(machines), o.GetDevicesTotal(), o.GetPeersRouted(), o.GetPeersTotal())
				}),
			}},
			status,
		}},
		core.View{StyleFunc: func() core.Style {
			return core.Style{Height: core.Pt(max(140, core.Points(len(machines))*64+24)), Margin: core.Edges{Top: 4}, Background: colors.Raised()}
		}, Children: []core.Node{
			flow.Diagram{Data: data, Direction: func() flow.Direction { return flow.LeftToRight }, NodeGap: 14, RankGap: 120,
				OnSelect: func(id string) {
					if name, ok := strings.CutPrefix(id, "m:"); ok {
						m.Select(SectionMachines)
						m.SelectedMachine.Set(name)
					}
				}, Label: "Mesh of machines", TestID: "mesh-diagram",
				Style: core.Style{Width: core.Pct(100), Height: core.Pct(100)}},
		}},
	}}
}

func meshNode(cx *core.Scope, name, sub string, t func() tone, you bool) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{StyleFunc: func() core.Style {
		s := core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter, Padding: core.Symmetric(8, 12), CornerRadius: 10,
			BorderWidth: 1, BorderColor: colors.Border(), Background: colors.Surface(), Width: core.Pct(100), Height: core.Pct(100)}
		if you {
			s.BorderColor, s.Background = colors.Accent(), colors.Accent().Faded(0.1)
		}
		return s
	}, Children: []core.Node{
		dot(cx, t),
		core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 1}, Children: []core.Node{
			core.Text{Content: name, MaxLines: 1, Style: core.Style{FontWeight: core.FontWeightSemibold, FontSize: 12.5}},
			core.Text{Content: sub, MaxLines: 1, StyleFunc: func() core.Style { return core.Style{FontSize: 11, Color: colors.Muted()} }},
		}},
	}}
}

// launcher is the app grid: every app with its machine, state and an Open
// button that reaches it over the mesh.
func launcher(cx *core.Scope, m *Model, o *pbApic.Overview) core.Node {
	apps := o.GetApps()
	cards := make([]core.Node, 0, len(apps)+1)
	for _, app := range apps {
		app := app
		cards = append(cards, card{TestID: "launch-" + app.GetName(), Label: app.GetName(), Style: core.Style{Width: core.Pt(300), Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12},
			OnPress: func() { m.Select(SectionApps); m.SelectedApp.Set(app.GetName()) },
			Children: []core.Node{
				appGlyph(cx, app, 38),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
					strong(func() string { return app.GetName() }),
					dotLabel(cx, func() tone { return toneOf(appState(app)) }, func() string {
						return joinNonEmpty(" · ", orText(app.GetInstanceName(), "unplaced"), humanize(appState(app)))
					}),
				}},
				openButton(cx, app, true),
			}})
	}
	cards = append(cards, card{TestID: "launch-install", Label: "Install an app", OnPress: func() { m.Select(SectionApps); m.InstallOpen.Set(true) },
		Style: core.Style{Width: core.Pt(300), Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12, Background: core.Color(0)},
		Children: []core.Node{
			iconTile(cx, lucide.Plus, 38),
			core.View{Style: core.Style{Gap: 2}, Children: []core.Node{
				strong(func() string { return "Install an app" }),
				caption(cx, func() string { return "From any container image" }),
			}},
		}})
	return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
		toolbarRow([]core.Node{core.Text{Content: "Apps", Style: core.Style{FontSize: 16, FontWeight: core.FontWeightSemibold}}},
			ui.Button{Text: "All apps", Variant: ui.ButtonGhost, OnPress: func() { m.Select(SectionApps) }, TestID: "btn-all-apps"}),
		core.View{TestID: "launcher", Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 12}, Children: cards},
	}}
}

// appState is an app's runtime state, falling back to the combined status.
// appState is the core's one-word lifecycle phase for the app.
func appState(app *pbApic.App) string {
	return orText(app.GetPhase(), app.GetRuntimeStatus(), app.GetStatus())
}

// appGlyph is the app's monogram, or a ring while it changes state.
func appGlyph(cx *core.Scope, app *pbApic.App, size core.Points) core.Node {
	if toneOf(appState(app)) == toneBusy {
		return ui.ProgressRing{Size: size, Indeterminate: func() bool { return true }, Label: "Changing state"}
	}
	return monogram(app.GetName(), size)
}

// openButton opens the app's mesh address in the browser. Its tooltip and
// state say whether this device can reach it.
func openButton(cx *core.Scope, app *pbApic.App, compact bool) core.Node {
	url := app.GetUrl()
	text := "Open"
	if !compact {
		text = "Open " + app.GetName()
	}
	return ui.Button{Text: text, Icon: lucide.ExternalLink, Variant: map[bool]ui.ButtonVariant{true: ui.ButtonOutline, false: ui.ButtonPrimary}[compact],
		TestID:   "open-" + app.GetName(),
		Label:    orText(app.GetReachability(), "Open "+app.GetName()),
		Disabled: func() bool { return url == "" },
		OnPress:  func() { cx.OpenURL(url, nil) }}
}

// activityStrip shows what runs now and the latest finished tasks.
func activityStrip(cx *core.Scope, m *Model) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		tasks := m.Tasks.Get()
		if len(tasks) == 0 {
			return nil
		}
		if len(tasks) > 5 {
			tasks = tasks[:5]
		}
		rows := make([]core.Node, 0, len(tasks))
		for _, t := range tasks {
			t := t
			rows = append(rows, listRow{Label: taskTitle(t), OnPress: func() { m.Select(SectionActivity); m.SelectTask(t.GetId()) },
				Children: []core.Node{
					taskGlyph(cx, t),
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{strong(func() string { return taskTitle(t) })}},
					caption(cx, func() string {
						return joinNonEmpty(" · ", taskStatusValue(t.GetStatus()), relativeTime(t.GetUpdatedAt()))
					}),
				}})
		}
		return core.View{TestID: "home-activity", Style: core.Style{Gap: 10}, Children: []core.Node{
			toolbarRow([]core.Node{core.Text{Content: "Recent activity", Style: core.Style{FontSize: 16, FontWeight: core.FontWeightSemibold}}},
				ui.Button{Text: "All activity", Variant: ui.ButtonGhost, OnPress: func() { m.Select(SectionActivity) }, TestID: "btn-all-activity"}),
			card{Style: core.Style{Padding: core.All(4), Gap: 0}, Children: rows},
		}}
	})
}
