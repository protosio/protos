package main

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// Building blocks matching the Flutter client's widgets (RowsPanel,
// KeyValueWrap, MonoPane, OutputPane, CommandBar, FormWrap, ...).

func monoStyle() core.Style {
	return core.Style{FontFamily: core.FontMonospace, FontSize: 12, LineHeight: 17}
}

// page is a section's scrolling body.
func page(children ...core.Node) core.Node {
	return ui.ScrollView{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.All(24), Gap: 0}, Children: children},
	}}
}

func heading(text string) core.Node {
	return core.Text{Content: text, Style: ui.TypeTitle.Merge(core.Style{Margin: core.Edges{Bottom: 10}})}
}

func headingFunc(text func() string) core.Node {
	return core.Text{ContentFunc: text, Style: ui.TypeTitle.Merge(core.Style{Margin: core.Edges{Bottom: 10}})}
}

// sectionGap separates the blocks of a section.
func sectionGap() core.Node { return core.View{Style: core.Style{Height: core.Pt(28)}} }

func space(h core.Points) core.Node { return core.View{Style: core.Style{Height: core.Pt(h)}} }

func row(gap core.Points, children ...core.Node) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, Gap: gap, AlignItems: core.AlignCenter}, Children: children}
}

// wrap lays children out in a wrapping row, as Flutter's Wrap / FormWrap.
func wrap(children ...core.Node) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 12, AlignItems: core.AlignEnd}, Children: children}
}

// headingRow is a heading with trailing actions.
func headingRow(title string, actions ...core.Node) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Margin: core.Edges{Bottom: 10}}, Children: append(
		[]core.Node{core.View{Style: core.Style{FlexGrow: 1}, Children: []core.Node{core.Text{Content: title, Style: ui.TypeTitle}}}},
		actions...,
	)}
}

type kv struct {
	Label string
	Value string
}

// kvWrap shows labelled values, "n/a" for blank ones.
func kvWrap(cx *core.Scope, items ...kv) core.Node {
	colors := ui.ColorsOf(cx)
	nodes := make([]core.Node, 0, len(items))
	for _, item := range items {
		nodes = append(nodes, core.View{Style: core.Style{MinWidth: core.Pt(150), MaxWidth: core.Pt(420), Gap: 3, Padding: core.Symmetric(8, 12),
			CornerRadius: 8, BorderWidth: 1, BorderColor: colors.Border()}, Children: []core.Node{
			core.Text{Content: item.Label, Style: ui.TypeCaption.Merge(core.Style{Color: colors.Muted()})},
			core.Text{Content: fallbackText(item.Value), Selectable: core.SelectableOn, Style: core.Style{FontWeight: core.FontWeightSemibold}},
		}})
	}
	return core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 10}, Children: nodes}
}

// monoPane is a bordered, selectable monospace text block.
func monoPane(cx *core.Scope, text func() string, minHeight core.Points) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{Style: core.Style{MinHeight: core.Pt(minHeight), Padding: core.All(12), CornerRadius: 8, BorderWidth: 1,
		BorderColor: colors.Border(), Background: colors.Inset()}, Children: []core.Node{
		core.Text{ContentFunc: text, Selectable: core.SelectableOn, Style: monoStyle()},
	}}
}

// outputPane is the editable command output pane.
func outputPane(m *Model, minHeight core.Points) core.Node {
	return core.View{Style: core.Style{MinHeight: core.Pt(minHeight)}, Children: []core.Node{
		ui.Input{Value: m.OutputText.Get, OnChange: m.OutputText.Set, Multiline: true, Placeholder: "Output",
			Style: monoStyle().Merge(core.Style{MinHeight: core.Pt(minHeight)}), TestID: "output"},
	}}
}

// field is a labelled text input bound to value.
func field(cx *core.Scope, label string, value *core.Signal[string], width core.Points, opts ...func(*ui.Input)) core.Node {
	colors := ui.ColorsOf(cx)
	input := ui.Input{Value: value.Get, OnChange: value.Set, Placeholder: label, TestID: "field-" + strings.ToLower(strings.ReplaceAll(label, " ", "-"))}
	for _, opt := range opts {
		opt(&input)
	}
	style := core.Style{Gap: 4}
	if width > 0 {
		style.Width = core.Pt(width)
	}
	return core.View{Style: style, Children: []core.Node{
		core.Text{Content: label, Style: ui.TypeCaption.Merge(core.Style{Color: colors.Muted()})},
		input,
	}}
}

