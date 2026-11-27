package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// tasksView is Activity: background tasks on the left, the selected one on
// the right as a live timeline with its details, payload, result and raw
// events in tabs.
func tasksView(cx *core.Scope, m *Model) core.Node {
	colors := ui.ColorsOf(cx)
	filter := core.NewSignal(cx, "all")
	visible := func() []*pbApic.Task {
		var out []*pbApic.Task
		for _, t := range m.Tasks.Get() {
			tn := toneOf(t.GetStatus())
			if filter.Get() == "running" && tn != toneBusy || filter.Get() == "failed" && tn != toneBad {
				continue
			}
			out = append(out, t)
		}
		return out
	}
	list := core.Dynamic(func(cx *core.Scope) core.Node {
		tasks := visible()
		if len(tasks) == 0 {
			return emptyState(cx, lucide.Activity, "Nothing here yet", "Deploys, starts, stops and image uploads show here while they run and after.")
		}
		rows := make([]core.Node, 0, len(tasks))
		for _, t := range tasks {
			t := t
			id := t.GetId()
			rows = append(rows, listRow{TestID: "task-" + id, Label: taskTitle(t),
				Selected: func() bool { return m.SelectedTaskID.Get() == id },
				OnPress:  func() { m.SelectTask(id) },
				Children: []core.Node{
					taskGlyph(cx, t),
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
						strong(func() string { return taskTitle(t) }),
						caption(cx, func() string { return joinNonEmpty(" · ", t.GetMessage(), relativeTime(t.GetUpdatedAt())) }),
					}},
				}})
		}
		return core.View{TestID: "task-list", Style: core.Style{Gap: 2}, Children: rows}
	})

	return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 14, Left: 20, Right: 20, Bottom: 8}}, Children: []core.Node{
			toolbarRow([]core.Node{segmented([]kv{{"all", "All"}, {"running", "Running"}, {"failed", "Failed"}}, filter, nil, nil)},
				button(m, "Refresh", ui.ButtonGhost, nil, func() { m.Run(m.refreshTasks) })),
		}},
		core.View{Style: core.Style{Direction: core.Row, FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
			core.View{StyleFunc: func() core.Style {
				return core.Style{Width: core.Pt(340), FlexShrink: 0, Borders: core.Edges{Right: 1}, BorderColor: colors.Line()}
			}, Children: []core.Node{
				ui.ScrollView{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
					core.View{TestID: "tasks", Style: core.Style{Padding: core.Symmetric(6, 10)}, Children: []core.Node{list}},
				}},
			}},
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
				core.Show{When: func() bool { return m.SelectedTask() == nil }, Then: func(cx *core.Scope) core.Node {
					return emptyState(cx, lucide.MousePointerClick, "Select a task", "Its steps, progress and result show here, live while it runs.")
				}, Else: func(cx *core.Scope) core.Node { return scrollBody(16, taskDetail(cx, m)) }},
			}},
		}},
	}}
}

func taskGlyph(cx *core.Scope, t *pbApic.Task) core.Node {
	if toneOf(t.GetStatus()) == toneBusy {
		return ui.ProgressRing{Size: 24, LineWidth: 3, Value: func() float32 { return progressValue(t.GetProgress()) }, Label: "Progress"}
	}
	return core.View{Style: core.Style{Width: core.Pt(24), AlignItems: core.AlignCenter}, Children: []core.Node{dot(cx, func() tone { return toneOf(t.GetStatus()) })}}
}

// relativeTime says how long ago a core timestamp was.
func relativeTime(value string) string {
	value = nonEmpty(value)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
		parsed, err := time.Parse(layout, value)
		if err != nil {
			continue
		}
		switch d := time.Since(parsed); {
		case d < time.Minute:
			return "just now"
		case d < time.Hour:
			return fmt.Sprintf("%d min ago", int(d.Minutes()))
		case d < 24*time.Hour:
			return fmt.Sprintf("%d h ago", int(d.Hours()))
		}
		return parsed.Local().Format("2 Jan 15:04")
	}
	return value
}

