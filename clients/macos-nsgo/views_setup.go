package main

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// initializationView is the guided setup: create an organisation here, or
// join one nearby as a new device or a new user.
func initializationView(cx *core.Scope, m *Model) core.Node {
	colors := ui.ColorsOf(cx)
	username := core.NewSignal(cx, "")
	name := core.NewSignal(cx, "")
	organisation := core.NewSignal(cx, "home")
	code := core.NewSignal(cx, "")
	mode := core.NewSignal(cx, "create")
	intent := core.NewSignal(cx, joinModeNewDevice)
	selectedNearby := core.NewSignal(cx, "")

	nearbyRows := func() []*pbApic.NearbyOrganisation {
		if mode.Get() != "join" {
			return nil
		}
		// The core keeps only invites that accept this kind of join.
		return m.Nearby.Get()
	}
	selected := func() *pbApic.NearbyOrganisation {
		for _, org := range nearbyRows() {
			if nearbyRowID(org) == selectedNearby.Get() {
				return org
			}
		}
		return nil
	}
	requiresUser := func() bool { return mode.Get() == "create" || intent.Get() == joinModeNewUser }
	ready := func() bool { return m.Running() }
	canCreate := func() bool {
		return nonEmpty(username.Get()) != "" && nonEmpty(name.Get()) != "" && nonEmpty(organisation.Get()) != "" && ready()
	}
	canJoin := func() bool {
		return (!requiresUser() || (nonEmpty(username.Get()) != "" && nonEmpty(name.Get()) != "")) &&
			nonEmpty(code.Get()) != "" && selected() != nil && ready()
	}
	scan := func() {
		joinIntent := intent.Get()
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			resp, err := api.ListNearbyOrganisations(ctx, &pbApic.ListNearbyOrganisationsRequest{Channel: "mdns", JoinMode: joinIntent})
			if err != nil {
				return err
			}
			m.post(func() { m.Nearby.Set(resp.GetOrganisations()) })
			return nil
		})
	}
	create := func() {
		if !canCreate() {
			return
		}
		req := &pbApic.InitRequest{Username: nonEmpty(username.Get()), Name: nonEmpty(name.Get()), Organisation: nonEmpty(organisation.Get())}
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.Init(ctx, req); err != nil {
				return err
			}
			m.post(m.LeaveInitialization)
			return nil
		})
	}
	join := func() {
		org := selected()
		if org == nil || !canJoin() {
			return
		}
		newUser := intent.Get() == joinModeNewUser
		req := &pbApic.JoinOrganisationRequest{OrganisationId: org.GetOrganisationId(), PeerId: org.GetPeerId(), InviteId: org.GetInviteId(),
			Channel: orText(org.GetChannel(), "mdns"), VerificationCode: nonEmpty(code.Get()), JoinMode: intent.Get()}
		if newUser {
			req.Username, req.Name = nonEmpty(username.Get()), nonEmpty(name.Get())
		}
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.JoinOrganisation(ctx, req); err != nil {
				return err
			}
			m.post(m.LeaveInitialization)
			return nil
		})
	}
	usernameLabel := func() string {
		if mode.Get() != "join" {
			return "Username"
		}
		if intent.Get() == joinModeNewUser {
			return "New username"
		}
		return "Existing username"
	}

	choose := func(v string) {
		if mode.Get() == v {
			return
		}
		mode.Set(v)
		selectedNearby.Set("")
		if v == "join" {
			scan()
		}
	}
	choice := func(v string, icon func() *core.SVG, head, sub string) core.Node {
		return card{TestID: "seg-" + v, Label: head, Selected: func() bool { return mode.Get() == v }, OnPress: func() { choose(v) },
			Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12, Padding: core.All(16)},
			Children: []core.Node{
				iconTile(cx, icon, 38),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
					strong(func() string { return head }), caption(cx, func() string { return sub }),
				}},
			}}
	}
	nearbyList := core.Dynamic(func(cx *core.Scope) core.Node {
		orgs := nearbyRows()
		if len(orgs) == 0 {
			return card{TestID: "nearby", Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter}, Children: []core.Node{
				ui.Spinner{Size: 14, Label: "Scanning"},
				caption(cx, func() string { return "Looking for invites nearby. Start an invite on the other device." }),
			}}
		}
		rows := make([]core.Node, 0, len(orgs))
		for _, org := range orgs {
			org := org
			id := nearbyRowID(org)
			rows = append(rows, listRow{TestID: "nearby-" + org.GetOrganisationName(), Label: org.GetOrganisationName(),
				Selected: func() bool { return selectedNearby.Get() == id }, OnPress: func() { selectedNearby.Set(id) },
				Children: []core.Node{
					monogram(org.GetOrganisationName(), 30),
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
						strong(func() string { return orText(org.GetOrganisationName(), "Organisation") }),
						caption(cx, func() string {
							return joinNonEmpty(" · ", "from "+orText(org.GetDeviceName(), "a device"), joinModeLabel(org.GetJoinMode()), orText(org.GetChannel(), "mdns"))
						}),
					}},
				}})
		}
		return card{TestID: "nearby", Style: core.Style{Padding: core.All(4), Gap: 2}, Children: rows}
	})

	return ui.ScrollView{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{AlignItems: core.AlignCenter, Padding: core.Edges{Top: 48, Left: 24, Right: 24, Bottom: 24}}, Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pct(100), MaxWidth: core.Pt(620), Gap: 18}, Children: []core.Node{
				core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
					core.Text{Content: "Set up Protos on this Mac", Style: core.Style{FontSize: 26, FontWeight: core.FontWeightSemibold}},
					core.Text{Content: "Start a new organisation, or join one that someone nearby is inviting you to.", StyleFunc: func() core.Style { return core.Style{Color: colors.Muted()} }},
				}},
				core.View{Style: core.Style{Direction: core.Row, Gap: 12}, Children: []core.Node{
					choice("create", lucide.Plus, "Create an organisation", "This Mac becomes its first machine."),
					choice("join", lucide.Users, "Join nearby", "As a new person, or another device of yours."),
				}},
				core.Show{When: func() bool { return mode.Get() == "join" }, Then: func(cx *core.Scope) core.Node {
					return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
						core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{
							core.View{Style: core.Style{FlexGrow: 1}, Children: []core.Node{label(cx, "Invites nearby")}},
							segmented([]kv{{joinModeNewDevice, "My device"}, {joinModeNewUser, "New person"}}, intent, nil, func(string) {
								selectedNearby.Set("")
								m.Nearby.Set(nil)
								scan()
							}),
							button(m, "Scan", ui.ButtonGhost, func() bool { return !ready() }, scan),
						}},
						nearbyList,
						field(cx, "Invite code", code, 0, onSubmit(join), func(in *ui.Input) {
							in.KeyboardType = core.KeyboardNumber
							in.Placeholder = "The code shown on the inviting device"
						}),
					}}
				}},
				core.Show{When: requiresUser, Then: func(cx *core.Scope) core.Node {
					return core.View{Style: core.Style{Direction: core.Row, Gap: 12}, Children: []core.Node{
						core.View{Style: core.Style{Gap: 4, FlexGrow: 1, FlexBasis: core.Pt(0)}, Children: []core.Node{
							core.Text{ContentFunc: usernameLabel, Style: ui.TypeCaption.Merge(core.Style{Color: colors.Muted()})},
							ui.Input{Value: username.Get, OnChange: username.Set, PlaceholderFunc: usernameLabel, TestID: "init-username"},
						}},
						core.View{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0)}, Children: []core.Node{
							field(cx, "Name", name, 0, onSubmit(func() {
								if mode.Get() == "join" {
									join()
								}
							})),
						}},
					}}
				}},
				core.Show{When: func() bool { return mode.Get() == "create" }, Then: func(cx *core.Scope) core.Node {
					return field(cx, "Organisation", organisation, 0, onSubmit(create))
				}},
				core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Margin: core.Edges{Top: 4}}, Children: []core.Node{
					button(m, "Check again", ui.ButtonGhost, func() bool { return !ready() }, func() { m.Run(m.CheckInitialization) }),
					core.View{Style: core.Style{FlexGrow: 1}},
					core.Show{When: func() bool { return mode.Get() == "create" }, Then: func(*core.Scope) core.Node {
						return button(m, "Create organisation", ui.ButtonPrimary, func() bool { return !canCreate() }, create)
					}, Else: func(*core.Scope) core.Node {
						return button(m, "Join organisation", ui.ButtonPrimary, func() bool { return !canJoin() }, join)
					}},
				}},
			}},
		}},
	}}
}
