package main

import (
	"context"
	"fmt"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// peopleView is People & Personas: the signed-in user, people and their devices,
// sovereign AI Personas (each with its own Ed25519 key & 4-tier autonomy policy),
// and this Mac's key beside the nearby mDNS invite panel.
func peopleView(cx *core.Scope, m *Model) core.Node {
	newPersonaOpen := core.NewSignal(cx, false)
	hasOrg := func() bool { return nonEmpty(m.UserInfo.Get().GetOrganisationId()) != "" }
	invite := func(joinMode string) func() {
		return func() {
			orgID := m.UserInfo.Get().GetOrganisationId()
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				resp, err := api.StartDeviceInvite(ctx, &pbApic.StartDeviceInviteRequest{OrganisationId: orgID, Channel: "mdns", JoinMode: joinMode})
				if err != nil {
					return err
				}
				m.post(func() { m.DeviceInvite.Set(resp) })
				return nil
			})
		}
	}

	userCard := core.Dynamic(func(cx *core.Scope) core.Node {
		user := m.UserInfo.Get()
		role := "Member"
		if user.GetIsAdmin() {
			role = "Admin"
		}
		return card{TestID: "user", Style: core.Style{Gap: 14}, Children: []core.Node{
			core.View{Style: core.Style{Direction: core.Row, Gap: 14, AlignItems: core.AlignCenter}, Children: []core.Node{
				ui.Avatar{Name: orText(user.GetName(), user.GetUsername()), Size: 48, Status: ui.AvatarOnline},
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
					title(func() string { return orText(user.GetName(), user.GetUsername()) }),
					caption(cx, func() string { return "@" + user.GetUsername() + " · " + user.GetOrganisationName() }),
				}},
				ui.Badge{Text: role, Variant: map[bool]ui.BadgeVariant{true: ui.BadgeAccent, false: ui.BadgeNeutral}[user.GetIsAdmin()]},
			}},
			details(cx, detail{Label: "Organisation ID", Value: user.GetOrganisationId(), Mono: true, Copy: true}),
		}}
	})

	people := core.Dynamic(func(cx *core.Scope) core.Node {
		list := m.People.Get()
		if len(list) == 0 {
			return card{TestID: "people", Children: []core.Node{caption(cx, func() string { return "No one yet" })}}
		}
		cards := make([]core.Node, 0, len(list))
		for _, person := range list {
			cards = append(cards, personCard(cx, m, person))
		}
		return core.View{TestID: "people", Style: core.Style{Gap: 12}, Children: cards}
	})

	personas := core.Dynamic(func(cx *core.Scope) core.Node {
		list := m.Personas.Get()
		if len(list) == 0 {
			return card{TestID: "personas", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10}, Children: []core.Node{
				caption(cx, func() string { return "No sovereign AI Personas yet." }),
				core.View{Style: core.Style{FlexGrow: 1}},
				button(m, "Create Persona", ui.ButtonOutline, nil, func() { newPersonaOpen.Set(true) }),
			}}
		}
		cards := make([]core.Node, 0, len(list))
		for _, p := range list {
			cards = append(cards, personaCard(cx, m, p))
		}
		return core.View{TestID: "personas", Style: core.Style{Gap: 10}, Children: cards}
	})

	sshKey := card{Style: core.Style{Gap: 8}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter}, Children: []core.Node{
			core.View{Style: core.Style{FlexGrow: 1}, Children: []core.Node{strong(func() string { return "This Mac's SSH key" })}},
			ui.IconButton{Icon: lucide.Copy, Label: "Copy SSH key", Variant: ui.IconButtonGhost, Size: 26,
				OnPress: func() { cx.SetClipboard(m.SSHKey.Get().GetPublic()) }},
		}},
		core.Text{ContentFunc: func() string { return orText(m.SSHKey.Get().GetPublic(), "n/a") }, MaxLines: 3, Selectable: core.SelectableOn, Style: monoStyle()},
	}}

	invitePanel := core.Dynamic(func(cx *core.Scope) core.Node {
		current := m.DeviceInvite.Get()
		if current == nil {
			return core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
				core.Text{Content: "Invite someone", Style: core.Style{FontSize: 16, FontWeight: core.FontWeightSemibold}},
				para(cx, "Protos advertises the invite to devices nearby. They join with the code it shows.", false),
				button(m, "Invite user", ui.ButtonPrimary, func() bool { return !hasOrg() }, invite(joinModeNewUser)),
				button(m, "Invite device", ui.ButtonOutline, func() bool { return !hasOrg() }, invite(joinModeNewDevice)),
				hairline(cx),
				core.Text{Content: "Sovereign Personas", Style: core.Style{FontSize: 16, FontWeight: core.FontWeightSemibold}},
				para(cx, "Mint an AI Persona with its own Ed25519 keypair and explicit 4-tier autonomy boundaries.", false),
				button(m, "Create Persona", ui.ButtonOutline, nil, func() { newPersonaOpen.Set(true) }),
			}}
		}
		return inviteCard(cx, m, current, invite(inviteMode(current)))
	})

	return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		split(cx, scrollBody(16,
			userCard,
			group(cx, "People & Devices", people),
			group(cx, "AI Personas", personas),
			group(cx, "Keys", sshKey),
		), invitePanel, 360),
		createPersonaSheet(m, newPersonaOpen),
	}}
}

