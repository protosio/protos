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

// historyView is the dedicated Git-like Swarmion State Explorer:
//   - DAG & Diffs: real-time commit DAG separating Tentative/Draft commits above a
//     clear "Stable checkpoint · finalized & durable" frontier, Person+Device
//     authorship, single-commit inspection, and two-commit Compare diffs in
//     Structured / CUE / SQL views.
//   - SQL Query: read-only Dolt SQL workbench with AS OF <commit> time-travel.
func historyView(cx *core.Scope, m *Model) core.Node {
	local := func() string { return m.RuntimeState.Get().GetPeerId() }
	state := func() *pbApic.RuntimeState { return m.RuntimeState.Get() }

	cutCheckpoint := func() {
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.CreateEpochCheckpoint(ctx, &pbApic.CreateEpochCheckpointRequest{}); err != nil {
				return err
			}
			_ = m.refreshContinuity(ctx, api)
			_ = m.refreshHome(ctx, api)
			return m.refreshHistory(ctx, api)
		})
	}

	commitCounts := func() (tentative, stable int) {
		for _, c := range m.LocalCommits.Get() {
			if commitIsFinalized(c) {
				stable++
			} else {
				tentative++
			}
		}
		return tentative, stable
	}

	return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 14, Left: 20, Right: 20, Bottom: 8}, Gap: 12}, Children: []core.Node{
			statRow(
				stat(cx, "Active Epoch", func() string {
					return fmt.Sprintf("Epoch %d", m.Overview.Get().GetEpochSeq())
				}, func() string {
					return "Head " + orText(shortHash(state().GetCheckpointRootHash(), 12), shortHash(m.Overview.Get().GetHeadCommit(), 12), "init")
				}, func() tone {
					if state() == nil {
						return toneWarn
					}
					return toneOK
				}),
				stat(cx, "Commit DAG", func() string {
					t, s := commitCounts()
					return fmt.Sprintf("%d stable · %d tentative", s, t)
				}, func() string { return "Signed commits across active & archived epochs" }, nil),
				stat(cx, "Peers Routed", func() string {
					others := otherPeers(m.RuntimePeers.Get(), local())
					if others == 0 {
						return "Only this Mac"
					}
					return fmt.Sprintf("%d of %d", len(state().GetRoutedPeers()), others)
				}, func() string { return "Swarmion direct replication mesh" }, func() tone {
					if others := otherPeers(m.RuntimePeers.Get(), local()); others > 0 && len(state().GetRoutedPeers()) < others {
						return toneWarn
					}
					return toneOK
				}),
			),
			toolbarRow(
				[]core.Node{
					segmented([]kv{{"dag", "DAG & Diffs"}, {"sql", "SQL Query"}}, m.HistoryTab, nil, nil),
				},
				button(m, "Create checkpoint", ui.ButtonPrimary, nil, cutCheckpoint),
				button(m, "Refresh", ui.ButtonGhost, nil, func() { m.Run(m.refreshHistory) }),
			),
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			if m.HistoryTab.Get() == "sql" {
				return historySQLWorkbench(cx, m)
			}
			return historyDAGAndDiffs(cx, m)
		}),
	}}
}