func multiline(lines core.Points) func(*ui.Input) {
	return func(in *ui.Input) {
		in.Multiline = true
		in.Style = in.Style.Merge(core.Style{MinHeight: core.Pt(lines * 20)})
	}
}

func monospace(in *ui.Input) { in.Style = in.Style.Merge(monoStyle()) }

func onSubmit(fn func()) func(*ui.Input) {
	return func(in *ui.Input) { in.OnSubmit = func(string) { fn() } }
}

// toggleBox is a labelled switch.
func toggleBox(label string, value *core.Signal[bool]) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter, Height: core.Pt(32)}, Children: []core.Node{
		ui.Switch{Checked: value.Get, OnChange: value.Set, Label: label},
		core.Text{Content: label},
	}}
}

func button(text string, variant ui.ButtonVariant, disabled func() bool, onPress func()) core.Node {
	return ui.Button{Text: text, Variant: variant, Disabled: disabled, OnPress: onPress, TestID: "btn-" + strings.ToLower(strings.ReplaceAll(text, " ", "-"))}
}

// command runs action with the busy/message handling of the Flutter
// CommandButton; it is disabled while enabled is false or the model is busy.
func command(m *Model, text string, destructive bool, enabled func() bool, action func(context.Context, pbApic.ProtosClientApiClient) error) core.Node {
	variant := ui.ButtonOutline
	if destructive {
		variant = ui.ButtonDanger
	}
	return button(text, variant, func() bool { return (enabled != nil && !enabled()) || m.IsBusy() }, func() { m.Run(action) })
}

// segmented is a single-choice segmented control.
func segmented(options []kv, value *core.Signal[string], disabled func() bool, onChange func(string)) core.Node {
	children := make([]core.Node, 0, len(options))
	for _, option := range options {
		option := option
		children = append(children, ui.ToggleButton{Text: option.Label, TestID: "seg-" + option.Value,
			On: func() bool { return value.Get() == option.Value },
			OnChange: func(bool) {
				if value.Get() == option.Value {
					return
				}
				value.Set(option.Value)
				if onChange != nil {
					onChange(option.Value)
				}
			},
			Disabled: disabled,
		})
	}
	return ui.ToggleGroup{Children: children, Disabled: disabled}
}

// optionField is a labelled select over a deploy option field.
func optionField(cx *core.Scope, width core.Points, fieldFn func() *pbApic.InstanceDeployField, value func() string, onChange func(string)) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{Style: core.Style{Width: core.Pt(width), Gap: 4}, Children: []core.Node{
		core.Text{ContentFunc: func() string { return orText(fieldFn().GetLabel(), "Option") }, Style: ui.TypeCaption.Merge(core.Style{Color: colors.Muted()})},
		ui.Select[string]{
			OptionsFunc: func() []ui.Option[string] {
				var options []ui.Option[string]
				for _, option := range fieldFn().GetOptions() {
					options = append(options, ui.Option[string]{Value: option.GetValue(), Label: optionDisplay(option)})
				}
				return options
			},
			Value: func() string {
				field := fieldFn()
				if fieldHasValue(field, value()) {
					return value()
				}
				return preferredFieldValue(field, "")
			},
			OnChange:    onChange,
			Placeholder: "No options",
		},
		core.Show{When: func() bool { return nonEmpty(fieldFn().GetHelper()) != "" }, Then: func(*core.Scope) core.Node {
			return core.Text{ContentFunc: func() string { return fieldFn().GetHelper() }, Style: ui.TypeCaption.Merge(core.Style{Color: colors.Muted()})}
		}},
	}}
}

// statusBadge colours a task status as the Flutter TaskStatusBadge.
func statusBadge(status func() string) core.Node {
	return ui.Badge{TextFunc: func() string { return taskStatusValue(status()) }, VariantFunc: func() ui.BadgeVariant {
		switch strings.ToLower(status()) {
		case "succeeded":
			return ui.BadgeSuccess
		case "running":
			return ui.BadgeAccent
		case "pending":
			return ui.BadgeWarn
		case "failed":
			return ui.BadgeDanger
		}
		return ui.BadgeNeutral
	}}
}

