package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// The System Inspector pages are tucked away for operators: Protos releases &
// images (Releases) and how this Mac's embedded core runs (Diagnostics).
// Swarmion DAG, diffs, peers, and SQL time-travel live in views_history.go.

// stat is a number or short value with its caption, for a page's top row.
func stat(cx *core.Scope, name string, value func() string, detail func() string, t func() tone) core.Node {
	children := []core.Node{label(cx, name)}
	valueRow := []core.Node{}
	if t != nil {
		valueRow = append(valueRow, dot(cx, t))
	}
	valueRow = append(valueRow, core.Text{ContentFunc: value, MaxLines: 1, Style: core.Style{FontSize: 20, FontWeight: core.FontWeightSemibold}})
	children = append(children, core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: valueRow})
	if detail != nil {
		children = append(children, caption(cx, detail))
	}
	return card{Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(180), Gap: 6}, Children: children}
}

func statRow(children ...core.Node) core.Node {
	return core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 12}, Children: children}
}

// otherPeers counts the peers besides this one.
func otherPeers(peers []*pbApic.RuntimePeerStatus, local string) int {
	n := 0
	for _, p := range peers {
		if p.GetPeerId() != local {
			n++
		}
	}
	return n
}

func sqlResultPanel(cx *core.Scope, result *pbApic.ExecuteSqlResponse) core.Node {
	if result == nil {
		return nil
	}
	var status []string
	if msg := nonEmpty(result.GetMessage()); msg != "" {
		status = append(status, msg)
	} else if len(result.GetColumns()) == 0 {
		status = append(status, fmt.Sprintf("%d rows affected", result.GetRowsAffected()))
	}
	if result.GetTruncated() {
		status = append(status, "truncated")
	}
	statusText := strings.Join(status, " · ")
	if len(result.GetColumns()) == 0 {
		return monoPane(cx, func() string { return orText(statusText, "Done") }, 56)
	}
	columns := make([]column[*pbApic.SqlRow], len(result.GetColumns()))
	for i, name := range result.GetColumns() {
		i := i
		columns[i] = col(name, func(r *pbApic.SqlRow) string { return sqlCellLabel(r, i) })
	}
	return core.View{Style: core.Style{Gap: 8}, Children: []core.Node{
		caption(cx, func() string { return joinNonEmpty(" · ", fmt.Sprintf("%d rows", len(result.GetRows())), statusText) }),
		ui.ScrollView{Horizontal: true, Children: []core.Node{
			core.View{Style: core.Style{Width: core.Pt(core.Points(max(len(columns), 1) * 180))}, Children: []core.Node{
				rows[*pbApic.SqlRow]{Rows: result.GetRows, Columns: columns, Empty: "No rows", Height: 280, TestID: "sql-result",
					ID: func(r *pbApic.SqlRow) string { return fmt.Sprintf("%p", r) }},
			}},
		}},
	}}
}

