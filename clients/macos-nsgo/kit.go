package main

import (
	"hash/fnv"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
)

// The design kit: the few shapes the redesigned views are built from. State
// is shown as a tone (a dot, a badge, a ring); objects people care about
// (apps, machines, choices) are cards; selection opens an inspector.

// tone is the semantic colour of a state, separate from the accent.
type tone int

const (
	toneNeutral tone = iota
	toneOK
	toneWarn
	toneBad
	toneBusy
)

// toneOf reads a status word from the core.
func toneOf(status string) tone {
	switch s := strings.ToLower(strings.TrimSpace(status)); {
	case s == "":
		return toneNeutral
	case hasAny(s, "fail", "error", "unreachable", "dead", "crash", "lost", "rejected"):
		return toneBad
	case hasAny(s, "running", "succeeded", "success", "reachable", "ready", "active", "connected", "online", "routed", "up", "ok", "healthy", "available"):
		if hasAny(s, "not routed", "unavailable", "not ready") {
			return toneWarn
		}
		return toneOK
	case hasAny(s, "stopped", "removed", "deleted", "exited", "off"):
		return toneNeutral
	case hasAny(s, "pending", "start", "stop", "creat", "deploy", "provision", "boot", "wait", "progress", "queued", "remov", "delet", "install"):
		return toneBusy
	case hasAny(s, "unknown", "degraded", "warn", "behind", "partial", "not routed", "blocked", "disconnected"):
		return toneWarn
	}
	return toneNeutral
}

// headline is a core state word as a short title: "blocked_host_agent_unavailable"
// becomes "Blocked".
func headline(state string) string {
	state = strings.TrimSpace(strings.ReplaceAll(state, "_", " "))
	if first, _, ok := strings.Cut(state, " "); ok && len(state) > 14 {
		state = first
	}
	return capitalize(state)
}

// humanize turns a core state word into words: "not_routed" becomes "Not routed".
func humanize(state string) string {
	return capitalize(strings.TrimSpace(strings.ReplaceAll(state, "_", " ")))
}

func hasAny(s string, parts ...string) bool {
	for _, p := range parts {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func toneColor(cx *core.Scope, t tone) core.Color {
	p := cx.Palette()
	switch t {
	case toneOK:
		return p.Success
	case toneWarn:
		return p.Warning
	case toneBad:
		return p.Danger
	case toneBusy:
		return p.Accent
	}
	return ui.ColorsOf(cx).Faint()
}

func toneBadge(t tone) ui.BadgeVariant {
	switch t {
	case toneOK:
		return ui.BadgeSuccess
	case toneWarn:
		return ui.BadgeWarn
	case toneBad:
		return ui.BadgeDanger
	case toneBusy:
		return ui.BadgeAccent
	}
	return ui.BadgeNeutral
}

// statusBadgeOf is a badge whose text and colour follow status.
func statusBadgeOf(status func() string) core.Node {
	return ui.Badge{TextFunc: func() string { return orText(humanize(status()), "Unknown") },
		VariantFunc: func() ui.BadgeVariant { return toneBadge(toneOf(status())) }}
}

// dot is a small status light with a soft halo.
func dot(cx *core.Scope, t func() tone) core.Node {
	return core.View{StyleFunc: func() core.Style {
		c := toneColor(cx, t())
		return core.Style{Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4, Background: c, BorderWidth: 2, BorderColor: c.Faded(0.25), FlexShrink: 0}
	}}
}

// colorDot is a colored Space dot with a soft halo.
func colorDot(c func() core.Color, size core.Points) core.Node {
	return core.View{StyleFunc: func() core.Style {
		col := c()
		return core.Style{Width: core.Pt(size), Height: core.Pt(size), CornerRadius: size / 2, Background: col, BorderWidth: 2, BorderColor: col.Faded(0.25), FlexShrink: 0}
	}}
}

// parseHexColor parses a #rrggbb hex string or named Space color into a core.Color.
func parseHexColor(val string, fallback core.Color) core.Color {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "emerald", "green":
		return core.RGB(0x15915a)
	case "cobalt", "blue":
		return core.RGB(0x3552f2)
	case "violet", "purple":
		return core.RGB(0x7c3aed)
	case "amber", "orange":
		return core.RGB(0xd97706)
	case "red", "rose":
		return core.RGB(0xdc2626)
	case "cyan", "teal":
		return core.RGB(0x0891b2)
	}
	s := strings.TrimPrefix(strings.TrimSpace(val), "#")
	if len(s) != 6 {
		return fallback
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return fallback
	}
	return core.RGB(uint32(v))
}

// dotLabel is a dot followed by a caption.
func dotLabel(cx *core.Scope, t func() tone, text func() string) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter}, Children: []core.Node{
		dot(cx, t), caption(cx, text),
	}}
}