func taskDetail(cx *core.Scope, m *Model) core.Node {
	task := func() *pbApic.Task { return m.SelectedTask() }
	tab := core.NewSignal(cx, "timeline")
	return core.View{Style: core.Style{Gap: 16}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10}, Children: []core.Node{
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
				core.Text{ContentFunc: func() string { return taskTitle(task()) }, TestID: "task-title", MaxLines: 1, Style: core.Style{FontSize: 20, FontWeight: core.FontWeightSemibold}},
			}},
			statusBadge(func() string { return task().GetStatus() }),
		}},
		ui.Progress{Value: func() float32 { return progressValue(task().GetProgress()) }, Label: "Task progress"},
		core.Show{When: func() bool { return m.TaskLiveUpdate.Get() != nil }, Then: func(cx *core.Scope) core.Node { return taskLiveUpdate(cx, m) }},
		core.Dynamic(func(cx *core.Scope) core.Node {
			t := task()
			if errText := nonEmpty(t.GetErrorMessage()); errText != "" {
				return card{Style: core.Style{Background: cx.Palette().Danger.Faded(0.08), BorderColor: cx.Palette().Danger.Faded(0.4)}, Children: []core.Node{
					core.Text{Content: errText, Selectable: core.SelectableOn, Style: core.Style{Color: cx.Palette().Danger}},
				}}
			}
			return nil
		}),
		ui.Tabs[string]{Variant: ui.TabsUnderline, Value: tab.Get, OnChange: tab.Set, TestID: "task-tabs", Options: []ui.Option[string]{
			{Value: "timeline", Label: "Timeline"}, {Value: "details", Label: "Details"}, {Value: "payload", Label: "Payload"},
			{Value: "result", Label: "Result"}, {Value: "events", Label: "Events"},
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch tab.Get() {
			case "details":
				t := task()
				return details(cx,
					detail{Label: "ID", Value: t.GetId(), Mono: true, Copy: true}, detail{Label: "Stream", Value: t.GetStream()},
					detail{Label: "Subject", Value: taskSubjectLabel(t)}, detail{Label: "Owner", Value: t.GetOwnerPeerId(), Mono: true, Copy: true},
					detail{Label: "Status", Value: taskStatusValue(t.GetStatus())}, detail{Label: "Progress", Value: progressLabel(t.GetProgress())},
					detail{Label: "Attempts", Value: taskAttemptsLabel(t)}, detail{Label: "Message", Value: t.GetMessage()},
					detail{Label: "Created", Value: taskDateLabel(t.GetCreatedAt())}, detail{Label: "Updated", Value: taskDateLabel(t.GetUpdatedAt())},
					detail{Label: "Started", Value: taskDateLabel(t.GetStartedAt())}, detail{Label: "Finished", Value: taskDateLabel(t.GetFinishedAt())},
				)
			case "payload":
				return monoPane(cx, func() string { return prettyJSON(task().GetPayloadJson()) }, 160)
			case "result":
				return monoPane(cx, func() string { return prettyJSON(task().GetResultJson()) }, 160)
			case "events":
				return rows[*pbApic.TaskEvent]{Rows: m.TaskEvents.Get, Empty: "No events", Height: 280, TestID: "task-events",
					ID: func(r *pbApic.TaskEvent) string {
						return fmt.Sprintf("%s|%s|%d|%s", r.GetCreatedAt(), r.GetStatus(), r.GetProgress(), r.GetMessage())
					},
					Columns: []column[*pbApic.TaskEvent]{
						col("Status", func(r *pbApic.TaskEvent) string { return taskStatusValue(r.GetStatus()) }),
						col("Progress", func(r *pbApic.TaskEvent) string { return progressLabel(r.GetProgress()) }),
						colFlex("Created", 2, func(r *pbApic.TaskEvent) string { return taskDateLabel(r.GetCreatedAt()) }),
						colFlex("Message", 2, (*pbApic.TaskEvent).GetMessage),
						colFlex("Details", 2, func(r *pbApic.TaskEvent) string { return taskDetailsSummary(r.GetDetailsJson()) }),
					}}
			}
			return timeline(cx, m.TaskEvents.Get())
		}),
	}}
}

// timeline tells a task's events as steps, newest last.
func timeline(cx *core.Scope, events []*pbApic.TaskEvent) core.Node {
	colors := ui.ColorsOf(cx)
	if len(events) == 0 {
		return caption(cx, func() string { return "No steps recorded yet." })
	}
	ordered := append([]*pbApic.TaskEvent(nil), events...)
	if len(ordered) > 1 && ordered[0].GetCreatedAt() > ordered[len(ordered)-1].GetCreatedAt() {
		for i, j := 0, len(ordered)-1; i < j; i, j = i+1, j-1 {
			ordered[i], ordered[j] = ordered[j], ordered[i]
		}
	}
	nodes := make([]core.Node, 0, len(ordered))
	for i, e := range ordered {
		e, last := e, i == len(ordered)-1
		text := orText(e.GetMessage(), taskStatusValue(e.GetStatus()))
		if d := taskDetailsSummary(e.GetDetailsJson()); d != "" && d != "n/a" {
			text += " · " + d
		}
		rail := core.View{Style: core.Style{Width: core.Pt(14), AlignItems: core.AlignCenter}, Children: []core.Node{
			core.View{Style: core.Style{Padding: core.Edges{Top: 5}}, Children: []core.Node{dot(cx, func() tone { return toneOf(e.GetStatus()) })}},
			core.View{StyleFunc: func() core.Style {
				if last {
					return core.Style{}
				}
				return core.Style{Width: core.Pt(1), FlexGrow: 1, MinHeight: core.Pt(14), Background: colors.Line(), Margin: core.Edges{Top: 4}}
			}},
		}}
		nodes = append(nodes, core.View{Style: core.Style{Direction: core.Row, Gap: 10}, Children: []core.Node{
			rail,
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Padding: core.Edges{Bottom: 12}, Gap: 2}, Children: []core.Node{
				core.Text{Content: text, Style: core.Style{FontWeight: map[bool]core.FontWeight{true: core.FontWeightSemibold, false: core.FontWeightNormal}[last]}},
				caption(cx, func() string {
					return joinNonEmpty(" · ", taskStatusValue(e.GetStatus()), progressLabel(e.GetProgress()), relativeTime(e.GetCreatedAt()))
				}),
			}},
		}})
	}
	return core.View{TestID: "task-timeline", Children: nodes}
}

// taskLiveUpdate is the newest streamed update of the running task.
func taskLiveUpdate(cx *core.Scope, m *Model) core.Node {
	update := m.TaskLiveUpdate.Get
	return card{TestID: "task-live", Style: core.Style{Gap: 8}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
				strong(func() string { return orText(update().GetMessage(), "Latest update") }),
			}},
			ui.Badge{TextFunc: func() string {
				if update().GetDurable() {
					return "Saved"
				}
				return "Live"
			}, VariantFunc: func() ui.BadgeVariant {
				if update().GetDurable() {
					return ui.BadgeSuccess
				}
				return ui.BadgeAccent
			}},
		}},
		caption(cx, func() string {
			u := update()
			return joinNonEmpty(" · ", progressLabel(u.GetProgress()), taskDateLabel(u.GetCreatedAt()), strings.TrimSpace(taskDetailsSummary(u.GetDetailsJson())))
		}),
	}}
}
