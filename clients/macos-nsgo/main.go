// Command protos-macos is a prototype of the Protos macOS client on NSGo.
// It links the Go core in-process and builds with CGO_ENABLED=0: NSGo
// reaches AppKit through purego, so there is no FFI bridge and no dylib.
package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"
)

func main() { nsgo.Run(Root, nsgo.WindowSize(1100, 720)) }

type phase int

const (
	phaseStarting phase = iota
	phaseFailed
	phaseNeedsInit
	phaseReady
)

func Root(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	state := core.NewSignal(cx, phaseStarting)
	failure := core.NewSignal(cx, "")
	message := core.NewSignal(cx, "")
	user := core.NewSignal(cx, userInfo{})
	instances := core.NewSignalFunc[[]instanceRow](cx, nil, nil)
	section := core.NewSignal(cx, "overview")
	sidebarOpen := core.NewSignal(cx, true)

	ctx, cancel := context.WithCancel(context.Background())
	var sess *session

	// Everything that talks to the core runs off the graph's goroutine
	// and posts its result back.
	refresh := func() {
		go func() {
			u, uerr := sess.userInfo(ctx)
			rows, ierr := sess.instances(ctx)
			cx.Post(func() {
				if uerr == nil {
					user.Set(u)
				}
				if ierr != nil {
					message.Set(ierr.Error())
					return
				}
				instances.Set(rows)
			})
		}()
	}
	enterReady := func() {
		state.Set(phaseReady)
		refresh()
		go sess.watchChanges(ctx,
			func() { cx.Post(refresh) },
			func(err error) { cx.Post(func() { message.Set("change stream: " + err.Error()) }) })
	}

	go func() {
		s, err := startSession(ctx, startConfig())
		if err != nil {
			cx.Post(func() { failure.Set(err.Error()); state.Set(phaseFailed) })
			return
		}
		u, uerr := s.userInfo(ctx)
		cx.Post(func() {
			sess = s
			if uerr != nil {
				// Mirrors the Flutter client: no user yet means the
				// device still needs Init. See the report's notes.
				state.Set(phaseNeedsInit)
				return
			}
			user.Set(u)
			enterReady()
		})
	}()

	desktop.OnQuitRequest(cx, func(q *desktop.QuitRequest) {
		done := q.Defer()
		cancel()
		go func() {
			_ = sess.stop()
			done(true)
		}()
	})

	status := func() string {
		switch state.Get() {
		case phaseStarting:
			return "Starting core…"
		case phaseFailed:
			return "Core failed"
		case phaseNeedsInit:
			return "Not initialised"
		default:
			return "Core running"
		}
	}

	page := func() string {
		switch section.Get() {
		case "instances":
			return "Instances"
		default:
			return "Overview"
		}
	}

	return ui.SidebarShell{Variant: ui.SidebarShellInset,
		Open: sidebarOpen.Get, OnOpenChange: sidebarOpen.Set, ToggleLabel: "Toggle sidebar", ResizeLabel: "Resize sidebar",
		Sidebar: []core.Node{ui.Sidebar{TestID: "sidebar", Selected: section.Get, OnSelect: section.Set,
			Sections: []ui.SidebarSection{{Title: "Protos", Items: []ui.SidebarItem{
				{ID: "overview", Text: "Overview", TestID: "nav-overview"},
				{ID: "instances", Text: "Instances", TestID: "nav-instances"},
			}}}}},
		SidebarFooter: []core.Node{core.Text{ContentFunc: status, TestID: "status",
			StyleFunc: func() core.Style { return ui.TypeCaption.Merge(core.Style{Color: colors.Muted(), Padding: core.All(12)}) }}},
		Header: []core.Node{core.Text{ContentFunc: page, Style: core.Style{FontWeight: core.FontWeightSemibold}}},
		Content: []core.Node{core.View{Style: core.Style{FlexGrow: 1, Padding: core.All(24), Gap: 16}, Children: []core.Node{
			core.Show{When: func() bool { return message.Get() != "" }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: message.Get, TestID: "message",
					StyleFunc: func() core.Style { return ui.TypeCaption.Merge(core.Style{Color: cx.Palette().Warning}) }}
			}},
			core.Show{When: func() bool { return state.Get() == phaseStarting }, Then: func(*core.Scope) core.Node {
				return core.Text{Content: "Starting the Protos core…"}
			}},
			core.Show{When: func() bool { return state.Get() == phaseFailed }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return "The core failed to start: " + failure.Get() }, TestID: "failure",
					StyleFunc: func() core.Style { return core.Style{Color: cx.Palette().Danger} }}
			}},
			core.Show{When: func() bool { return state.Get() == phaseNeedsInit }, Then: func(cx *core.Scope) core.Node {
				return initView(cx, func(username, name, org string, done func(error)) {
					go func() {
						err := sess.initUser(ctx, username, name, org)
						var u userInfo
						if err == nil {
							u, err = sess.userInfo(ctx)
						}
						cx.Post(func() {
							done(err)
							if err == nil {
								user.Set(u)
								enterReady()
							}
						})
					}()
				})
			}},
			core.Show{When: func() bool { return state.Get() == phaseReady && section.Get() == "overview" }, Then: func(cx *core.Scope) core.Node {
				return overviewView(cx, user.Get, func() int { return len(instances.Get()) })
			}},
			core.Show{When: func() bool { return state.Get() == phaseReady && section.Get() == "instances" }, Then: func(cx *core.Scope) core.Node {
				return instancesView(cx, instances.Get)
			}},
		}}},
	}
}

