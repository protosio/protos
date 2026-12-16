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

// commandPalette (⌘K) reaches every Space, app, machine, place and command.
func commandPalette(m *Model) core.Node {
	items := func() []base.CommandItem {
		var out []base.CommandItem
		out = append(out, base.CommandItem{ID: "space:", Label: "Switch to All Spaces", Group: "Spaces", Icon: lucide.Layers()})
		for _, sp := range m.Spaces.Get() {
			out = append(out, base.CommandItem{
				ID:          "space:" + sp.GetId(),
				Label:       "Switch to Space: " + sp.GetName(),
				Group:       "Spaces",
				Description: spaceKindLabel(sp.GetKind()),
				Icon:        lucide.Folder(),
				Keywords:    []string{sp.GetName(), sp.GetKind()},
			})
		}
		for _, app := range m.Apps.Get() {
			if app.GetUrl() != "" {
				out = append(out, base.CommandItem{ID: "open:" + app.GetUrl(), Label: "Open " + app.GetName(), Group: "Open",
					Description: orText(app.GetReachability(), app.GetUrl()), Icon: lucide.ExternalLink(), Keywords: []string{app.GetName()}})
			}
			out = append(out, base.CommandItem{ID: "app:" + app.GetName(), Label: app.GetName(), Group: "Apps",
				Description: joinNonEmpty(" · ", appModeLabel(app.GetAppMode()), humanize(appState(app)), app.GetInstanceName()), Icon: lucide.LayoutGrid(),
				Keywords: []string{app.GetInstaller(), app.GetIp(), app.GetSpaceId()}})
		}
		for _, inst := range m.Instances.Get() {
			out = append(out, base.CommandItem{ID: "machine:" + inst.GetName(), Label: inst.GetName(), Group: "Machines",
				Description: machinePlace(inst), Icon: lucide.Server(), Keywords: []string{inst.GetPublicIp(), inst.GetInternalIp()}})
		}
		out = append(out,
			base.CommandItem{ID: "cmd:create-space", Label: "Create Space…", Group: "Commands", Icon: lucide.Plus()},
			base.CommandItem{ID: "cmd:catalog", Label: "Browse App Catalog", Group: "Commands", Icon: lucide.Sparkles()},
			base.CommandItem{ID: "cmd:install", Label: "Install custom app…", Group: "Commands", Icon: lucide.Plus()},
			base.CommandItem{ID: "cmd:deploy", Label: "Add machine…", Group: "Commands", Icon: lucide.Server()},
			base.CommandItem{ID: "cmd:provider", Label: "Add cloud account…", Group: "Commands", Icon: lucide.Cloud()},
			base.CommandItem{ID: "cmd:snapshot", Label: "Create verified Continuity snapshot", Group: "Commands", Icon: lucide.ShieldCheck()},
			base.CommandItem{ID: "cmd:checkpoint", Label: "Create Swarmion epoch checkpoint", Group: "Commands", Icon: lucide.GitBranch()},
			base.CommandItem{ID: "cmd:sql", Label: "Open History SQL Query (AS OF)", Group: "Commands", Icon: lucide.Database()},
			base.CommandItem{ID: "cmd:invite-user", Label: "Invite someone", Group: "Commands", Icon: lucide.UserPlus()},
			base.CommandItem{ID: "cmd:invite-device", Label: "Add one of your devices", Group: "Commands", Icon: lucide.Laptop()},
			base.CommandItem{ID: "cmd:refresh", Label: "Refresh everything", Group: "Commands", Icon: lucide.RefreshCw(), Shortcut: "⌘R"},
		)
		for _, section := range allSections {
			out = append(out, base.CommandItem{ID: "go:" + string(section), Label: "Go to " + section.Label(), Group: "Places", Icon: sectionIcon(section)()})
		}
		return out
	}
	run := func(id string) {
		m.PaletteOpen.Set(false)
		kind, value, _ := strings.Cut(id, ":")
		switch kind {
		case "space":
			m.SelectSpace(value)
		case "open":
			m.cx.OpenURL(value, nil)
		case "app":
			m.AppsTab.Set("installed")
			m.Select(SectionApps)
			m.SelectedApp.Set(value)
		case "machine":
			m.MachinesTab.Set("machines")
			m.Select(SectionMachines)
			m.SelectedMachine.Set(value)
		case "go":
			m.Select(Section(value))
		case "cmd":
			switch value {
			case "create-space":
				m.CreateSpaceOpen.Set(true)
			case "catalog":
				m.AppsTab.Set("catalog")
				m.Select(SectionApps)
			case "install":
				m.Select(SectionApps)
				m.InstallOpen.Set(true)
			case "deploy":
				m.MachinesTab.Set("machines")
				m.Select(SectionMachines)
				m.DeployOpen.Set(true)
			case "provider":
				m.MachinesTab.Set("providers")
				m.Select(SectionMachines)
				m.ProviderOpen.Set(true)
			case "snapshot":
				spaceID := m.EffectiveSpaceID()
				m.Select(SectionContinuity)
				m.Press(action{Key: "palette-snapshot", Label: "Create Snapshot"}, func() {
					m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
						if _, err := api.CreateContinuitySnapshot(ctx, &pbApic.CreateContinuitySnapshotRequest{
							SpaceId: spaceID,
							Label:   "Palette checkpoint",
						}); err != nil {
							return err
						}
						_ = m.refreshContinuity(ctx, api)
						return m.refreshHistory(ctx, api)
					})
				})
			case "checkpoint":
				m.Select(SectionHistory)
				m.Press(action{Key: "palette-checkpoint", Label: "Create checkpoint"}, func() {
					m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
						if _, err := api.CreateEpochCheckpoint(ctx, &pbApic.CreateEpochCheckpointRequest{}); err != nil {
							return err
						}
						return m.refreshHistory(ctx, api)
					})
				})
			case "invite-user", "invite-device":
				mode := joinModeNewUser
				if value == "invite-device" {
					mode = joinModeNewDevice
				}
				m.Select(SectionPeople)
				orgID := m.UserInfo.Get().GetOrganisationId()
				m.Press(action{Key: "palette-invite", Label: "Invite user"}, func() {
					m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
						resp, err := api.StartDeviceInvite(ctx, &pbApic.StartDeviceInviteRequest{OrganisationId: orgID, Channel: "mdns", JoinMode: mode})
						if err != nil {
							return err
						}
						m.post(func() { m.DeviceInvite.Set(resp) })
						return nil
					})
				})
			case "sql":
				m.HistoryTab.Set("sql")
				m.Select(SectionHistory)
			case "refresh":
				m.Run(m.refreshAll)
			}
		}
	}
	return ui.CommandDialog{TestID: "palette", Open: m.PaletteOpen.Get, OnOpenChange: func(open bool, _ base.Reason) { m.PaletteOpen.Set(open) },
		Command: ui.Command{Items: items, Placeholder: "Switch Space, open an app, query History, or run a command", SearchLabel: "Search Protos",
			Label: "Command palette", Empty: "Nothing matches", AutoFocus: true, OnSelect: run}}
}