func caption(cx *core.Scope, text func() string) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Text{ContentFunc: text, MaxLines: 1, StyleFunc: func() core.Style {
		return ui.TypeCaption.Merge(core.Style{Color: colors.Muted()})
	}}
}

// para is muted running text that wraps.
func para(cx *core.Scope, text string, center bool) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Text{Content: text, StyleFunc: func() core.Style {
		s := core.Style{Color: colors.Muted()}
		if center {
			s.TextAlign = core.TextAlignCenter
		}
		return s
	}}
}

func strong(text func() string) core.Node {
	return core.Text{ContentFunc: text, MaxLines: 1, Style: core.Style{FontWeight: core.FontWeightSemibold}}
}

// label is a small uppercase section label.
func label(cx *core.Scope, text string) core.Node {
	colors := ui.ColorsOf(cx)
	return core.Text{Content: strings.ToUpper(text), StyleFunc: func() core.Style {
		return core.Style{FontSize: 10.5, FontWeight: core.FontWeightSemibold, LetterSpacing: 0.7, Color: colors.Faint()}
	}}
}

// title is a large object title.
func title(text func() string) core.Node {
	return core.Text{ContentFunc: text, MaxLines: 1, Style: core.Style{FontSize: 20, FontWeight: core.FontWeightSemibold}}
}

// monogramPalette are the fills app and machine monograms pick from.
var monogramPalette = []uint32{0x2f62f5, 0x6c3cf0, 0x0f9a72, 0xe07a1f, 0xd6436b, 0x3a4556, 0x0e8fb5, 0x8a5a2b}

// monogram is a rounded tile with an object's initial, its colour stable for
// the name.
func monogram(name string, size core.Points) core.Node {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	fill := core.RGB(monogramPalette[h.Sum32()%uint32(len(monogramPalette))])
	initial := "?"
	if trimmed := strings.TrimSpace(name); trimmed != "" {
		initial = strings.ToUpper(string([]rune(trimmed)[0]))
	}
	return core.View{Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), CornerRadius: size * 0.27, Background: fill,
		AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, FlexShrink: 0}, Children: []core.Node{
		core.Text{Content: initial, Style: core.Style{Color: core.RGB(0xffffff), FontWeight: core.FontWeightBold, FontSize: size * 0.42}},
	}}
}

// iconTile is a neutral rounded tile with an icon.
func iconTile(cx *core.Scope, icon func() *core.SVG, size core.Points) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{StyleFunc: func() core.Style {
		return core.Style{Width: core.Pt(size), Height: core.Pt(size), CornerRadius: size * 0.27, Background: colors.Inset(),
			BorderWidth: 1, BorderColor: colors.Line(), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, FlexShrink: 0, Color: colors.Muted()}
	}, Children: []core.Node{core.Icon{SVG: icon(), Style: core.Style{Width: core.Pt(size * 0.5), Height: core.Pt(size * 0.5)}}}}
}

// card is a raised, optionally pressable and selectable surface.
type card struct {
	Selected func() bool
	OnPress  func()
	TestID   string
	Label    string
	Style    core.Style
	Children []core.Node
}

