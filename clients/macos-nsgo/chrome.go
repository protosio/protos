package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// spaceSwitcher sits at the top of the single sidebar: colored dot + Space name +
// chevron, opening a popover with All Spaces, every Space, and + Create Space.
func spaceSwitcher(cx *core.Scope, m *Model) core.Node {
	colors := ui.ColorsOf(cx)
	open := core.NewSignal(cx, false)
	hover := core.NewSignal(cx, false)

	activeColor := func() core.Color {
		if sp := m.ActiveSpace(); sp != nil {
			return parseHexColor(sp.GetColor(), cx.Palette().Success)
		}
		return cx.Palette().Accent
	}
	activeName := func() string {
		if sp := m.ActiveSpace(); sp != nil {
			return sp.GetName()
		}
		return "All Spaces"
	}
	activeSub := func() string {
		if sp := m.ActiveSpace(); sp != nil {
			return spaceKindLabel(sp.GetKind())
		}
		return fmt.Sprintf("%d spaces", max(len(m.Spaces.Get()), 1))
	}

	trigger := core.View{
		OnMouseEnter: func(core.MouseEvent) { hover.Set(true) },
		OnMouseLeave: func(core.MouseEvent) { hover.Set(false) },
		StyleFunc: func() core.Style {
			bg := colors.Raised()
			border := colors.Line()
			if hover.Get() || open.Get() {
				border = colors.Border()
			}
			return core.Style{
				Direction: core.Row, AlignItems: core.AlignCenter, Gap: 9,
				Padding: core.Symmetric(8, 10), CornerRadius: 10,
				Background: bg, BorderWidth: 1, BorderColor: border, Width: core.Pct(100),
			}
		},
		Children: []core.Node{
			colorDot(activeColor, 10),
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 1}, Children: []core.Node{
				core.Text{ContentFunc: activeName, MaxLines: 1, Style: core.Style{FontSize: 13, FontWeight: core.FontWeightSemibold}},
				caption(cx, activeSub),
			}},
			core.Icon{SVG: lucide.ChevronsUpDown(), StyleFunc: func() core.Style {
				return core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: colors.Faint()}
			}},
		},
	}

	menu := core.View{TestID: "space-switcher-menu", Style: core.Style{Gap: 4, Width: core.Pt(236)}, Children: []core.Node{
		label(cx, "Spaces"),
		listRow{
			TestID:   "space-opt-all",
			Label:    "All Spaces",
			Selected: func() bool { return m.ActiveSpaceID.Get() == "" },
			OnPress: func() {
				open.Set(false)
				m.SelectSpace("")
			},
			Children: []core.Node{
				colorDot(func() core.Color { return cx.Palette().Accent }, 9),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 1}, Children: []core.Node{
					strong(func() string { return "All Spaces" }),
					caption(cx, func() string { return "Combined overview" }),
				}},
				core.Show{When: func() bool { return m.ActiveSpaceID.Get() == "" }, Then: func(cx *core.Scope) core.Node {
					return core.Icon{SVG: lucide.Check(), Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: cx.Palette().Accent}}
				}},
			},
		},
		core.Dynamic(func(cx *core.Scope) core.Node {
			list := m.Spaces.Get()
			rows := make([]core.Node, 0, len(list))
			for _, sp := range list {
				sp := sp
				id := sp.GetId()
				col := parseHexColor(sp.GetColor(), cx.Palette().Success)
				rows = append(rows, listRow{
					TestID:   "space-opt-" + strings.ToLower(strings.ReplaceAll(sp.GetName(), " ", "-")),
					Label:    sp.GetName(),
					Selected: func() bool { return m.ActiveSpace() != nil && m.ActiveSpace().GetId() == id },
					OnPress: func() {
						open.Set(false)
						m.SelectSpace(id)
					},
					Children: []core.Node{
						colorDot(func() core.Color { return col }, 9),
						core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 1}, Children: []core.Node{
							strong(func() string { return sp.GetName() }),
							caption(cx, func() string { return spaceKindLabel(sp.GetKind()) }),
						}},
						core.Show{When: func() bool { return m.ActiveSpace() != nil && m.ActiveSpace().GetId() == id }, Then: func(cx *core.Scope) core.Node {
							return core.Icon{SVG: lucide.Check(), Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: cx.Palette().Accent}}
						}},
					},
				})
			}
			return core.View{Style: core.Style{Gap: 2}, Children: rows}
		}),
		hairline(cx),
		ui.Button{
			Text: "Create Space…", Icon: lucide.Plus, Variant: ui.ButtonGhost, TestID: "btn-open-create-space",
			Style: core.Style{Width: core.Pct(100)},
			OnPress: func() {
				open.Set(false)
				m.CreateSpaceOpen.Set(true)
			},
		},
	}}

	return core.View{Style: core.Style{Padding: core.Edges{Top: 6, Bottom: 8, Left: 10, Right: 10}}, Children: []core.Node{
		base.Popover{
			TestID:       "space-switcher",
			LabelFunc:    func() string { return "Switch space: " + activeName() },
			Open:         open.Get,
			OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
			Placement:    core.PlaceBottom,
			Align:        core.AlignStart,
			Offset:       6,
			Margin:       8,
			Style:        core.Style{Width: core.Pct(100)},
			PopupStyle:   core.Style{Padding: core.All(10), Gap: 6},
			PopupStyleFunc: func() core.Style {
				return ui.FinOf(cx).Menu().Over(core.Style{CornerRadius: 12, BorderWidth: 1, Color: colors.Text()})
			},
			Trigger:  trigger,
			Children: []core.Node{menu},
		},
	}}
}