func personaCard(cx *core.Scope, m *Model, p *pbApic.Persona) core.Node {
	personaID := p.GetId()
	setAutonomy := func(tier string) {
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.UpdatePersonaAutonomy(ctx, &pbApic.UpdatePersonaAutonomyRequest{
				PersonaId:    personaID,
				AutonomyTier: tier,
			}); err != nil {
				return err
			}
			return m.refreshPersonas(ctx, api)
		})
	}
	return card{TestID: "persona-" + personaID, Style: core.Style{Gap: 10}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter}, Children: []core.Node{
			iconTile(cx, lucide.Bot, 36),
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
				strong(func() string { return p.GetName() }),
				caption(cx, func() string {
					return joinNonEmpty(" · ", p.GetRole(), orText(p.GetHostMachineId(), "Local Core"), "key "+shortHash(p.GetPublicKey(), 10))
				}),
			}},
			ui.Badge{Text: orText(capitalize(p.GetStatus()), "Active"), Variant: ui.BadgeSuccess},
		}},
		core.Show{When: func() bool { return nonEmpty(p.GetDescription()) != "" }, Then: func(cx *core.Scope) core.Node {
			return para(cx, p.GetDescription(), false)
		}},
		core.View{Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter}, Children: []core.Node{
			caption(cx, func() string { return "Autonomy" }),
			core.View{Style: core.Style{Width: core.Pt(200)}, Children: []core.Node{
				ui.Select[string]{
					TestID:   "autonomy-" + personaID,
					Value:    func() string { return p.GetAutonomyTier() },
					OnChange: setAutonomy,
					Options: []ui.Option[string]{
						{Value: "autonomous", Label: "Autonomous"},
						{Value: "ask_first", Label: "Ask first"},
						{Value: "two_device", Label: "Two-device confirm"},
						{Value: "never", Label: "Paused / Never"},
					},
				},
			}},
			core.View{Style: core.Style{FlexGrow: 1}},
			ui.Button{Text: "Open Chat", Variant: ui.ButtonGhost, Size: ui.SizeSmall, OnPress: func() { m.Select(SectionChat) }},
		}},
	}}
}

func createPersonaSheet(m *Model, open *core.Signal[bool]) core.Node {
	return core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
		name := core.NewSignal(cx, "")
		role := core.NewSignal(cx, "Space Operator")
		desc := core.NewSignal(cx, "")
		tier := core.NewSignal(cx, "ask_first")
		create := func() {
			req := &pbApic.CreatePersonaRequest{
				SpaceId:      m.EffectiveSpaceID(),
				Name:         nonEmpty(name.Get()),
				Role:         nonEmpty(role.Get()),
				Description:  nonEmpty(desc.Get()),
				AutonomyTier: tier.Get(),
			}
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				if _, err := api.CreatePersona(ctx, req); err != nil {
					return err
				}
				m.post(func() { open.Set(false) })
				return m.refreshPersonas(ctx, api)
			})
		}
		return ui.Dialog{
			Open: open.Get, OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
			TestID: "create-persona-sheet", Title: "Mint a Sovereign Persona",
			Description: "Receives its own Ed25519 key identity and signs its actions in Swarmion.",
			Style:       core.Style{Width: core.Pt(460)},
			Children: []core.Node{core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
				field(cx, "Name", name, 0, func(in *ui.Input) { in.Placeholder = "Backup Watch, Family Librarian…" }),
				field(cx, "Role", role, 0),
				field(cx, "Description", desc, 0, func(in *ui.Input) { in.Placeholder = "What this Persona owns and checks" }),
				core.View{Style: core.Style{Gap: 6}, Children: []core.Node{
					caption(cx, func() string { return "Autonomy tier" }),
					segmented([]kv{{"autonomous", "Autonomous"}, {"ask_first", "Ask first"}, {"two_device", "2-Device"}, {"never", "Never"}}, tier, nil, nil),
				}},
			}}},
			Footer: []core.Node{
				button(m, "Cancel", ui.ButtonGhost, nil, func() { open.Set(false) }),
				button(m, "Create Persona", ui.ButtonPrimary, func() bool { return nonEmpty(name.Get()) == "" }, create),
			},
		}
	}}
}