func (c card) Render(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	hover := core.NewSignal(cx, false)
	v := core.View{TestID: c.TestID, Children: c.Children, StyleFunc: func() core.Style {
		border := colors.Line()
		s := core.Style{Padding: core.All(14), Gap: 10, CornerRadius: 11, BorderWidth: 1, Background: colors.Raised()}
		if c.OnPress != nil && hover.Get() {
			border = colors.Border()
		}
		if c.Selected != nil && c.Selected() {
			border = colors.Accent()
			s.BorderWidth = 1.5
		}
		s.BorderColor = border
		return s.Merge(c.Style)
	}}
	if c.OnPress != nil {
		v.Role = core.RoleButton
		v.Label = c.Label
		v.OnPress = func(core.PressEvent) { c.OnPress() }
		v.OnMouseEnter = func(core.MouseEvent) { hover.Set(true) }
		v.OnMouseLeave = func(core.MouseEvent) { hover.Set(false) }
	}
	if c.Selected != nil {
		v.Selected = c.Selected
	}
	return v
}

// listRow is one pressable row of a list, highlighted while selected.
type listRow struct {
	Selected func() bool
	OnPress  func()
	TestID   string
	Label    string
	Children []core.Node
}

func (r listRow) Render(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	hover := core.NewSignal(cx, false)
	v := core.View{TestID: r.TestID, Role: core.RoleButton, Label: r.Label, Children: r.Children,
		OnPress:      func(core.PressEvent) { r.OnPress() },
		OnMouseEnter: func(core.MouseEvent) { hover.Set(true) },
		OnMouseLeave: func(core.MouseEvent) { hover.Set(false) },
		StyleFunc: func() core.Style {
			s := core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12, Padding: core.Symmetric(10, 12), CornerRadius: 9}
			switch {
			case r.Selected != nil && r.Selected():
				s.Background = colors.Accent().Faded(0.12)
			case hover.Get():
				s.Background = colors.Hover()
			}
			return s
		}}
	if r.Selected != nil {
		v.Selected = r.Selected
	}
	return v
}

// split lays a list beside an inspector.
func split(cx *core.Scope, list core.Node, inspector core.Node, width core.Points) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{Style: core.Style{Direction: core.Row, FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{list}},
		core.View{StyleFunc: func() core.Style {
			return core.Style{Width: core.Pt(width), FlexShrink: 0, Borders: core.Edges{Left: 1}, BorderColor: colors.Line(), Background: colors.Raised()}
		}, Children: []core.Node{
			ui.ScrollView{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
				core.View{Style: core.Style{Padding: core.All(20), Gap: 16}, Children: []core.Node{inspector}},
			}},
		}},
	}}
}

// scrollBody is a scrolling padded column.
func scrollBody(gap core.Points, children ...core.Node) core.Node {
	return ui.ScrollView{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Symmetric(20, 24), Gap: gap}, Children: children},
	}}
}

// toolbarRow is a section's top row: filters on the left, actions on the right.
func toolbarRow(left []core.Node, right ...core.Node) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: append(append(left,
		core.View{Style: core.Style{FlexGrow: 1}}), right...)}
}

// emptyState fills a region with an icon, a line and an optional action.
func emptyState(cx *core.Scope, icon func() *core.SVG, headline, detail string, actions ...core.Node) core.Node {
	colors := ui.ColorsOf(cx)
	children := []core.Node{
		iconTile(cx, icon, 48),
		core.Text{Content: headline, Style: core.Style{FontSize: 15, FontWeight: core.FontWeightSemibold, Margin: core.Edges{Top: 6}}},
		core.Text{Content: detail, StyleFunc: func() core.Style {
			return core.Style{Color: colors.Muted(), TextAlign: core.TextAlignCenter, MaxWidth: core.Pt(340)}
		}},
	}
	if len(actions) > 0 {
		children = append(children, core.View{Style: core.Style{Direction: core.Row, Gap: 8, Margin: core.Edges{Top: 8}}, Children: actions})
	}
	return core.View{Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 6, Padding: core.All(32), MinHeight: core.Pt(260)}, Children: children}
}

// detail is one labelled value in an inspector.
type detail struct {
	Label string
	Value string
	Mono  bool
	Copy  bool
}

