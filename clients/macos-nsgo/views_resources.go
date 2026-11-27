package main

import (
	"context"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// provisionersView is Providers: the clouds and local hosts machines are
// created at. Adding one asks for exactly the credentials its type needs.
func provisionersView(cx *core.Scope, m *Model) core.Node {
	confirm := core.NewSignal(cx, "")
	remove := func(name string) {
		m.Press(action{Key: "btn-remove", Label: "Remove"}, func() {
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				if _, err := api.RemoveProvisioner(ctx, &pbApic.RemoveProvisionerRequest{Name: name}); err != nil {
					return err
				}
				return m.refreshProvisioners(ctx, api)
			})
		})
	}
	cards := core.Dynamic(func(cx *core.Scope) core.Node {
		list := m.Provisioners.Get()
		if len(list) == 0 {
			return emptyState(cx, lucide.Cloud, "No providers yet", "A provider is where new machines are created: a cloud account or this Mac.",
				button(m, "Add provider", ui.ButtonPrimary, nil, func() { m.ProviderOpen.Set(true) }))
		}
		nodes := make([]core.Node, 0, len(list))
		for _, p := range list {
			p := p
			name := p.GetName()
			nodes = append(nodes, card{TestID: "provider-" + name, Style: core.Style{Width: core.Pt(320)}, Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter}, Children: []core.Node{
					iconTile(cx, lucide.Cloud, 34),
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
						strong(func() string { return name }),
						caption(cx, func() string { return p.GetType().GetName() }),
					}},
					ui.IconButton{Icon: lucide.Trash, Label: "Remove " + name, Variant: ui.IconButtonGhost, Size: 28,
						Tint: func() core.Color { return cx.Palette().Danger }, OnPress: func() { confirm.Set(name) }},
				}},
				caption(cx, func() string {
					return orText(strings.Join(p.GetSupportedLocations(), ", "), "No locations reported")
				}),
			}})
		}
		return core.View{TestID: "provider-cards", Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 12}, Children: nodes}
	})
	types := core.Dynamic(func(cx *core.Scope) core.Node {
		list := m.SupportedProvs.Get()
		if len(list) == 0 {
			return caption(cx, func() string { return "No types" })
		}
		nodes := make([]core.Node, 0, len(list))
		for _, t := range list {
			t := t
			nodes = append(nodes, core.View{Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter, Padding: core.Symmetric(6, 0)}, Children: []core.Node{
				core.View{Style: core.Style{Width: core.Pt(160)}, Children: []core.Node{strong(func() string { return t.GetName() })}},
				caption(cx, func() string { return orText(strings.Join(t.GetAuthenticationFields(), ", "), "No credentials needed") }),
			}})
		}
		return card{TestID: "provisioner-types", Style: core.Style{Gap: 0}, Children: nodes}
	})
	return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 14, Left: 24, Right: 24, Bottom: 0}}, Children: []core.Node{
			toolbarRow(nil, button(m, "Add provider", ui.ButtonPrimary, nil, func() { m.ProviderOpen.Set(true) })),
		}},
		scrollBody(20, core.View{TestID: "provisioners", Children: []core.Node{cards}}, group(cx, "Supported types", types)),
		providerSheet(m),
		ui.AlertDialog{Open: func() bool { return confirm.Get() != "" }, OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				confirm.Set("")
			}
		}, TitleFunc: func() string { return "Remove " + confirm.Get() + "?" },
			Description: "Machines already created there keep running, but you can no longer add new ones through it.",
			Actions: []ui.AlertAction{
				{Text: "Cancel", Role: core.AlertCancel},
				{Text: "Remove", Role: core.AlertDestructive, Variant: ui.ButtonDanger, TestID: "btn-confirm-remove", OnPress: func() { remove(confirm.Get()) }},
			}},
	}}
}

// providerSheet adds a provider of a supported type, with one field per
// credential the type asks for.
func providerSheet(m *Model) core.Node {
	return core.Show{When: m.ProviderOpen.Get, Then: func(cx *core.Scope) core.Node {
		name := core.NewSignal(cx, "")
		kind := core.NewSignal(cx, "")
		creds := core.NewSignalFunc(cx, map[string]string{}, nil)
		fieldsOf := func() []string {
			for _, t := range m.SupportedProvs.Get() {
				if t.GetName() == kind.Get() {
					return t.GetAuthenticationFields()
				}
			}
			return nil
		}
		add := func() {
			req := &pbApic.AddProvisionerRequest{Name: nonEmpty(name.Get()), Type: kind.Get(), Credentials: map[string]string{}}
			for _, f := range fieldsOf() {
				if v := nonEmpty(creds.Get()[f]); v != "" {
					req.Credentials[f] = v
				}
			}
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				if _, err := api.AddProvisioner(ctx, req); err != nil {
					return err
				}
				m.post(func() { m.ProviderOpen.Set(false) })
				return m.refreshProvisioners(ctx, api)
			})
		}
		return ui.Dialog{Open: m.ProviderOpen.Get, OnOpenChange: func(open bool, _ base.Reason) { m.ProviderOpen.Set(open) }, TestID: "provider-sheet",
			Title: "Add provider", Description: "Where new machines are created.", Style: core.Style{Width: core.Pt(480)},
			Children: []core.Node{core.View{Style: core.Style{Gap: 14}, Children: []core.Node{
				field(cx, "Name", name, 0),
				core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
					caption(cx, func() string { return "Type" }),
					ui.Select[string]{TestID: "select-provider-type", Value: kind.Get, OnChange: func(v string) {
						kind.Set(v)
						creds.Set(map[string]string{})
					}, Placeholder: "Choose a type",
						OptionsFunc: func() []ui.Option[string] {
							var options []ui.Option[string]
							for _, t := range m.SupportedProvs.Get() {
								options = append(options, ui.Option[string]{Value: t.GetName(), Label: t.GetName()})
							}
							return options
						}},
				}},
				core.Dynamic(func(cx *core.Scope) core.Node {
					fields := fieldsOf()
					if len(fields) == 0 {
						return nil
					}
					nodes := []core.Node{label(cx, "Credentials")}
					for _, f := range fields {
						f := f
						secret := hasAny(strings.ToLower(f), "secret", "token", "password", "key")
						nodes = append(nodes, core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
							caption(cx, func() string { return f }),
							ui.Input{TestID: "cred-" + f, Placeholder: f, Masked: secret,
								Value: func() string { return creds.Get()[f] },
								OnChange: func(v string) {
									creds.Update(func(c map[string]string) map[string]string {
										next := make(map[string]string, len(c)+1)
										for k, val := range c {
											next[k] = val
										}
										next[f] = v
										return next
									})
								}},
						}})
					}
					return core.View{Style: core.Style{Gap: 10}, Children: nodes}
				}),
			}}},
			Footer: []core.Node{
				button(m, "Cancel", ui.ButtonGhost, nil, func() { m.ProviderOpen.Set(false) }),
				button(m, "Add", ui.ButtonPrimary, func() bool { return nonEmpty(name.Get()) == "" || kind.Get() == "" }, add),
			},
		}
	}}
}
