package main

import "github.com/nsgo-dev/nsgo/core"

// protosTheme is the client's look in both appearances: cool, slightly blue
// neutrals with one cobalt accent for selection and primary actions. Green,
// amber and red are kept for state (healthy, attention, failing).
func protosTheme() *core.Theme {
	t := core.DefaultTheme()
	text, dark := core.RGB(0x12151b), core.RGB(0xe7eaf0)

	light := &t.Light
	light.Background, light.Surface = core.RGB(0xf4f5f8), core.RGB(0xffffff)
	light.SurfaceHover, light.SurfacePressed = text.Faded(0.06), text.Faded(0.11)
	light.Border, light.Text, light.TextMuted = core.RGB(0xd3d8e0), text, core.RGB(0x5a6472)
	light.Accent, light.AccentHover, light.AccentPressed, light.AccentText = core.RGB(0x3552f2), core.RGB(0x2b47dc), core.RGB(0x233cc2), core.RGB(0xffffff)
	light.Danger, light.Warning, light.Success = core.RGB(0xcf3b3b), core.RGB(0xb77a06), core.RGB(0x15915a)
	light.Selection, light.Focus, light.Scrollbar = core.RGBA(0x3552f2, 0.20), core.RGBA(0x3552f2, 0.55), text.Faded(0.28)
	for name, c := range map[string]core.Color{
		"inset": core.RGB(0xeef0f4), "raised": core.RGB(0xffffff), "field": core.RGB(0xffffff), "fieldBorder": core.RGB(0xd3d8e0),
		"line": core.RGB(0xe4e7ed), "faint": core.RGB(0x8b94a1), "accentFill": core.RGB(0x3552f2),
		"light": text, "onLight": core.RGB(0xffffff), "track": text.Faded(0.20), "knob": core.RGB(0xffffff),
		"code": core.RGB(0x1d2230), "info": core.RGB(0x2f6fd6), "down": core.RGB(0xcf3b3b),
		"sidebar": core.RGB(0xebeef3), "sidebar-border": core.RGB(0xe4e7ed),
	} {
		light.SetColor(name, c)
	}

	darkP := &t.Dark
	darkP.Background, darkP.Surface = core.RGB(0x0b0d11), core.RGB(0x13161c)
	darkP.SurfaceHover, darkP.SurfacePressed = dark.Faded(0.06), dark.Faded(0.11)
	darkP.Border, darkP.Text, darkP.TextMuted = core.RGB(0x2b313b), dark, core.RGB(0x98a1ae)
	darkP.Accent, darkP.AccentHover, darkP.AccentPressed, darkP.AccentText = core.RGB(0x8196ff), core.RGB(0x93a5ff), core.RGB(0x6f84ec), core.RGB(0x0b0d11)
	darkP.Danger, darkP.Warning, darkP.Success = core.RGB(0xf37272), core.RGB(0xf0b43c), core.RGB(0x3fcf8e)
	darkP.Selection, darkP.Focus, darkP.Scrollbar = core.RGBA(0x8196ff, 0.24), core.RGBA(0x8196ff, 0.8), dark.Faded(0.30)
	for name, c := range map[string]core.Color{
		"inset": core.RGB(0x0f1216), "raised": core.RGB(0x1a1e25), "field": core.RGB(0x101318), "fieldBorder": core.RGB(0x2b313b),
		"line": core.RGB(0x21262e), "faint": core.RGB(0x69727f), "accentFill": core.RGB(0x8196ff),
		"light": dark, "onLight": core.RGB(0x0b0d11), "track": dark.Faded(0.24), "knob": core.RGB(0xf4f6fa),
		"code": core.RGB(0xdfe4ec), "info": core.RGB(0x7ea8ff), "down": core.RGB(0xf37272),
		"sidebar": core.RGB(0x101318), "sidebar-border": core.RGB(0x21262e),
	} {
		darkP.SetColor(name, c)
	}
	t.Radius = 8
	return t
}