// releasesView lists Protos releases and the images uploaded to a provider,
// with upload and clean-up in sheets.
func releasesView(cx *core.Scope, m *Model) core.Node {
	provider := core.NewSignal(cx, "")
	selected := core.NewSignal(cx, "")
	uploadOpen := core.NewSignal(cx, false)
	cleanOpen := core.NewSignal(cx, false)
	confirmRemove := core.NewSignal(cx, false)

	loadImages := func(ctx context.Context, api pbApic.ProtosClientApiClient, name string) error {
		resp, err := api.GetProvisionerImages(ctx, &pbApic.GetProvisionerImagesRequest{Name: name})
		if err != nil {
			return err
		}
		m.post(func() { m.SetProvisionerImages(resp.GetImages()) })
		return nil
	}
	chooseProvider := func(name string) {
		provider.Set(name)
		selected.Set("")
		m.Press(action{Key: "btn-load-images", Label: "Load Images"}, func() {
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error { return loadImages(ctx, api, name) })
		})
	}
	removeImages := func(name string, entries []imageEntry) func(context.Context, pbApic.ProtosClientApiClient) error {
		return func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			for _, entry := range entries {
				if _, err := api.RemoveProvisionerImage(ctx, &pbApic.RemoveProvisionerImageRequest{
					ImageName: orText(entry.Image.GetName(), entry.Image.GetId()), ProvisionerName: name, Location: entry.Image.GetLocation(),
				}); err != nil {
					return err
				}
			}
			return loadImages(ctx, api, name)
		}
	}
	selectedImage := func() *imageEntry {
		for _, entry := range m.ProvImages.Get() {
			if entry.Key == selected.Get() {
				return &entry
			}
		}
		return nil
	}
	loadReleases := func() {
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			resp, err := api.GetProtosdReleases(ctx, &pbApic.GetProtosdReleasesRequest{})
			if err != nil {
				return err
			}
			m.post(func() { m.Releases.Set(resp.GetReleases()) })
			return nil
		})
	}

	releases := core.Dynamic(func(cx *core.Scope) core.Node {
		list := m.Releases.Get()
		if len(list) == 0 {
			return card{TestID: "releases", Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10}, Children: []core.Node{
				caption(cx, func() string { return "Load the published Protos releases to see their versions and images." }),
				core.View{Style: core.Style{FlexGrow: 1}},
				button(m, "Load", ui.ButtonOutline, nil, loadReleases),
			}}
		}
		cards := make([]core.Node, 0, len(list))
		for _, r := range list {
			r := r
			cards = append(cards, card{Style: core.Style{Width: core.Pt(240), Gap: 4}, Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{
					core.Icon{SVG: lucide.Tag(), Style: core.Style{Width: core.Pt(14), Height: core.Pt(14)}},
					strong(func() string { return r.GetVersion() }),
				}},
				caption(cx, func() string { return orText(r.GetDescription(), "No description") }),
				caption(cx, func() string { return fmt.Sprintf("%d provider images", len(r.GetCloudImages())) }),
			}})
		}
		return core.View{TestID: "releases", Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 10}, Children: cards}
	})

	images := core.Dynamic(func(cx *core.Scope) core.Node {
		if provider.Get() == "" {
			return card{TestID: "provisioner-images", Children: []core.Node{caption(cx, func() string { return "Choose a provider to see its images." })}}
		}
		list := m.ProvImages.Get()
		if len(list) == 0 {
			return card{TestID: "provisioner-images", Children: []core.Node{caption(cx, func() string { return "No images uploaded to " + provider.Get() + " yet." })}}
		}
		rows := make([]core.Node, 0, len(list))
		for _, e := range list {
			e := e
			rows = append(rows, listRow{Label: e.Key, Selected: func() bool { return selected.Get() == e.Key }, OnPress: func() { selected.Set(e.Key) },
				Children: []core.Node{
					iconTile(cx, lucide.Disc, 28),
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
						strong(func() string { return orText(e.Image.GetName(), e.Image.GetLogicalName()) }),
						caption(cx, func() string {
							return joinNonEmpty(" · ", e.Image.GetLogicalName(), e.Image.GetLocation(), shortHash(e.Image.GetId(), 12))
						}),
					}},
					caption(cx, func() string { return joinNonEmpty(" · ", imageDateLabel(e.Image), imageAgeLabel(e.Image)) }),
				}})
		}
		return card{TestID: "provisioner-images", Style: core.Style{Padding: core.All(4), Gap: 0}, Children: rows}
	})

	return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		scrollBody(16,
			group(cx, "Protos releases", releases),
			group(cx, "Provider images", core.View{Style: core.Style{Gap: 10}, Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
					core.View{Style: core.Style{Width: core.Pt(240)}, Children: []core.Node{
						ui.Select[string]{TestID: "select-image-provider", Value: provider.Get, OnChange: chooseProvider, Placeholder: "Choose a provider",
							OptionsFunc: func() []ui.Option[string] {
								var options []ui.Option[string]
								for _, p := range m.Provisioners.Get() {
									options = append(options, ui.Option[string]{Value: p.GetName(), Label: p.GetName() + " · " + p.GetType().GetName()})
								}
								return options
							}},
					}},
					core.View{Style: core.Style{FlexGrow: 1}},
					button(m, "Clean up", ui.ButtonGhost, func() bool { return provider.Get() == "" }, func() { cleanOpen.Set(true) }),
					ui.IconButton{Icon: lucide.Trash, Label: "Remove image", Variant: ui.IconButtonGhost, Disabled: func() bool { return selectedImage() == nil },
						Tint: func() core.Color { return cx.Palette().Danger }, OnPress: func() { confirmRemove.Set(true) }},
					button(m, "Upload", ui.ButtonPrimary, func() bool { return provider.Get() == "" }, func() { uploadOpen.Set(true) }),
				}},
				images,
			}}),
		),
		core.Show{When: uploadOpen.Get, Then: func(cx *core.Scope) core.Node {
			path := core.NewSignal(cx, "")
			name := core.NewSignal(cx, "")
			location := core.NewSignal(cx, "local")
			timeout := core.NewSignal(cx, "600")
			upload := func() {
				seconds, err := strconv.Atoi(nonEmpty(timeout.Get()))
				if err != nil {
					seconds = 600
				}
				req := &pbApic.UploadProvisionerImageRequest{ImagePath: path.Get(), ImageName: nonEmpty(name.Get()),
					ProvisionerName: provider.Get(), Location: location.Get(), Timeout: int32(seconds)}
				m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
					resp, err := api.UploadProvisionerImage(ctx, req)
					if err != nil {
						return err
					}
					m.post(func() {
						uploadOpen.Set(false)
						if id := resp.GetTaskId(); nonEmpty(id) != "" {
							m.SelectTask(id)
						}
					})
					return m.refreshTasks(ctx, api)
				})
			}
			return ui.Dialog{Open: uploadOpen.Get, OnOpenChange: func(open bool, _ base.Reason) { uploadOpen.Set(open) }, TestID: "upload-sheet",
				TitleFunc: func() string { return "Upload an image to " + provider.Get() }, Description: "Uploads run as a task; follow it in Activity.",
				Style: core.Style{Width: core.Pt(520)},
				Children: []core.Node{core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
					core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignEnd}, Children: []core.Node{
						core.View{Style: core.Style{FlexGrow: 1}, Children: []core.Node{field(cx, "Image file", path, 0)}},
						button(m, "Choose…", ui.ButtonOutline, nil, func() {
							cx.PickFiles(core.PickFilesOptions{Title: "Choose a Protos image"}, func(files []core.File, err error) {
								if err == nil && len(files) > 0 {
									path.Set(files[0].Path)
									if name.Get() == "" {
										name.Set(strings.TrimSuffix(files[0].Name, ".iso"))
									}
								}
							})
						}),
					}},
					field(cx, "Image name", name, 0),
					core.View{Style: core.Style{Direction: core.Row, Gap: 12}, Children: []core.Node{
						field(cx, "Location", location, 200),
						field(cx, "Timeout (s)", timeout, 120, func(in *ui.Input) { in.KeyboardType = core.KeyboardNumber }),
					}},
				}}},
				Footer: []core.Node{
					button(m, "Cancel", ui.ButtonGhost, nil, func() { uploadOpen.Set(false) }),
					button(m, "Upload image", ui.ButtonPrimary, func() bool { return nonEmpty(path.Get()) == "" || nonEmpty(name.Get()) == "" }, upload),
				}}
		}},
		core.Show{When: cleanOpen.Get, Then: func(cx *core.Scope) core.Node {
			days := core.NewSignal(cx, "30")
			old := func() []imageEntry {
				n, err := strconv.Atoi(nonEmpty(days.Get()))
				if err != nil || n <= 0 {
					return nil
				}
				cutoff := time.Now().AddDate(0, 0, -n).Unix()
				var out []imageEntry
				for _, entry := range m.ProvImages.Get() {
					if entry.Image.GetCanonical() && entry.Image.GetUpdatedAtUnix() > 0 && entry.Image.GetUpdatedAtUnix() < cutoff {
						out = append(out, entry)
					}
				}
				return out
			}
			return ui.Dialog{Open: cleanOpen.Get, OnOpenChange: func(open bool, _ base.Reason) { cleanOpen.Set(open) }, TestID: "cleanup-sheet",
				Title: "Remove old images", Style: core.Style{Width: core.Pt(440)},
				Children: []core.Node{core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
					field(cx, "Keep images from the last (days)", days, 200, func(in *ui.Input) { in.KeyboardType = core.KeyboardNumber }),
					caption(cx, func() string {
						return fmt.Sprintf("%d canonical images at %s are older and will be removed.", len(old()), provider.Get())
					}),
				}}},
				Footer: []core.Node{
					button(m, "Cancel", ui.ButtonGhost, nil, func() { cleanOpen.Set(false) }),
					button(m, "Remove Old", ui.ButtonDanger, func() bool { return len(old()) == 0 }, func() {
						entries := old()
						cleanOpen.Set(false)
						m.Run(removeImages(provider.Get(), entries))
					}),
				}}
		}},
		ui.AlertDialog{Open: confirmRemove.Get, OnOpenChange: func(open bool, _ base.Reason) { confirmRemove.Set(open) },
			TitleFunc: func() string {
				if e := selectedImage(); e != nil {
					return "Remove " + orText(e.Image.GetName(), e.Image.GetId()) + "?"
				}
				return "Remove image?"
			},
			Description: "New machines can no longer boot from it. Machines already running are not affected.",
			Actions: []ui.AlertAction{
				{Text: "Cancel", Role: core.AlertCancel},
				{Text: "Remove", Role: core.AlertDestructive, Variant: ui.ButtonDanger, OnPress: func() {
					if e := selectedImage(); e != nil {
						m.Press(action{Key: "btn-remove", Label: "Remove"}, func() { m.Run(removeImages(provider.Get(), []imageEntry{*e})) })
					}
				}},
			}},
	}}
}