// createSpaceSheet creates a new sovereign Space with its own SwarmFS namespace & defaults.
func createSpaceSheet(m *Model) core.Node {
	return core.Show{When: m.CreateSpaceOpen.Get, Then: func(cx *core.Scope) core.Node {
		name := core.NewSignal(cx, "")
		kind := core.NewSignal(cx, "family")
		color := core.NewSignal(cx, "#3552f2")
		desc := core.NewSignal(cx, "")
		closeSheet := func() { m.CreateSpaceOpen.Set(false) }
		palette := []string{"#15915a", "#3552f2", "#7c3aed", "#d97706", "#dc2626", "#0891b2"}

		create := func() {
			req := &pbApic.CreateSpaceRequest{
				Name:        nonEmpty(name.Get()),
				Kind:        kind.Get(),
				Color:       color.Get(),
				Description: nonEmpty(desc.Get()),
			}
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				resp, err := api.CreateSpace(ctx, req)
				if err != nil {
					return err
				}
				if err := m.refreshSpaces(ctx, api); err != nil {
					return err
				}
				m.post(func() {
					m.CreateSpaceOpen.Set(false)
					if sp := resp.GetSpace(); sp != nil {
						m.SelectSpace(sp.GetId())
					}
				})
				return nil
			})
		}

		swatches := make([]core.Node, 0, len(palette))
		for _, hex := range palette {
			hex := hex
			col := parseHexColor(hex, cx.Palette().Accent)
			swatches = append(swatches, core.View{
				Role: core.RoleButton, Label: "Color " + hex, TestID: "color-" + hex[1:],
				OnPress: func(core.PressEvent) { color.Set(hex) },
				StyleFunc: func() core.Style {
					st := core.Style{Width: core.Pt(26), Height: core.Pt(26), CornerRadius: 13, Background: col, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}
					if color.Get() == hex {
						st.BorderWidth = 2.5
						st.BorderColor = ui.ColorsOf(cx).Text()
					}
					return st
				},
				Children: []core.Node{core.Show{When: func() bool { return color.Get() == hex }, Then: func(*core.Scope) core.Node {
					return core.Icon{SVG: lucide.Check(), Style: core.Style{Width: core.Pt(13), Height: core.Pt(13), Color: core.RGB(0xffffff)}}
				}}},
			})
		}

		return ui.Dialog{
			Open: m.CreateSpaceOpen.Get, OnOpenChange: func(open bool, _ base.Reason) { m.CreateSpaceOpen.Set(open) },
			TestID: "create-space-sheet", Title: "Create a Space",
			Description: "A sovereign island with its own encrypted SwarmFS drive, apps, and personas.",
			Style:       core.Style{Width: core.Pt(460)},
			Children: []core.Node{core.View{Style: core.Style{Gap: 14}, Children: []core.Node{
				field(cx, "Space name", name, 0, func(in *ui.Input) { in.Placeholder = "Family, Work, or Friends" }),
				core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
					caption(cx, func() string { return "Type" }),
					segmented([]kv{{"personal", "Personal"}, {"family", "Family"}, {"team", "Team"}, {"circle", "Circle"}}, kind, nil, nil),
				}},
				core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
					caption(cx, func() string { return "Color" }),
					core.View{Style: core.Style{Direction: core.Row, Gap: 8}, Children: swatches},
				}},
				field(cx, "Description", desc, 0, func(in *ui.Input) { in.Placeholder = "Optional note about what lives here" }),
			}}},
			Footer: []core.Node{
				button(m, "Cancel", ui.ButtonGhost, nil, closeSheet),
				button(m, "Create Space", ui.ButtonPrimary, func() bool { return nonEmpty(name.Get()) == "" }, create),
			},
		}
	}}
}