func historyDAGAndDiffs(cx *core.Scope, m *Model) core.Node {
	colors := ui.ColorsOf(cx)
	selectedHash := core.NewSignal(cx, "")
	compareBase := core.NewSignal(cx, "")
	diffMode := core.NewSignal(cx, "structured") // structured | cue | sql
	diff := sig[*pbApic.CommitDiff](cx, nil)
	diffErr := core.NewSignal(cx, "")
	loading := core.NewSignal(cx, false)
	peersOpen := core.NewSignal(cx, false)

	loadDiff := func(target, baseHash string) {
		if target == "" {
			return
		}
		diff.Set(nil)
		diffErr.Set("")
		loading.Set(true)
		api := m.API()
		if api == nil {
			loading.Set(false)
			return
		}
		go func() {
			resp, err := api.GetCommitDiff(m.ctx, &pbApic.GetCommitDiffRequest{
				CommitHash: target,
				BaseHash:   baseHash,
			})
			m.post(func() {
				if selectedHash.Get() != target || compareBase.Get() != baseHash {
					return
				}
				loading.Set(false)
				if err != nil {
					diffErr.Set(apiError(err).Error())
					return
				}
				diff.Set(resp.GetDiff())
			})
		}()
	}

	chooseCommit := func(hash string) {
		selectedHash.Set(hash)
		loadDiff(hash, compareBase.Get())
	}

	toggleCompareBase := func(hash string) {
		if compareBase.Get() == hash {
			compareBase.Set("")
		} else {
			compareBase.Set(hash)
		}
		if sel := selectedHash.Get(); sel != "" {
			loadDiff(sel, compareBase.Get())
		}
	}

	// Auto-select the first commit once commits arrive.
	cx.Effect(func() {
		commits := m.LocalCommits.Get()
		core.Untracked(cx, func() struct{} {
			if selectedHash.Get() == "" && len(commits) > 0 {
				chooseCommit(commits[0].GetHash())
			}
			return struct{}{}
		})
	})

	commitByHash := func(hash string) *pbApic.Commit {
		for _, c := range m.LocalCommits.Get() {
			if c.GetHash() == hash {
				return c
			}
		}
		return nil
	}

	laneColors := []uint32{0x3552f2, 0x15915a, 0x7c3aed, 0xd97706, 0x0891b2}

	dagList := core.Dynamic(func(cx *core.Scope) core.Node {
		graph := m.CommitGraph.Get()
		commits := m.LocalCommits.Get()
		if len(commits) == 0 {
			return emptyState(cx, lucide.GitBranch, "No commits yet", "Every change across Spaces, apps, and chats appears here in real time.")
		}

		type dagEntry struct {
			commit *pbApic.Commit
			lane   int32
		}
		entries := make([]dagEntry, 0, len(commits))
		if graph != nil && len(graph.GetItems()) > 0 {
			for _, it := range graph.GetItems() {
				if it.GetCommit() != nil {
					entries = append(entries, dagEntry{commit: it.GetCommit(), lane: it.GetLane()})
				}
			}
		} else {
			for _, c := range commits {
				entries = append(entries, dagEntry{commit: c, lane: 0})
			}
		}

		rows := make([]core.Node, 0, len(entries)+1)
		frontierShown := false
		sawTentative := false
		for _, e := range entries {
			c := e.commit
			hash := c.GetHash()
			isFinal := commitIsFinalized(c)
			isDraft := commitIsDraft(c)
			if !isFinal {
				sawTentative = true
			}
			if isFinal && !frontierShown {
				frontierShown = true
				banner := "Stable checkpoint · finalized & durable"
				if sawTentative {
					banner = "Stable checkpoint · finalized & durable (above: tentative / propagating)"
				}
				rows = append(rows, core.View{
					TestID: "dag-stable-frontier",
					StyleFunc: func() core.Style {
						return core.Style{
							Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8,
							Padding: core.Symmetric(6, 12), Margin: core.Symmetric(4, 0),
							CornerRadius: 7, Background: cx.Palette().Success.Faded(0.11),
							BorderWidth: 1, BorderColor: cx.Palette().Success.Faded(0.35),
						}
					},
					Children: []core.Node{
						core.Icon{SVG: lucide.ShieldCheck(), Style: core.Style{Width: core.Pt(13), Height: core.Pt(13), Color: cx.Palette().Success}},
						core.Text{Content: banner, Style: core.Style{FontSize: 11.5, FontWeight: core.FontWeightSemibold, Color: cx.Palette().Success}},
					},
				})
			}

			laneIdx := int(e.lane)
			if laneIdx < 0 {
				laneIdx = 0
			}
			nodeColor := core.RGB(laneColors[laneIdx%len(laneColors)])
			if isFinal {
				nodeColor = cx.Palette().Success
			} else if isDraft {
				nodeColor = cx.Palette().Warning
			}

			stateBadge := ui.Badge{Text: "Tentative", Variant: ui.BadgeAccent}
			if isFinal {
				stateBadge = ui.Badge{Text: "Stable", Variant: ui.BadgeSuccess}
			} else if isDraft {
				stateBadge = ui.Badge{Text: "Draft", Variant: ui.BadgeWarn}
			}

			// Visual lane column + dot.
			laneRail := core.View{Style: core.Style{Width: core.Pt(core.Points(18 + laneIdx*12)), AlignItems: core.AlignCenter, FlexShrink: 0}, Children: []core.Node{
				core.View{Style: core.Style{
					Width: core.Pt(10), Height: core.Pt(10), CornerRadius: 5,
					Background: nodeColor, BorderWidth: 2, BorderColor: nodeColor.Faded(0.28),
				}},
			}}

			msgLine := orText(strings.SplitN(c.GetMessage(), "\n", 2)[0], "State commit")
			who := orText(c.GetCommitter(), shortHash(c.GetAuthorId(), 10), "local")
			epochText := fmt.Sprintf("Epoch %d", c.GetEpochSeq())

			isBase := compareBase.Get() == hash
			compareLabel := "Base"
			compareVariant := ui.ButtonGhost
			if isBase {
				compareLabel = "Base ✓"
				compareVariant = ui.ButtonOutline
			}

			rows = append(rows, listRow{
				TestID:   "commit-" + shortHash(hash, 12),
				Label:    msgLine,
				Selected: func() bool { return selectedHash.Get() == hash },
				OnPress:  func() { chooseCommit(hash) },
				Children: []core.Node{
					laneRail,
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
						core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6}, Children: []core.Node{
							core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
								strong(func() string { return msgLine }),
							}},
							stateBadge,
						}},
						caption(cx, func() string {
							return joinNonEmpty(" · ", shortHash(hash, 10), who, epochText, unixLabel(c.GetDateUnix()))
						}),
					}},
					ui.Button{
						Text: compareLabel, Variant: compareVariant, Size: ui.SizeSmall,
						TestID:  "compare-" + shortHash(hash, 10),
						OnPress: func() { toggleCompareBase(hash) },
					},
				},
			})
		}

		// Collapsible Replication Peers table underneath the DAG.
		peersCard := ui.Collapsible{
			Open:         peersOpen.Get,
			OnOpenChange: peersOpen.Set,
			Text:         fmt.Sprintf("Swarmion Replication Peers (%d)", len(m.RuntimePeers.Get())),
			TestID:       "history-peers-toggle",
			Content:      runtimePeersCard(cx, m),
		}

		return core.View{TestID: "commits", Style: core.Style{Gap: 4}, Children: append(rows, hairline(cx), peersCard)}
	})

	diffText := func() string {
		d := diff.Get()
		if d == nil {
			return ""
		}
		if diffMode.Get() == "diff-sql" {
			return orText(d.GetSql(), d.GetMessage())
		}
		return orText(d.GetUnifiedDiff(), d.GetCue(), d.GetMessage())
	}

	inspector := core.Dynamic(func(cx *core.Scope) core.Node {
		sel := selectedHash.Get()
		if sel == "" {
			return emptyState(cx, lucide.GitCompare, "Select a commit", "Inspect who signed it, its epoch boundary, and structured table/CUE/SQL diffs.")
		}
		c := commitByHash(sel)
		baseH := compareBase.Get()

		headerTitle := "Commit " + shortHash(sel, 12)
		if baseH != "" {
			headerTitle = fmt.Sprintf("Compare %s → %s", shortHash(baseH, 8), shortHash(sel, 8))
		}

		headerActions := []core.Node{
			ui.Button{
				Text: "Query AS OF", Icon: lucide.Database, Variant: ui.ButtonOutline, Size: ui.SizeSmall, TestID: "btn-query-as-of",
				OnPress: func() {
					m.HistoryAsOf.Set(sel)
					m.HistoryTab.Set("sql")
				},
			},
		}
		if baseH != "" {
			headerActions = append(headerActions, ui.Button{
				Text: "Clear compare", Variant: ui.ButtonGhost, Size: ui.SizeSmall, TestID: "btn-clear-compare",
				OnPress: func() {
					compareBase.Set("")
					loadDiff(sel, "")
				},
			})
		}

		nodes := []core.Node{
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: append([]core.Node{
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
					strong(func() string { return headerTitle }),
					caption(cx, func() string {
						if c == nil {
							return ""
						}
						return joinNonEmpty(" · ", orText(c.GetCommitter(), "local"), fmt.Sprintf("Epoch %d", c.GetEpochSeq()), unixLabel(c.GetDateUnix()))
					}),
				}},
			}, headerActions...)},
		}

		if c != nil {
			nodes = append(nodes, details(cx,
				detail{Label: "Commit", Value: c.GetHash(), Mono: true, Copy: true},
				detail{Label: "Author", Value: orText(c.GetCommitter(), shortHash(c.GetAuthorId(), 16))},
				detail{Label: "Root hash", Value: shortHash(c.GetRootHash(), 16), Mono: true, Copy: true},
				detail{Label: "State", Value: commitStateLabel(c)},
			))
		}

		nodes = append(nodes, toolbarRow(
			[]core.Node{segmented([]kv{{"structured", "Structured"}, {"cue", "CUE"}, {"diff-sql", "SQL"}}, diffMode, nil, nil)},
			button(m, "Copy", ui.ButtonGhost, func() bool { return diffText() == "" }, func() { cx.SetClipboard(diffText()) }),
		))

		switch {
		case loading.Get():
			nodes = append(nodes, ui.Progress{Indeterminate: func() bool { return true }, Label: "Computing Swarmion diff"})
		case diffErr.Get() != "":
			errMsg := diffErr.Get()
			nodes = append(nodes, card{Children: []core.Node{caption(cx, func() string { return errMsg })}})
		case diff.Get() != nil:
			d := diff.Get()
			nodes = append(nodes, caption(cx, func() string {
				return fmt.Sprintf("%d tables · %d rows changed", len(d.GetTables()), commitDiffRowCount(d))
			}))
			if diffMode.Get() == "structured" {
				nodes = append(nodes, structuredDiffView(cx, d))
			} else {
				nodes = append(nodes, monoPane(cx, func() string { return orText(diffText(), "# No changes") }, 240))
			}
		}

		return core.View{TestID: "history-diff-inspector", Style: core.Style{Gap: 12}, Children: nodes}
	})

	_ = colors
	return split(cx, ui.ScrollView{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Symmetric(6, 16)}, Children: []core.Node{dagList}},
	}}, inspector, 460)
}