// details lists labelled values in two columns, with copy buttons for the
// identifiers.
func details(cx *core.Scope, items ...detail) core.Node {
	colors := ui.ColorsOf(cx)
	rows := make([]core.Node, 0, len(items))
	for _, item := range items {
		item := item
		value := core.Text{Content: fallbackText(item.Value), MaxLines: 1, Selectable: core.SelectableOn, Style: core.Style{FontWeight: core.FontWeightMedium}}
		if item.Mono {
			value.Style = monoStyle()
		}
		row := []core.Node{
			core.View{Style: core.Style{Width: core.Pt(116), FlexShrink: 0}, Children: []core.Node{
				core.Text{Content: item.Label, StyleFunc: func() core.Style { return core.Style{Color: colors.Muted()} }},
			}},
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{value}},
		}
		if item.Copy && nonEmpty(item.Value) != "" {
			row = append(row, ui.IconButton{Icon: lucide.Copy, Label: "Copy " + strings.ToLower(item.Label), Size: 22, IconSize: 13,
				Variant: ui.IconButtonGhost, OnPress: func() { cx.SetClipboard(item.Value) }})
		}
		rows = append(rows, core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, MinHeight: core.Pt(24)}, Children: row})
	}
	return core.View{Style: core.Style{Gap: 4}, Children: rows}
}

// group is a labelled block inside an inspector or page.
func group(cx *core.Scope, name string, children ...core.Node) core.Node {
	return core.View{Style: core.Style{Gap: 8}, Children: append([]core.Node{label(cx, name)}, children...)}
}

// hairline is a thin divider.
func hairline(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{StyleFunc: func() core.Style { return core.Style{Height: core.Pt(1), Background: colors.Line()} }}
}

// chip is a small outlined tag with an icon.
func chip(cx *core.Scope, icon func() *core.SVG, text func() string) core.Node {
	colors := ui.ColorsOf(cx)
	return core.View{StyleFunc: func() core.Style {
		return core.Style{Direction: core.Row, Gap: 5, AlignItems: core.AlignCenter, Height: core.Pt(22), Padding: core.Symmetric(0, 8),
			CornerRadius: 11, BorderWidth: 1, BorderColor: colors.Line(), Color: colors.Muted(), FlexShrink: 0}
	}, Children: []core.Node{
		core.Icon{SVG: icon(), Style: core.Style{Width: core.Pt(12), Height: core.Pt(12)}},
		core.Text{ContentFunc: text, MaxLines: 1, Style: ui.TypeCaption},
	}}
}

// codeCells shows a verification code as large separate cells, split in
// halves.
func codeCells(cx *core.Scope, code string) core.Node {
	colors := ui.ColorsOf(cx)
	runes := []rune(strings.ReplaceAll(code, " ", ""))
	// Cells shrink for long codes so eight digits still fit a 320 pt panel.
	w, h, fs := core.Points(40), core.Points(50), core.Points(24)
	if len(runes) > 6 {
		w, h, fs = 30, 42, 20
	}
	cells := make([]core.Node, 0, len(runes)+1)
	for i, r := range runes {
		if len(runes) >= 6 && i == len(runes)/2 {
			cells = append(cells, core.View{StyleFunc: func() core.Style {
				return core.Style{Width: core.Pt(10), Height: core.Pt(2), Background: colors.Border(), AlignSelf: core.AlignCenter}
			}})
		}
		cells = append(cells, core.View{StyleFunc: func() core.Style {
			return core.Style{Width: core.Pt(w), Height: core.Pt(h), CornerRadius: 8, BorderWidth: 1, BorderColor: colors.Border(),
				Background: colors.Surface(), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}
		}, Children: []core.Node{core.Text{Content: string(r), Style: core.Style{FontFamily: core.FontMonospace, FontSize: fs, FontWeight: core.FontWeightSemibold}}}})
	}
	return core.View{TestID: "invite-code", Style: core.Style{Direction: core.Row, Gap: 6, AlignItems: core.AlignCenter}, Children: cells}
}
