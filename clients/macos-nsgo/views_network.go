package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// networkView puts this device's exit route first, in plain words: pick the
// machine your traffic leaves from. The interface state, observed routes,
// addresses, DNS, WireGuard peers and every device's exit routes fold away
// under Advanced.
func networkView(cx *core.Scope, m *Model) core.Node {
	inspect := core.NewSignal(cx, "")
	routeInstance := core.NewSignal(cx, "")
	dns := core.NewSignal(cx, "")
	cidrs := core.NewSignal(cx, "")
	advanced := core.NewSignal(cx, false)
	tab := core.NewSignal(cx, "routes")
	state := func() *pbApic.NetworkState { return m.NetworkState.Get() }
	reload := func(ctx context.Context, api pbApic.ProtosClientApiClient, target string, supported, enabled bool) error {
		return m.refreshNetworkFor(target, supported, enabled)(ctx, api)
	}
	activeRoute := func() *pbApic.ExitRoute {
		for _, r := range m.ExitRoutes.Get() {
			if toneOf(r.GetStatus()) != toneBad && r.GetStatus() != "" {
				return r
			}
		}
		return nil
	}
	setRoute := func() {
		req := &pbApic.SetExitRouteRequest{Instance: routeInstance.Get(), DnsServer: nonEmpty(dns.Get()), Cidrs: routeCIDRs(cidrs.Get())}
		target, supported, enabled := nonEmpty(inspect.Get()), m.SupportsNetwork(), m.NetworkEnabled()
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			resp, err := api.SetExitRoute(ctx, req)
			if err != nil {
				return err
			}
			out := routeOutput(resp.GetRoute())
			m.post(func() { m.OutputText.Set(out) })
			return reload(ctx, api, target, supported, enabled)
		})
	}
	clearRoute := func() {
		target, supported, enabled := nonEmpty(inspect.Get()), m.SupportsNetwork(), m.NetworkEnabled()
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.ClearExitRoute(ctx, &pbApic.ClearExitRouteRequest{}); err != nil {
				return err
			}
			m.post(func() { m.OutputText.Set("Exit route disabled") })
			return reload(ctx, api, target, supported, enabled)
		})
	}

	disabled := func(cx *core.Scope) core.Node {
		return scrollBody(16, card{Style: core.Style{Direction: core.Row, Gap: 14, AlignItems: core.AlignCenter}, Children: []core.Node{
			iconTile(cx, lucide.Globe, 40),
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 3}, Children: []core.Node{
				strong(func() string { return "The mesh network is not running on this Mac" }),
				caption(cx, func() string {
					return joinNonEmpty(" · ", m.networkRuntime().GetState(), m.networkRuntime().GetMessage())
				}),
			}},
			core.Show{When: m.SupportsHostAgent, Then: func(*core.Scope) core.Node {
				return button(m, "Open Diagnostics", ui.ButtonOutline, nil, func() { m.Select(SectionDiagnostics) })
			}},
		}})
	}

	machineCards := core.Dynamic(func(cx *core.Scope) core.Node {
		instances := m.Instances.Get()
		if len(instances) == 0 {
			return caption(cx, func() string { return "Add a machine with a public IP to route through it." })
		}
		nodes := make([]core.Node, 0, len(instances))
		for _, inst := range instances {
			inst := inst
			name := inst.GetName()
			nodes = append(nodes, card{TestID: "exit-" + name, Label: name,
				Selected: func() bool { return routeInstance.Get() == name },
				OnPress:  func() { routeInstance.Set(name) },
				Style:    core.Style{Width: core.Pt(220), Gap: 4},
				Children: []core.Node{
					core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6}, Children: []core.Node{
						core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{strong(func() string { return name })}},
						core.Show{When: func() bool {
							r := activeRoute()
							return r != nil && (r.GetInstanceName() == name || r.GetInstanceId() == name)
						}, Then: func(cx *core.Scope) core.Node {
							return ui.Badge{Text: "Active", Variant: ui.BadgeSuccess}
						}},
					}},
					caption(cx, func() string {
						return joinNonEmpty(" · ", inst.GetLocation(), orText(inst.GetPublicIp(), "no public IP"))
					}),
				}})
		}
		return core.View{TestID: "exit-machines", Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 10}, Children: nodes}
	})

	advancedBody := core.View{Style: core.Style{Gap: 14, Padding: core.Edges{Top: 10}}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignEnd}, Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(260), Gap: 4}, Children: []core.Node{
				caption(cx, func() string { return "Machine to inspect" }),
				ui.Select[string]{TestID: "select-inspect", Value: inspect.Get, OnChange: inspect.Set, Placeholder: "This Mac",
					OptionsFunc: func() []ui.Option[string] {
						options := []ui.Option[string]{{Value: "", Label: "This Mac"}}
						for _, inst := range m.Instances.Get() {
							options = append(options, ui.Option[string]{Value: inst.GetName(), Label: inst.GetName()})
						}
						return options
					}},
			}},
			button(m, "Load", ui.ButtonOutline, nil, func() {
				target, supported, enabled := nonEmpty(inspect.Get()), m.SupportsNetwork(), m.NetworkEnabled()
				m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
					return reload(ctx, api, target, supported, enabled)
				})
			}),
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			s := state()
			status := ""
			if s != nil {
				status = map[bool]string{true: "up", false: "down"}[s.GetUp()]
			}
			return details(cx, detail{Label: "Module", Value: s.GetModule()}, detail{Label: "Status", Value: status},
				detail{Label: "Interface", Value: s.GetInterfaceName()}, detail{Label: "Messages", Value: strings.Join(s.GetMessages(), ", ")})
		}),
		ui.Tabs[string]{Variant: ui.TabsUnderline, Value: tab.Get, OnChange: tab.Set, TestID: "network-tabs", Options: []ui.Option[string]{
			{Value: "routes", Label: "Routes"}, {Value: "addresses", Label: "Addresses"}, {Value: "dns", Label: "DNS"},
			{Value: "wireguard", Label: "WireGuard"}, {Value: "exits", Label: "Exit routes"},
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch tab.Get() {
			case "addresses":
				return rows[*pbApic.NetworkAddress]{Rows: func() []*pbApic.NetworkAddress { return state().GetAddresses() }, Empty: "No addresses", TestID: "addresses",
					ID: func(r *pbApic.NetworkAddress) string { return r.GetInterfaceName() + "|" + r.GetCidr() },
					Columns: []column[*pbApic.NetworkAddress]{
						col("Interface", (*pbApic.NetworkAddress).GetInterfaceName),
						col("CIDR", (*pbApic.NetworkAddress).GetCidr),
						col("Scope", (*pbApic.NetworkAddress).GetScope),
					}}
			case "dns":
				return rows[*pbApic.DNSState]{Rows: func() []*pbApic.DNSState { return state().GetDns() }, Empty: "No DNS entries", TestID: "dns",
					ID: func(r *pbApic.DNSState) string {
						return fmt.Sprintf("%s|%s|%s|%d", r.GetScope(), r.GetDomain(), strings.Join(r.GetServers(), ","), r.GetPort())
					},
					Columns: []column[*pbApic.DNSState]{
						col("Scope", (*pbApic.DNSState).GetScope),
						col("Domain", (*pbApic.DNSState).GetDomain),
						colFlex("Servers", 2, func(r *pbApic.DNSState) string { return strings.Join(r.GetServers(), ", ") }),
						col("Port", func(r *pbApic.DNSState) string { return itoa(r.GetPort()) }),
						col("Active", func(r *pbApic.DNSState) string { return yesNo(r.GetActive()) }),
					}}
			case "wireguard":
				return rows[*pbApic.WireGuardPeer]{Rows: func() []*pbApic.WireGuardPeer { return state().GetWireguardPeers() }, Empty: "No peers", TestID: "wireguard-peers",
					ID: (*pbApic.WireGuardPeer).GetPublicKey,
					Columns: []column[*pbApic.WireGuardPeer]{
						col("Public Key", func(r *pbApic.WireGuardPeer) string { return shortHash(r.GetPublicKey(), 18) }),
						col("Endpoint", (*pbApic.WireGuardPeer).GetEndpoint),
						colFlex("Allowed IPs", 2, func(r *pbApic.WireGuardPeer) string { return strings.Join(r.GetAllowedIps(), ", ") }),
						col("Handshake", (*pbApic.WireGuardPeer).GetLatestHandshake),
						col("RX", func(r *pbApic.WireGuardPeer) string { return itoa(r.GetRxBytes()) }),
						col("TX", func(r *pbApic.WireGuardPeer) string { return itoa(r.GetTxBytes()) }),
					}}
			case "exits":
				return core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
					rows[*pbApic.ExitRoute]{Rows: m.ExitRoutes.Get, Empty: "No exit routes", TestID: "exit-routes",
						ID: func(r *pbApic.ExitRoute) string { return orText(r.GetId(), r.GetDeviceId()+":"+r.GetInstanceId()) },
						Columns: []column[*pbApic.ExitRoute]{
							col("Device", (*pbApic.ExitRoute).GetDeviceId),
							col("Machine", (*pbApic.ExitRoute).GetInstanceId),
							col("Name", (*pbApic.ExitRoute).GetInstanceName),
							col("Public IP", (*pbApic.ExitRoute).GetPublicIp),
							col("Location", (*pbApic.ExitRoute).GetLocation),
							colFlex("CIDRs", 2, func(r *pbApic.ExitRoute) string { return strings.Join(r.GetCidrs(), ", ") }),
							col("DNS", func(r *pbApic.ExitRoute) string { return orText(r.GetDnsServer(), "default") }),
							col("Status", (*pbApic.ExitRoute).GetStatus),
						}},
					core.Show{When: func() bool { return m.OutputText.Get() != "" }, Then: func(cx *core.Scope) core.Node {
						return monoPane(cx, m.OutputText.Get, 60)
					}},
				}}
			}
			return rows[*pbApic.NetworkRoute]{Rows: func() []*pbApic.NetworkRoute { return state().GetRoutes() }, Empty: "No observed routes", TestID: "routes",
				ID: func(r *pbApic.NetworkRoute) string {
					return strings.Join([]string{r.GetDestination(), r.GetGateway(), r.GetInterfaceName(), r.GetSource(), r.GetPriority()}, "|")
				},
				Columns: []column[*pbApic.NetworkRoute]{
					col("Destination", func(r *pbApic.NetworkRoute) string { return orText(r.GetDestination(), "default") }),
					col("Gateway", (*pbApic.NetworkRoute).GetGateway),
					col("Interface", (*pbApic.NetworkRoute).GetInterfaceName),
					col("Source", (*pbApic.NetworkRoute).GetSource),
					col("Family", (*pbApic.NetworkRoute).GetFamily),
					col("Kind", (*pbApic.NetworkRoute).GetKind),
					col("Priority", (*pbApic.NetworkRoute).GetPriority),
				}}
		}),
	}}

	return core.Show{When: func() bool { return m.SupportsNetwork() && !m.NetworkEnabled() }, Then: disabled, Else: func(cx *core.Scope) core.Node {
		return scrollBody(16,
			card{Style: core.Style{Gap: 14, Padding: core.All(18)}, Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, Gap: 14, AlignItems: core.AlignCenter}, Children: []core.Node{
					core.View{StyleFunc: func() core.Style {
						return core.Style{Width: core.Pt(42), Height: core.Pt(42), CornerRadius: 11, Background: cx.Palette().Accent, AlignItems: core.AlignCenter,
							JustifyContent: core.JustifyCenter, Color: cx.Palette().AccentText}
					}, Children: []core.Node{core.Icon{SVG: lucide.Route(), Style: core.Style{Width: core.Pt(22), Height: core.Pt(22)}}}},
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 3}, Children: []core.Node{
						core.Text{Content: "Route this Mac's internet through your mesh", Style: core.Style{FontSize: 15, FontWeight: core.FontWeightSemibold}},
						caption(cx, func() string {
							if r := activeRoute(); r != nil {
								return "Your traffic leaves from " + orText(r.GetInstanceName(), r.GetInstanceId()) + joinNonEmpty("", map[bool]string{true: " in " + r.GetLocation()}[r.GetLocation() != ""]) + "."
							}
							return "Pick the machine your traffic should leave from. Apps on the mesh stay reachable either way."
						}),
					}},
					dotLabel(cx, func() tone {
						if s := state(); s != nil && s.GetUp() {
							return toneOK
						}
						return toneWarn
					}, func() string {
						if s := state(); s != nil {
							return orText(s.GetInterfaceName(), "interface") + map[bool]string{true: " up", false: " down"}[s.GetUp()]
						}
						return "No interface state"
					}),
				}},
				machineCards,
				core.View{Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignEnd, Wrap: core.Wrap}, Children: []core.Node{
					field(cx, "DNS server", dns, 170, func(in *ui.Input) { in.Placeholder = "Default" }),
					field(cx, "Only these ranges", cidrs, 280, func(in *ui.Input) { in.Placeholder = "All traffic (0.0.0.0/0, ::/0)" }),
					core.View{Style: core.Style{FlexGrow: 1}},
					button(m, "Clear", ui.ButtonGhost, func() bool { return activeRoute() == nil && len(m.ExitRoutes.Get()) == 0 }, clearRoute),
					button(m, "Set", ui.ButtonPrimary, func() bool { return routeInstance.Get() == "" }, setRoute),
				}},
			}},
			ui.Collapsible{Open: advanced.Get, OnOpenChange: advanced.Set, Text: "Advanced: interface, routes, DNS and peers", TestID: "network-advanced",
				Content: advancedBody},
		)
	}}
}
