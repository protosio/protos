package main

import (
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// Form and table building blocks shared by the views.

func monoStyle() core.Style {
	return core.Style{FontFamily: core.FontMonospace, FontSize: 12, LineHeight: 17}
}

type kv struct {
	Label string
	Value string
}

// monoPane is a bordered, selectable monospace text block.
func monoPane(cx *core.Scope, text func() string, minHeight core.Points) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{Style: core.Style{MinHeight: core.Pt(minHeight), Padding: core.All(12), CornerRadius: 8, BorderWidth: 1,
		BorderColor: colors.Border(), Background: colors.Inset()}, Children: []core.Node{
		core.Text{ContentFunc: text, Selectable: core.SelectableOn, Style: monoStyle()},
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

func onSubmit(fn func()) func(*ui.Input) {
	return func(in *ui.Input) { in.OnSubmit = func(string) { fn() } }
}

// button is a control that runs onPress as its own action: an operation it
// starts with Model.Run shows as busy on this button alone (and keeps it
// from being pressed twice) while the rest of the window stays usable.
func button(m *Model, text string, variant ui.ButtonVariant, disabled func() bool, onPress func()) core.Node {
	key := "btn-" + strings.ToLower(strings.ReplaceAll(text, " ", "-"))
	pending := func() bool { return m.Pending(key) }
	return ui.Button{Text: text, Variant: variant, Icon: buttonIcon(text), TestID: key,
		Busy: pending, BusyLabel: text,
		Disabled: func() bool { return pending() || (disabled != nil && disabled()) },
		OnPress:  func() { m.Press(action{Key: key, Label: text}, onPress) }}
}

// buttonIcon gives the common commands their Lucide icon.
func buttonIcon(text string) func() *core.SVG {
	switch text {
	case "Create", "Create organisation", "Create Space", "Create Persona", "Add", "Add machine", "Deploy", "New Note", "New Folder", "New thread":
		return lucide.Plus
	case "Create Snapshot", "Create checkpoint":
		return lucide.ShieldCheck
	case "Install", "Install from Catalog":
		return lucide.Download
	case "Send":
		return lucide.Send
	case "Approve":
		return lucide.Check
	case "Deny":
		return lucide.X
	case "Save file":
		return lucide.Check
	case "Copy Share Link":
		return lucide.Link
	case "Start", "Start Host Agent":
		return lucide.Play
	case "Stop", "Stop Host Agent":
		return lucide.Square
	case "Remove", "Remove Old":
		return lucide.Trash
	case "Refresh", "Load", "Load Images", "Check again":
		return lucide.RefreshCw
	case "Logs":
		return lucide.FileText
	case "Copy":
		return lucide.Copy
	case "Invite user", "Invite device":
		return lucide.UserPlus
	case "Scan":
		return lucide.Radar
	case "Upload":
		return lucide.Upload
	case "Join", "Join organisation":
		return lucide.LogIn
	case "Open SQL shell":
		return lucide.Database
	}
	return nil
}

// segmented is a single-choice segmented control. Each option is written
// {value, text}: its Label field holds the value and its Value field the
// text shown.
func segmented(options []kv, value *core.Signal[string], disabled func() bool, onChange func(string)) core.Node {
	children := make([]core.Node, 0, len(options))
	for _, option := range options {
		val, text := option.Label, option.Value
		children = append(children, ui.ToggleButton{Text: text, TestID: "seg-" + val,
			On: func() bool { return value.Get() == val },
			OnChange: func(bool) {
				if value.Get() == val {
					return
				}
				value.Set(val)
				if onChange != nil {
					onChange(val)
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