func structuredDiffView(cx *core.Scope, d *pbApic.CommitDiff) core.Node {
	colors := ui.ColorsOf(cx)
	tables := d.GetTables()
	if len(tables) == 0 {
		return card{Children: []core.Node{caption(cx, func() string { return orText(d.GetMessage(), "No row changes in this diff.") })}}
	}
	tableCards := make([]core.Node, 0, len(tables))
	for _, tbl := range tables {
		tbl := tbl
		rowNodes := make([]core.Node, 0, len(tbl.GetRows()))
		for _, r := range tbl.GetRows() {
			r := r
			change := strings.ToLower(strings.TrimSpace(r.GetChangeType()))
			badgeVar := ui.BadgeNeutral
			switch change {
			case "added", "insert", "inserted":
				badgeVar = ui.BadgeSuccess
			case "modified", "update", "updated":
				badgeVar = ui.BadgeWarn
			case "removed", "delete", "deleted":
				badgeVar = ui.BadgeDanger
			}
			fieldNodes := make([]core.Node, 0, len(r.GetFields()))
			for _, f := range r.GetFields() {
				f := f
				if !f.GetChanged() && change == "modified" {
					continue
				}
				valText := f.GetAfter().GetValue()
				if change == "removed" || change == "deleted" {
					valText = f.GetBefore().GetValue()
				} else if change == "modified" || change == "updated" {
					valText = fmt.Sprintf("%s → %s", orText(f.GetBefore().GetValue(), "∅"), orText(f.GetAfter().GetValue(), "∅"))
				}
				if len(valText) > 96 {
					valText = valText[:93] + "…"
				}
				fieldNodes = append(fieldNodes, core.View{Style: core.Style{Direction: core.Row, Gap: 6}, Children: []core.Node{
					core.Text{Content: f.GetName() + ":", StyleFunc: func() core.Style { return monoStyle().Merge(core.Style{Color: colors.Muted()}) }},
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
						core.Text{Content: orText(valText, "∅"), MaxLines: 2, Selectable: core.SelectableOn, Style: monoStyle()},
					}},
				}})
			}
			rowNodes = append(rowNodes, core.View{
				StyleFunc: func() core.Style {
					return core.Style{Padding: core.All(8), CornerRadius: 7, Background: colors.Inset(), BorderWidth: 1, BorderColor: colors.Line(), Gap: 4}
				},
				Children: append([]core.Node{
					core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6}, Children: []core.Node{
						ui.Badge{Text: strings.ToUpper(orText(change, "change")), Variant: badgeVar},
						core.Text{Content: r.GetKey(), MaxLines: 1, Style: monoStyle().Merge(core.Style{FontWeight: core.FontWeightSemibold})},
					}},
				}, fieldNodes...),
			})
		}
		tableCards = append(tableCards, card{Style: core.Style{Gap: 8, Padding: core.All(12)}, Children: append([]core.Node{
			core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8}, Children: []core.Node{
				core.Icon{SVG: lucide.Database(), Style: core.Style{Width: core.Pt(13), Height: core.Pt(13), Color: colors.Accent()}},
				strong(func() string { return tbl.GetName() }),
				caption(cx, func() string { return fmt.Sprintf("%d rows", len(tbl.GetRows())) }),
			}},
		}, rowNodes...)})
	}
	return core.View{TestID: "structured-diff", Style: core.Style{Gap: 10}, Children: tableCards}
}

