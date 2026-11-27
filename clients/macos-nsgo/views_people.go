package main

import (
	"context"
	"fmt"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// peopleView shows the signed-in user, everyone in the organisation with
// their devices and who is online, and this device's key, beside the invite
// panel, where an invite's code shows large until it expires.
func peopleView(cx *core.Scope, m *Model) core.Node {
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
			}}
		}
		return inviteCard(cx, m, current, invite(inviteMode(current)))
	})

	return split(cx, scrollBody(16,
		userCard,
		group(cx, "People", people),
		group(cx, "Keys", sshKey),
	), invitePanel, 360)
}

// inviteCard shows an active invite's code and how long it stays valid.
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
				// Done withdraws the invite so nearby devices stop seeing it.
				m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
					_, err := api.StopDeviceInvite(ctx, &pbApic.StopDeviceInviteRequest{InviteId: invite.GetInviteId(), Channel: invite.GetChannel()})
					m.post(func() { m.DeviceInvite.Set(nil) })
					return err
				})
			}),
		}},
	}}
}

// personCard is one person with their devices; a dot shows which are online.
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