// statusView is Diagnostics: the embedded core, its endpoints, the mesh
// network runtime and the Host Agent that runs it on macOS.
func statusView(cx *core.Scope, m *Model) core.Node {
	hostAgent := func() *pbApic.HostAgentConnectionStatus {
		if !m.SupportsHostAgent() {
			return nil
		}
		return m.SystemStatus.Get().GetHostAgent()
	}
	agentAction := func(start bool) func() {
		return func() {
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				var err error
				if start {
					_, err = api.StartHostAgent(ctx, &pbApic.StartHostAgentRequest{})
				} else {
					_, err = api.StopHostAgent(ctx, &pbApic.StopHostAgentRequest{})
				}
				if err != nil {
					return err
				}
				if !start {
					m.post(func() { m.NetworkState.Set(nil) })
				}
				return m.refreshStatus(ctx, api)
			})
		}
	}
	status := func() *pbApic.SystemStatus { return m.SystemStatus.Get() }
	return scrollBody(16,
		statRow(
			stat(cx, "Core", func() string { return orText(capitalize(status().GetCoreStatus()), "Unknown") },
				func() string { return orText(status().GetCapabilities(), "no capabilities reported") }, func() tone { return toneOf(status().GetCoreStatus()) }),
			stat(cx, "Mesh network", func() string { return orText(headline(m.networkRuntime().GetState()), "Unsupported") },
				func() string { return orText(m.networkRuntime().GetMessage(), humanize(m.networkRuntime().GetState())) }, func() tone {
					if m.NetworkEnabled() {
						return toneOK
					}
					return toneWarn
				}),
			stat(cx, "P2P port", func() string {
				if p := status().GetP2PPort(); p != 0 {
					return itoa(p)
				}
				return "n/a"
			}, func() string { return "UDP, for peers and invites" }, nil),
		),
		core.Show{When: m.SupportsHostAgent, Then: func(cx *core.Scope) core.Node {
			return card{TestID: "host-agent", Style: core.Style{Direction: core.Row, Gap: 14, AlignItems: core.AlignCenter}, Children: []core.Node{
				iconTile(cx, lucide.ShieldCheck, 40),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 3}, Children: []core.Node{
					core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
						strong(func() string { return "Host Agent" }),
						ui.Badge{TextFunc: func() string {
							if hostAgent().GetConnected() {
								return "Connected"
							}
							return "Not running"
						}, VariantFunc: func() ui.BadgeVariant {
							if hostAgent().GetConnected() {
								return ui.BadgeSuccess
							}
							return ui.BadgeWarn
						}},
					}},
					caption(cx, func() string {
						return orText(hostAgent().GetMessage(), "Runs the mesh network on this Mac with the privileges it needs.") + joinNonEmpty("", map[bool]string{true: " · " + hostAgent().GetSocket()}[hostAgent().GetSocket() != ""])
					}),
				}},
				core.Show{When: func() bool { return hostAgent().GetConnected() }, Then: func(*core.Scope) core.Node {
					return button(m, "Stop Host Agent", ui.ButtonOutline, nil, agentAction(false))
				}, Else: func(*core.Scope) core.Node {
					return button(m, "Start Host Agent", ui.ButtonPrimary, func() bool { return hostAgent() == nil }, agentAction(true))
				}},
			}}
		}},
		group(cx, "Endpoints", core.Dynamic(func(cx *core.Scope) core.Node {
			eps := status().GetEndpoints()
			if len(eps) == 0 {
				return card{TestID: "endpoints", Children: []core.Node{caption(cx, func() string { return "No endpoints" })}}
			}
			rows := make([]core.Node, 0, len(eps))
			for i, e := range eps {
				e := e
				if i > 0 {
					rows = append(rows, hairline(cx))
				}
				rows = append(rows, core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter, Padding: core.Symmetric(10, 14)}, Children: []core.Node{
					dot(cx, func() tone {
						if e.GetActive() {
							return toneOK
						}
						return toneNeutral
					}),
					core.View{Style: core.Style{Width: core.Pt(130)}, Children: []core.Node{strong(func() string { return endpointKind(e.GetKind()) })}},
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
						core.Text{Content: e.GetAddress(), MaxLines: 1, Selectable: core.SelectableOn, Style: monoStyle()},
					}},
					core.View{Style: core.Style{MaxWidth: core.Pt(240), FlexShrink: 1}, Children: []core.Node{caption(cx, func() string { return e.GetMessage() })}},
				}})
			}
			return card{TestID: "endpoints", Style: core.Style{Padding: core.All(0), Gap: 0}, Children: rows}
		})),
		group(cx, "Core", card{Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			return details(cx, detail{Label: "Work dir", Value: status().GetWorkDir(), Mono: true, Copy: true},
				detail{Label: "Capabilities", Value: status().GetCapabilities()},
				detail{Label: "Network", Value: joinNonEmpty(" · ", m.networkRuntime().GetState(), m.networkRuntime().GetMessage())})
		})}}),
	)
}