func initView(cx *core.Scope, submit func(username, name, org string, done func(error))) core.Node {
	colors := ui.ColorsOf(cx)
	username := core.NewSignal(cx, "")
	name := core.NewSignal(cx, "")
	org := core.NewSignal(cx, "")
	busy := core.NewSignal(cx, false)
	errText := core.NewSignal(cx, "")
	field := func(label string, s *core.Signal[string], id string) core.Node {
		return core.View{Style: core.Style{Gap: 4, Width: core.Pt(320)}, Children: []core.Node{
			core.Text{Content: label, StyleFunc: func() core.Style { return ui.TypeCaption.Merge(core.Style{Color: colors.Muted()}) }},
			ui.Input{Value: s.Get, OnChange: s.Set, Placeholder: label, TestID: id},
		}}
	}
	return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
		core.Text{Content: "Create an organisation", Style: ui.TypeHeading},
		core.Text{Content: "This device has no Protos user yet. Create one to start.",
			StyleFunc: func() core.Style { return core.Style{Color: colors.Muted()} }},
		field("Username", username, "init-username"),
		field("Full name", name, "init-name"),
		field("Organisation", org, "init-org"),
		core.View{Style: core.Style{Direction: core.Row, Gap: 8}, Children: []core.Node{
			ui.Button{TestID: "init-submit",
				TextFunc: func() string {
					if busy.Get() {
						return "Creating…"
					}
					return "Create"
				},
				OnPress: func() {
					if busy.Get() {
						return
					}
					if strings.TrimSpace(username.Get()) == "" || strings.TrimSpace(org.Get()) == "" {
						errText.Set("Username and organisation are required.")
						return
					}
					busy.Set(true)
					errText.Set("")
					submit(strings.TrimSpace(username.Get()), strings.TrimSpace(name.Get()), strings.TrimSpace(org.Get()), func(err error) {
						busy.Set(false)
						if err != nil {
							errText.Set(err.Error())
						}
					})
				}},
		}},
		core.Text{ContentFunc: errText.Get, TestID: "init-error",
			StyleFunc: func() core.Style { return core.Style{Color: cx.Palette().Danger} }},
	}}
}

func overviewView(cx *core.Scope, user func() userInfo, instanceCount func() int) core.Node {
	colors := ui.ColorsOf(cx)
	row := func(label string, value func() string) core.Node {
		return core.View{Style: core.Style{Direction: core.Row, Gap: 12}, Children: []core.Node{
			core.Text{Content: label, StyleFunc: func() core.Style { return core.Style{Color: colors.Muted(), Width: core.Pt(120)} }},
			core.Text{ContentFunc: value},
		}}
	}
	return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
		core.Text{ContentFunc: func() string { return "Hello, " + firstNonEmpty(user().Name, user().Username) }, Style: ui.TypeHeading, TestID: "greeting"},
		row("Username", func() string { return user().Username }),
		row("Organisation", func() string { return user().OrganisationName }),
		row("Admin", func() string { return fmt.Sprint(user().IsAdmin) }),
		row("Instances", func() string { return fmt.Sprint(instanceCount()) }),
	}}
}

func instancesView(cx *core.Scope, rows func() []instanceRow) core.Node {
	colors := ui.ColorsOf(cx)
	cell := func(text func() string, width core.Points) core.Node {
		return core.Text{ContentFunc: text, Style: core.Style{Width: core.Pt(width)}}
	}
	at := func(r core.ListRow) instanceRow {
		all := rows()
		if i := r.Index(); i >= 0 && i < len(all) {
			return all[i]
		}
		return instanceRow{}
	}
	return core.View{Style: core.Style{FlexGrow: 1, Gap: 8}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, Gap: 12}, Children: []core.Node{
			cell(func() string { return "Name" }, 180), cell(func() string { return "Status" }, 110),
			cell(func() string { return "Public IP" }, 140), cell(func() string { return "Cloud" }, 140),
			cell(func() string { return "Location" }, 110), cell(func() string { return "Admin API" }, 120),
		}},
		core.List{
			TestID:        "instances",
			Count:         func() int { return len(rows()) },
			Key:           func(i int) any { return rows()[i].Name },
			EstimatedSize: 32,
			Empty: core.Text{Content: "No instances yet.",
				StyleFunc: func() core.Style { return core.Style{Color: colors.Muted(), Padding: core.All(12)} }},
			Row: func(cx *core.Scope, r core.ListRow) core.Node {
				return core.View{Style: core.Style{Direction: core.Row, Gap: 12, Padding: core.Symmetric(6, 0)}, Children: []core.Node{
					cell(func() string { return at(r).Name }, 180),
					cell(func() string { return at(r).Status }, 110),
					cell(func() string { return at(r).PublicIP }, 140),
					cell(func() string { return at(r).Cloud }, 140),
					cell(func() string { return at(r).Location }, 110),
					cell(func() string { return at(r).Admin }, 120),
				}}
			},
		},
	}}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