// sectionCount is the trailing badge count on sidebar destinations.
func sectionCount(m *Model, section Section) int {
	switch section {
	case SectionChat:
		return int(m.Overview.Get().GetPendingApprovals())
	case SectionApps:
		return len(m.VisibleApps())
	case SectionFiles:
		return len(m.SpaceFiles.Get())
	case SectionMachines:
		return len(m.Instances.Get())
	case SectionPeople:
		people := int(m.Overview.Get().GetPeopleTotal())
		if people == 0 {
			people = len(m.People.Get())
		}
		return people + len(m.Personas.Get())
	case SectionActivity:
		return len(runningTasks(m))
	}
	return 0
}

// sidebarContent draws a sidebar row's icon, label, and count badge.
func sidebarContent(cx *core.Scope, m *Model, section Section) core.Node {
	colors := ui.ColorsOf(cx)
	label := ui.Text(section.Label(), 13, ui.Regular, colors.Text)
	label.MaxLines, label.Style.FlexGrow, label.Style.FlexShrink = 1, 1, 1
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
		ui.Icon(sectionIcon(section), 16, colors.Accent),
		label,
		core.Show{When: func() bool { return sectionCount(m, section) > 0 }, Then: func(cx *core.Scope) core.Node {
			highlighted := section == SectionActivity || section == SectionChat
			return core.View{TestID: "count-" + string(section), StyleFunc: func() core.Style {
				s := core.Style{Padding: core.Symmetric(1, 7), CornerRadius: 9, MinWidth: core.Pt(20), AlignItems: core.AlignCenter}
				if highlighted {
					s.Background = cx.Palette().Accent
				}
				return s
			}, Children: []core.Node{core.Text{ContentFunc: func() string { return strconv.Itoa(sectionCount(m, section)) },
				StyleFunc: func() core.Style {
					c := colors.Muted()
					if highlighted {
						c = core.RGB(0xffffff)
					}
					return ui.TypeCaption.Merge(core.Style{Color: c, FontWeight: core.FontWeightMedium})
				}}}}
		}},
	}}
}

func runningTasks(m *Model) []*pbApic.Task {
	var out []*pbApic.Task
	for _, t := range m.Tasks.Get() {
		if toneOf(t.GetStatus()) == toneBusy {
			out = append(out, t)
		}
	}
	return out
}

// activityButton sits in the toolbar while background tasks run.
func activityButton(cx *core.Scope, m *Model) core.Node {
	open := core.NewSignal(cx, false)
	return core.Show{When: func() bool { return len(runningTasks(m)) > 0 }, Then: func(cx *core.Scope) core.Node {
		return ui.Popover{TestID: "activity", Open: open.Get, Placement: core.PlaceBottom, Align: core.AlignEnd,
			OnOpenChange: func(v bool, _ base.Reason) {
				open.Set(v)
				if v {
					m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
						return m.refreshTasks(ctx, api)
					})
				}
			},
			LabelFunc: func() string { return fmt.Sprintf("%d tasks running", len(runningTasks(m))) },
			Trigger: ui.Button{Variant: ui.ButtonGhost, Icon: lucide.Activity,
				TextFunc: func() string { return strconv.Itoa(len(runningTasks(m))) }},
			Style: core.Style{Width: core.Pt(320), MaxWidth: core.Pt(320)},
			Children: []core.Node{
				label(cx, "Running now"),
				core.Dynamic(func(cx *core.Scope) core.Node {
					tasks := runningTasks(m)
					rows := make([]core.Node, 0, len(tasks))
					for _, t := range tasks {
						t := t
						rows = append(rows, listRow{Label: "Open " + t.GetTitle(), OnPress: func() {
							open.Set(false)
							m.Select(SectionActivity)
							m.SelectTask(t.GetId())
						}, Children: []core.Node{
							taskGlyph(cx, t),
							core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 1}, Children: []core.Node{
								core.Text{Content: orText(t.GetTitle(), "Task"), MaxLines: 1},
								caption(cx, func() string { return joinNonEmpty(" · ", t.GetMessage(), fmt.Sprintf("%d%%", t.GetProgress())) }),
							}},
						}})
					}
					return core.View{Style: core.Style{Gap: 0}, Children: rows}
				}),
				ui.Button{Text: "Open Activity", Variant: ui.ButtonOutline, Style: core.Style{Width: core.Pct(100)}, OnPress: func() {
					open.Set(false)
					m.Select(SectionActivity)
				}},
			}}
	}}
}