func runtimePeersCard(cx *core.Scope, m *Model) core.Node {
	local := m.RuntimeState.Get().GetPeerId()
	peers := m.RuntimePeers.Get()
	if len(peers) == 0 {
		return card{TestID: "runtime-peers", Children: []core.Node{caption(cx, func() string {
			return "No other peers yet. Devices and machines you add join this Swarmion state mesh."
		})}}
	}
	rows := make([]core.Node, 0, len(peers)*2)
	for i, p := range peers {
		p := p
		if i > 0 {
			rows = append(rows, hairline(cx))
		}
		rows = append(rows, core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter, Padding: core.Symmetric(8, 12)}, Children: []core.Node{
			dot(cx, func() tone {
				if p.GetPeerId() == local {
					return toneOK
				}
				return toneOf(peerRouting(p))
			}),
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
				core.Text{Content: peerLabel(p, local), MaxLines: 1, Style: monoStyle().Merge(core.Style{FontWeight: core.FontWeightSemibold})},
				caption(cx, func() string { return joinNonEmpty(" · ", peerRoles(p, local), peerReason(p)) }),
			}},
			core.Dynamic(func(*core.Scope) core.Node {
				if p.GetPeerId() == local {
					return ui.Badge{Text: "This Mac", Variant: ui.BadgeAccent}
				}
				return ui.Badge{Text: humanize(peerRouting(p)), Variant: toneBadge(toneOf(peerRouting(p)))}
			}),
		}})
	}
	return card{TestID: "runtime-peers", Style: core.Style{Padding: core.All(0), Gap: 0}, Children: rows}
}