func inviteCard(cx *core.Scope, m *Model, invite *pbApic.StartDeviceInviteResponse, again func()) core.Node {
	now := core.NewSignal(cx, time.Now())
	ticker, done := time.NewTicker(time.Second), make(chan struct{})
	cx.Cleanup(func() {
		ticker.Stop()
		close(done)
	})
	go func() {
		for {
			select {
			case t := <-ticker.C:
				m.post(func() { now.Set(t) })
			case <-done:
				return
			}
		}
	}()
	remaining := func() time.Duration {
		_ = now.Get()
		if invite.GetExpiresAtUnix() == 0 {
			return -1
		}
		return time.Until(time.Unix(invite.GetExpiresAtUnix(), 0)).Round(time.Second)
	}
	who := "a new person"
	if inviteMode(invite) == joinModeNewDevice {
		who = "your new device"
	}
	return core.View{TestID: "invite-" + inviteMode(invite), Style: core.Style{Gap: 14, AlignItems: core.AlignCenter}, Children: []core.Node{
		core.Text{Content: "Invite for " + who, Style: core.Style{FontSize: 16, FontWeight: core.FontWeightSemibold}},
		para(cx, "On the other device, open Protos, choose Join, pick this organisation and enter:", true),
		core.Dynamic(func(cx *core.Scope) core.Node {
			if code := nonEmpty(invite.GetVerificationCode()); code != "" {
				return codeCells(cx, code)
			}
			return caption(cx, func() string { return "Invite active" })
		}),
		dotLabel(cx, func() tone {
			if r := remaining(); r == 0 || r < -1 {
				return toneWarn
			}
			return toneBusy
		}, func() string {
			r := remaining()
			channel := orText(invite.GetChannel(), "mdns")
			switch {
			case r == -1:
				return "Advertised over " + channel
			case r <= 0:
				return "Expired"
			}
			return fmt.Sprintf("Advertised over %s · expires in %d:%02d", channel, int(r.Minutes()), int(r.Seconds())%60)
		}),
		core.View{Style: core.Style{Direction: core.Row, Gap: 8}, Children: []core.Node{
			button(m, "Copy code", ui.ButtonOutline, func() bool { return nonEmpty(invite.GetVerificationCode()) == "" }, func() { cx.SetClipboard(invite.GetVerificationCode()) }),
			button(m, "New code", ui.ButtonGhost, nil, again),
			button(m, "Done", ui.ButtonGhost, nil, func() {
				m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
					_, err := api.StopDeviceInvite(ctx, &pbApic.StopDeviceInviteRequest{InviteId: invite.GetInviteId(), Channel: invite.GetChannel()})
					m.post(func() { m.DeviceInvite.Set(nil) })
					return err
				})
			}),
		}},
	}}
}

func personCard(cx *core.Scope, m *Model, person *pbApic.Person) core.Node {
	status := ui.AvatarOffline
	if person.GetDevicesOnline() > 0 {
		status = ui.AvatarOnline
	}
	keys := map[string]string{}
	for _, d := range m.Devices.Get() {
		keys[d.GetId()] = d.GetPublicKeyWireguard()
	}
	rows := []core.Node{
		core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter, Padding: core.Symmetric(12, 14)}, Children: []core.Node{
			ui.Avatar{Name: orText(person.GetName(), person.GetUsername()), Size: 36, Status: status},
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
				strong(func() string { return orText(person.GetName(), person.GetUsername()) }),
				caption(cx, func() string {
					return joinNonEmpty(" · ", "@"+person.GetUsername(), fmt.Sprintf("%d of %d devices online", person.GetDevicesOnline(), len(person.GetDevices())))
				}),
			}},
			core.Show{When: func() bool { return person.GetYou() }, Then: func(cx *core.Scope) core.Node {
				return ui.Badge{Text: "You", Variant: ui.BadgeAccent}
			}},
			core.Show{When: func() bool { return person.GetDisabled() }, Then: func(cx *core.Scope) core.Node {
				return ui.Badge{Text: "Disabled", Variant: ui.BadgeNeutral}
			}},
		}},
	}
	for _, device := range person.GetDevices() {
		device := device
		state := "Offline"
		switch {
		case device.GetThisDevice():
			state = "This Mac"
		case device.GetOnline():
			state = "Online"
		}
		row := []core.Node{
			dot(cx, func() tone {
				if device.GetOnline() {
					return toneOK
				}
				return toneNeutral
			}),
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
				core.Text{Content: orText(device.GetName(), "Unnamed device"), MaxLines: 1},
			}},
			caption(cx, func() string { return state }),
		}
		if key := keys[device.GetId()]; key != "" {
			row = append(row, ui.IconButton{Icon: lucide.Key, Label: "Copy WireGuard key", Variant: ui.IconButtonGhost, Size: 26,
				OnPress: func() { cx.SetClipboard(key) }})
		}
		row = append(row, ui.IconButton{Icon: lucide.Copy, Label: "Copy device ID", Variant: ui.IconButtonGhost, Size: 26,
			OnPress: func() { cx.SetClipboard(device.GetId()) }})
		rows = append(rows, hairline(cx), core.View{TestID: "device-" + device.GetName(),
			Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter, Padding: core.Edges{Top: 8, Bottom: 8, Left: 62, Right: 10}},
			Children: row})
	}
	return card{TestID: "person-" + person.GetUsername(), Style: core.Style{Padding: core.All(0), Gap: 0}, Children: rows}
}