type column[T any] struct {
	Title string
	Value func(T) string
	Flex  float32
}

func col[T any](title string, value func(T) string) column[T] {
	return column[T]{Title: title, Value: value, Flex: 1}
}

func colFlex[T any](title string, flex float32, value func(T) string) column[T] {
	return column[T]{Title: title, Value: value, Flex: flex}
}

// rows is the Flutter RowsPanel: a bordered table with a header, optional
// selection by row ID, and an empty-state title.
type rows[T any] struct {
	Rows     func() []T
	Columns  []column[T]
	ID       func(T) string
	Selected func() string
	OnSelect func(id string)
	Empty    string
	Height   core.Points
	TestID   string
}

func (p rows[T]) Render(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	height := p.Height
	if height == 0 {
		height = 220
	}
	cell := func(text string, flex float32, strong bool) core.Node {
		style := core.Style{FlexGrow: flex, FlexBasis: core.Pt(0), MinWidth: core.Pt(60), Padding: core.Edges{Right: 12}}
		textStyle := core.Style{}
		if strong {
			textStyle = ui.TypeCaption.Merge(core.Style{FontWeight: core.FontWeightSemibold, Color: colors.Muted()})
		}
		return core.View{Style: style, Children: []core.Node{core.Text{Content: text, MaxLines: 1, Style: textStyle}}}
	}
	header := make([]core.Node, 0, len(p.Columns))
	for _, c := range p.Columns {
		header = append(header, cell(c.Title, c.Flex, true))
	}
	return core.View{TestID: p.TestID, Style: core.Style{CornerRadius: 8, BorderWidth: 1, BorderColor: colors.Border(), Overflow: core.Hidden}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, Padding: core.Symmetric(8, 12), Background: colors.Inset()}, Children: header},
		ui.ScrollView{Style: core.Style{Height: core.Pt(height)}, Children: []core.Node{
			core.Dynamic(func(cx *core.Scope) core.Node {
				items := p.Rows()
				if len(items) == 0 {
					return core.View{Style: core.Style{Height: core.Pt(height), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, Children: []core.Node{
						core.Text{Content: p.Empty, Style: core.Style{Color: colors.Muted()}},
					}}
				}
				selected := ""
				if p.Selected != nil {
					selected = p.Selected()
				}
				nodes := make([]core.Node, 0, len(items))
				for _, item := range items {
					id := p.ID(item)
					cells := make([]core.Node, 0, len(p.Columns))
					for _, c := range p.Columns {
						cells = append(cells, cell(c.Value(item), c.Flex, false))
					}
					v := core.View{Style: core.Style{Direction: core.Row, Padding: core.Symmetric(8, 12), Borders: core.Edges{Bottom: 1}, BorderColor: colors.Line()}, Children: cells}
					if p.OnSelect != nil {
						v.Role = core.RoleButton
						v.Label = id
						v.OnPress = func(core.PressEvent) { p.OnSelect(id) }
						if id == selected {
							v.Style.Background = colors.AccentFill()
						}
					}
					nodes = append(nodes, v)
				}
				return core.View{Children: nodes}
			}),
		}},
	}}
}

// messageBar shows the model's last error with copy and dismiss actions.
func messageBar(m *Model) core.Node {
	return core.Show{When: func() bool { return m.Message.Get() != "" }, Then: func(cx *core.Scope) core.Node {
		palette := cx.Palette()
		return core.View{TestID: "message-bar", Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter, Padding: core.Symmetric(10, 14),
			Background: palette.Danger.Faded(0.14)}, Children: []core.Node{
			core.Text{Content: "⚠", Style: core.Style{Color: palette.Danger}},
			core.View{Style: core.Style{FlexGrow: 1}, Children: []core.Node{
				core.Text{ContentFunc: m.Message.Get, MaxLines: 4, Selectable: core.SelectableOn, TestID: "message"},
			}},
			button("Copy", ui.ButtonGhost, nil, func() { cx.SetClipboard(m.Message.Get()) }),
			button("Dismiss", ui.ButtonGhost, nil, func() { m.Message.Set("") }),
		}}
	}}
}