// historySQLWorkbench runs read-only Dolt SQL at Live HEAD or any historical commit (AS OF).
func historySQLWorkbench(cx *core.Scope, m *Model) core.Node {
	sqlText := core.NewSignal(cx, "SHOW TABLES;")
	result := sig[*pbApic.ExecuteSqlResponse](cx, nil)
	running := core.NewSignal(cx, false)

	run := func() {
		statement := sqlText.Get()
		asOf := strings.TrimSpace(m.HistoryAsOf.Get())
		running.Set(true)
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			defer m.post(func() { running.Set(false) })
			resp, err := api.ExecuteSql(ctx, &pbApic.ExecuteSqlRequest{
				Sql:        statement,
				MaxRows:    200,
				AsOfCommit: asOf,
			})
			if err != nil {
				return err
			}
			m.post(func() { result.Set(resp) })
			return nil
		})
	}

	starters := []kv{
		{"SHOW TABLES;", "Tables"},
		{"SELECT id, name, kind, swarmfs_scope FROM spaces;", "Spaces"},
		{"SELECT id, name, role, autonomy_tier FROM personas;", "Personas"},
		{"SELECT name, app_mode, desired_status, space_id FROM apps;", "Apps"},
		{"SELECT * FROM swarmion_members;", "Cedar Members"},
		{"SELECT * FROM swarmion_policies;", "Cedar Policies"},
		{"SELECT id, label, commit_hash, status FROM continuity_snapshots;", "Snapshots"},
	}
	starterButtons := make([]core.Node, 0, len(starters))
	for _, st := range starters {
		q, lbl := st.Label, st.Value
		starterButtons = append(starterButtons, ui.Button{
			Text: lbl, Variant: ui.ButtonOutline, Size: ui.SizeSmall,
			OnPress: func() {
				sqlText.Set(q)
				run()
			},
		})
	}

	return scrollBody(14,
		core.View{TestID: "sql-console", Style: core.Style{Gap: 12}, Children: []core.Node{
			card{Style: core.Style{Gap: 12}, Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, Gap: 10, AlignItems: core.AlignCenter, Wrap: core.Wrap}, Children: []core.Node{
					caption(cx, func() string { return "Snapshot (AS OF)" }),
					core.View{Style: core.Style{Width: core.Pt(340)}, Children: []core.Node{
						ui.Select[string]{
							TestID:   "select-as-of",
							Value:    m.HistoryAsOf.Get,
							OnChange: m.HistoryAsOf.Set,
							OptionsFunc: func() []ui.Option[string] {
								opts := []ui.Option[string]{{Value: "", Label: "Live HEAD (current state)"}}
								for _, c := range m.LocalCommits.Get() {
									msg := orText(strings.SplitN(c.GetMessage(), "\n", 2)[0], "Commit")
									if len(msg) > 36 {
										msg = msg[:33] + "…"
									}
									opts = append(opts, ui.Option[string]{
										Value: c.GetHash(),
										Label: fmt.Sprintf("%s · E%d · %s", shortHash(c.GetHash(), 10), c.GetEpochSeq(), msg),
									})
								}
								return opts
							},
						},
					}},
					core.Show{When: func() bool { return m.HistoryAsOf.Get() != "" }, Then: func(cx *core.Scope) core.Node {
						return ui.Badge{Text: "Time-travel read", Variant: ui.BadgeAccent}
					}},
				}},
				core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6}, Children: starterButtons},
				ui.Input{Value: sqlText.Get, OnChange: sqlText.Set, Multiline: true, TestID: "field-sql", Placeholder: "SELECT … FROM …",
					Style: monoStyle().Merge(core.Style{MinHeight: core.Pt(96)})},
				core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
					caption(cx, func() string { return "Read-only SQL over Swarmion active & archived epochs (SELECT, SHOW TABLES)." }),
					core.View{Style: core.Style{FlexGrow: 1}},
					button(m, "Copy", ui.ButtonGhost, func() bool { return result.Get() == nil }, func() { cx.SetClipboard(sqlResultTSV(result.Get())) }),
					ui.Button{Text: "Run", Icon: lucide.Play, Variant: ui.ButtonPrimary, Busy: running.Get, TestID: "btn-run-sql", Disabled: running.Get, OnPress: run},
				}},
			}},
			core.Dynamic(func(cx *core.Scope) core.Node { return sqlResultPanel(cx, result.Get()) }),
		}},
	)
}
