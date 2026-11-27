package main

import (
	"context"
	"fmt"
	"strconv"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// sectionCount is the number a sidebar item ends with: how many there are,
// or for Activity how many run now. Zero shows nothing.
func sectionCount(m *Model, section Section) int {
	switch section {
	case SectionApps:
		return len(m.Apps.Get())
	case SectionMachines:
		return len(m.Instances.Get())
	case SectionPeople:
		if n := int(m.Overview.Get().GetPeopleTotal()); n > 0 {
			return n
		}
		return len(m.People.Get())
	case SectionActivity:
		return len(runningTasks(m))
	}
	return 0
}

// sidebarContent is a sidebar item's icon and label with its count at the
// end; Activity's count is an accent pill while tasks run.
func sidebarContent(cx *core.Scope, m *Model, section Section) core.Node {
	colors := ui.ColorsOf(cx)
	label := ui.Text(section.Label(), 13, ui.Regular, colors.Text)
	label.MaxLines, label.Style.FlexGrow, label.Style.FlexShrink = 1, 1, 1
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
		ui.Icon(sectionIcon(section), 16, colors.Accent),
		label,
		core.Show{When: func() bool { return sectionCount(m, section) > 0 }, Then: func(cx *core.Scope) core.Node {
			busy := section == SectionActivity
			return core.View{TestID: "count-" + string(section), StyleFunc: func() core.Style {
				s := core.Style{Padding: core.Symmetric(1, 7), CornerRadius: 9, MinWidth: core.Pt(20), AlignItems: core.AlignCenter}
				if busy {
					s.Background = cx.Palette().Accent
				}
				return s
			}, Children: []core.Node{core.Text{ContentFunc: func() string { return strconv.Itoa(sectionCount(m, section)) },
				StyleFunc: func() core.Style {
					c := colors.Muted()
					if busy {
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

// activityButton sits in the toolbar while work runs: a ring with the count,
// opening the running tasks with their progress.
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
