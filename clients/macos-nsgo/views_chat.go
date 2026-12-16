package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// chatView renders durable Swarmion-backed threads with sovereign Personas,
// 3-layer progressive disclosure (Summary / Plan / Under the hood), and
// live executable Approval Checkpoints.
func chatView(cx *core.Scope, m *Model) core.Node {
	colors := ui.ColorsOf(cx)
	draft := core.NewSignal(cx, "")
	newThreadOpen := core.NewSignal(cx, false)

	selectedThread := func() *pbApic.ChatThread {
		id := m.SelectedThreadID.Get()
		for _, th := range m.ChatThreads.Get() {
			if th.GetId() == id {
				return th
			}
		}
		return nil
	}
	personaByID := func(id string) *pbApic.Persona {
		for _, p := range m.Personas.Get() {
			if p.GetId() == id {
				return p
			}
		}
		return nil
	}

	sendText := func(text string) {
		text = nonEmpty(text)
		if text == "" {
			return
		}
		th := selectedThread()
		threadID := ""
		if th != nil {
			threadID = th.GetId()
		}
		spaceID := m.EffectiveSpaceID()
		draft.Set("")
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if threadID == "" {
				created, err := api.CreateChatThread(ctx, &pbApic.CreateChatThreadRequest{
					SpaceId: spaceID,
					Title:   "Steward Thread",
					Kind:    "agent",
				})
				if err != nil {
					return err
				}
				threadID = created.GetThread().GetId()
				m.post(func() { m.SelectedThreadID.Set(threadID) })
			}
			if _, err := api.SendChatMessage(ctx, &pbApic.SendChatMessageRequest{
				ThreadId: threadID,
				Text:     text,
			}); err != nil {
				return err
			}
			_ = m.refreshChat(ctx, api)
			_ = m.refreshHome(ctx, api)
			return m.refreshHistory(ctx, api)
		})
	}

	resolveApproval := func(messageID string, approve bool) {
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.ResolveChatApproval(ctx, &pbApic.ResolveChatApprovalRequest{
				MessageId: messageID,
				Approve:   approve,
			}); err != nil {
				return err
			}
			_ = m.refreshChat(ctx, api)
			_ = m.refreshContinuity(ctx, api)
			_ = m.refreshFiles(ctx, api)
			_ = m.refreshHome(ctx, api)
			return m.refreshHistory(ctx, api)
		})
	}

	threadList := core.Dynamic(func(cx *core.Scope) core.Node {
		threads := m.ChatThreads.Get()
		if len(threads) == 0 {
			return emptyState(cx, lucide.MessageSquare, "No threads yet", "Start a conversation with your sovereign Persona. Every turn is persisted in Swarmion.",
				button(m, "New thread", ui.ButtonPrimary, nil, func() { newThreadOpen.Set(true) }))
		}
		rows := make([]core.Node, 0, len(threads))
		for _, th := range threads {
			th := th
			id := th.GetId()
			p := personaByID(th.GetPersonaId())
			sub := relativeTime(th.GetUpdatedAt())
			if p != nil {
				sub = joinNonEmpty(" · ", p.GetName(), sub)
			}
			rows = append(rows, listRow{
				TestID:   "thread-" + id,
				Label:    th.GetTitle(),
				Selected: func() bool { return m.SelectedThreadID.Get() == id },
				OnPress:  func() { m.SelectThread(id) },
				Children: []core.Node{
					iconTile(cx, lucide.Bot, 30),
					core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
						strong(func() string { return orText(th.GetTitle(), "Thread") }),
						caption(cx, func() string { return sub }),
					}},
				},
			})
		}
		return core.View{TestID: "chat-threads", Style: core.Style{Gap: 2}, Children: rows}
	})

	conversation := core.Dynamic(func(cx *core.Scope) core.Node {
		th := selectedThread()
		if th == nil {
			return emptyState(cx, lucide.Bot, "Choose or start a thread", "Your Persona runs on your own keys and records every turn in Swarmion.",
				button(m, "New thread", ui.ButtonPrimary, nil, func() { newThreadOpen.Set(true) }))
		}
		persona := personaByID(th.GetPersonaId())
		msgs := m.ChatMessages.Get()
		cards := make([]core.Node, 0, len(msgs))
		for _, msg := range msgs {
			cards = append(cards, chatMessageCard(cx, m, msg, resolveApproval))
		}
		if len(cards) == 0 {
			cards = append(cards, emptyState(cx, lucide.Sparkles, "Ready when you are", "Ask about continuity, apps, files, or request a certified snapshot."))
		}

		headerMeta := []core.Node{
			iconTile(cx, lucide.Bot, 34),
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
				strong(func() string { return orText(th.GetTitle(), "Conversation") }),
				caption(cx, func() string {
					if persona != nil {
						return joinNonEmpty(" · ", persona.GetName(), autonomyLabel(persona.GetAutonomyTier()), "Durable in Swarmion")
					}
					return "Durable in Swarmion"
				}),
			}},
		}
		if persona != nil {
			headerMeta = append(headerMeta, ui.Badge{Text: autonomyLabel(persona.GetAutonomyTier()), Variant: ui.BadgeAccent})
		}

		return core.View{TestID: "chat-conversation", Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
			core.View{StyleFunc: func() core.Style {
				return core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12, Padding: core.Symmetric(12, 20), Borders: core.Edges{Bottom: 1}, BorderColor: colors.Line(), Background: colors.Raised()}
			}, Children: headerMeta},
			ui.ScrollView{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
				core.View{TestID: "chat-messages", Style: core.Style{Padding: core.Symmetric(18, 22), Gap: 14}, Children: cards},
			}},
		}}
	})

	starters := []kv{
		{"Check continuity status across my Space", "Check continuity"},
		{"Create a verified continuity snapshot", "Create snapshot"},
		{"List my installed apps and status", "List apps"},
		{"Create a note in SwarmFS summarizing my setup", "Save a note"},
	}
	chips := make([]core.Node, 0, len(starters))
	for _, st := range starters {
		prompt, labelText := st.Label, st.Value
		chips = append(chips, ui.Button{
			Text: labelText, Variant: ui.ButtonOutline, Size: ui.SizeSmall,
			TestID:  "chip-" + strings.ToLower(strings.ReplaceAll(labelText, " ", "-")),
			OnPress: func() { sendText(prompt) },
		})
	}
	composer := core.View{StyleFunc: func() core.Style {
		return core.Style{Padding: core.Symmetric(12, 20), Gap: 10, Borders: core.Edges{Top: 1}, BorderColor: colors.Line(), Background: colors.Raised()}
	}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 6}, Children: chips},
		core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
				ui.Input{
					TestID:      "chat-input",
					Value:       draft.Get,
					OnChange:    draft.Set,
					Placeholder: "Ask your Persona anything — or request a snapshot, file, or status check…",
					OnSubmit:    func(s string) { sendText(s) },
				},
			}},
			button(m, "Send", ui.ButtonPrimary, func() bool { return nonEmpty(draft.Get()) == "" }, func() { sendText(draft.Get()) }),
		}},
	}}

	return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{Direction: core.Row, FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
			core.View{StyleFunc: func() core.Style {
				return core.Style{Width: core.Pt(276), FlexShrink: 0, Borders: core.Edges{Right: 1}, BorderColor: colors.Line()}
			}, Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Padding: core.Symmetric(12, 12), Gap: 8}, Children: []core.Node{
					core.View{Style: core.Style{FlexGrow: 1}, Children: []core.Node{label(cx, "Threads")}},
					button(m, "New thread", ui.ButtonOutline, nil, func() { newThreadOpen.Set(true) }),
				}},
				ui.ScrollView{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
					core.View{Style: core.Style{Padding: core.Symmetric(4, 10)}, Children: []core.Node{threadList}},
				}},
			}},
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
				conversation,
				composer,
			}},
		}},
		newThreadSheet(m, newThreadOpen),
	}}
}

func chatMessageCard(cx *core.Scope, m *Model, msg *pbApic.ChatMessage, resolveApproval func(string, bool)) core.Node {
	colors := ui.ColorsOf(cx)
	isUser := msg.GetAuthorKind() == "user"
	planOpen := core.NewSignal(cx, false)
	traceOpen := core.NewSignal(cx, false)

	avatar := iconTile(cx, lucide.Bot, 28)
	if isUser {
		avatar = monogram(orText(msg.GetAuthorName(), "You"), 28)
	}

	durability := "Saved locally"
	durTone := toneNeutral
	if msg.GetReplicatedPeers() > 0 {
		durability = fmt.Sprintf("Durable · %d peer", msg.GetReplicatedPeers())
		if msg.GetReplicatedPeers() > 1 {
			durability += "s"
		}
		durTone = toneOK
	} else if msg.GetWriteEventId() != "" {
		durability = "Signed in Swarmion"
		durTone = toneOK
	}

	children := []core.Node{
		core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10}, Children: []core.Node{
			avatar,
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 1}, Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 6}, Children: []core.Node{
					strong(func() string { return orText(msg.GetAuthorName(), "Protos") }),
					caption(cx, func() string { return joinNonEmpty(" · ", msg.GetAuthorDevice(), relativeTime(msg.GetCreatedAt())) }),
				}},
			}},
			dotLabel(cx, func() tone { return durTone }, func() string { return durability }),
		}},
		// Layer 1: Calm summary prose.
		core.Text{Content: msg.GetSummary(), Selectable: core.SelectableOn, Style: core.Style{LineHeight: 20}},
	}

	// Layer 2: Collapsible Plan steps.
	if steps := msg.GetPlanSteps(); len(steps) > 0 {
		stepNodes := make([]core.Node, 0, len(steps))
		for i, st := range steps {
			stepNodes = append(stepNodes, core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignStart}, Children: []core.Node{
				caption(cx, func() string { return fmt.Sprintf("%d.", i+1) }),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
					core.Text{Content: st, StyleFunc: func() core.Style { return core.Style{Color: colors.Muted(), FontSize: 12.5} }},
				}},
			}})
		}
		children = append(children, ui.Collapsible{
			Open:         planOpen.Get,
			OnOpenChange: planOpen.Set,
			Text:         fmt.Sprintf("Plan · %d steps", len(steps)),
			TestID:       "plan-" + msg.GetId(),
			Content:      core.View{Style: core.Style{Padding: core.Edges{Top: 6, Left: 6}, Gap: 4}, Children: stepNodes},
		})
	}

	// Layer 3: Collapsible Under the hood trace.
	if trace := msg.GetTrace(); len(trace) > 0 {
		traceNodes := make([]core.Node, 0, len(trace))
		for _, tr := range trace {
			tr := tr
			traceNodes = append(traceNodes, core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
				dot(cx, func() tone { return toneOf(tr.GetStatus()) }),
				core.Text{Content: tr.GetTool(), Style: monoStyle().Merge(core.Style{FontWeight: core.FontWeightSemibold})},
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0)}, Children: []core.Node{
					core.Text{Content: tr.GetDetail(), MaxLines: 2, StyleFunc: func() core.Style { return monoStyle().Merge(core.Style{Color: colors.Muted()}) }},
				}},
				ui.Badge{Text: humanize(tr.GetStatus()), Variant: toneBadge(toneOf(tr.GetStatus()))},
			}})
		}
		children = append(children, ui.Collapsible{
			Open:         traceOpen.Get,
			OnOpenChange: traceOpen.Set,
			Text:         fmt.Sprintf("Under the hood · %d operations", len(trace)),
			TestID:       "trace-" + msg.GetId(),
			Content: core.View{StyleFunc: func() core.Style {
				return core.Style{Margin: core.Edges{Top: 6}, Padding: core.All(10), CornerRadius: 8, Background: colors.Inset(), BorderWidth: 1, BorderColor: colors.Line(), Gap: 6}
			}, Children: traceNodes},
		})
	}

	// Approval Checkpoint card (only when an approval workflow is attached).
	if status := strings.TrimSpace(msg.GetApprovalStatus()); status == "pending" || status == "approved" || status == "denied" {
		msgID := msg.GetId()
		var actions []core.Node
		switch status {
		case "pending":
			actions = []core.Node{
				button(m, "Deny", ui.ButtonOutline, nil, func() { resolveApproval(msgID, false) }),
				ui.Button{
					Text: "Approve", Icon: lucide.Check, Variant: ui.ButtonPrimary,
					TestID:   "btn-approve",
					Disabled: func() bool { return m.Pending("btn-approve-" + msgID) },
					Busy:     func() bool { return m.Pending("btn-approve-" + msgID) },
					OnPress: func() {
						m.Press(action{Key: "btn-approve-" + msgID, Label: "Approve"}, func() {
							resolveApproval(msgID, true)
						})
					},
				},
			}
		case "approved":
			actions = []core.Node{ui.Badge{Text: "Approved & executed", Variant: ui.BadgeSuccess}}
		case "denied":
			actions = []core.Node{ui.Badge{Text: "Denied", Variant: ui.BadgeNeutral}}
		}
		children = append(children, core.View{
			TestID: "approval-" + msgID,
			StyleFunc: func() core.Style {
				border := colors.Accent().Faded(0.45)
				bg := colors.Accent().Faded(0.08)
				if status != "pending" {
					border = colors.Line()
					bg = colors.Inset()
				}
				return core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 12, Padding: core.Symmetric(10, 12), CornerRadius: 9, BorderWidth: 1, BorderColor: border, Background: bg}
			},
			Children: append([]core.Node{
				iconTile(cx, lucide.ShieldCheck, 30),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
					strong(func() string { return orText(msg.GetApprovalTitle(), "Approval checkpoint") }),
					caption(cx, func() string {
						if status == "pending" {
							return "Requires your explicit sign-off before executing in core."
						}
						return "Recorded in Swarmion commit history."
					}),
				}},
			}, actions...),
		})
	}

	style := core.Style{Gap: 10, Padding: core.All(14)}
	if isUser {
		style.Background = colors.Inset()
	}
	return card{TestID: "msg-" + msg.GetId(), Style: style, Children: children}
}

func newThreadSheet(m *Model, open *core.Signal[bool]) core.Node {
	return core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
		titleVal := core.NewSignal(cx, "")
		personaID := core.NewSignal(cx, "")
		if list := m.Personas.Get(); len(list) > 0 {
			personaID.Set(list[0].GetId())
		}
		create := func() {
			req := &pbApic.CreateChatThreadRequest{
				SpaceId:   m.EffectiveSpaceID(),
				Title:     nonEmpty(titleVal.Get()),
				Kind:      "agent",
				PersonaId: personaID.Get(),
			}
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				resp, err := api.CreateChatThread(ctx, req)
				if err != nil {
					return err
				}
				m.post(func() {
					open.Set(false)
					if th := resp.GetThread(); th != nil {
						m.SelectedThreadID.Set(th.GetId())
					}
				})
				return m.refreshChat(ctx, api)
			})
		}
		return ui.Dialog{
			Open: open.Get, OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
			TestID: "new-thread-sheet", Title: "Start a new thread",
			Description: "Durable conversation replicated across your Space peers.",
			Style:       core.Style{Width: core.Pt(440)},
			Children: []core.Node{core.View{Style: core.Style{Gap: 14}, Children: []core.Node{
				field(cx, "Title", titleVal, 0, func(in *ui.Input) { in.Placeholder = "Backup check, App planning, Notes…" }),
				core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
					caption(cx, func() string { return "Persona" }),
					ui.Select[string]{
						TestID: "select-thread-persona", Value: personaID.Get, OnChange: personaID.Set, Placeholder: "Default Space Steward",
						OptionsFunc: func() []ui.Option[string] {
							var opts []ui.Option[string]
							for _, p := range m.Personas.Get() {
								opts = append(opts, ui.Option[string]{Value: p.GetId(), Label: p.GetName() + " · " + autonomyLabel(p.GetAutonomyTier())})
							}
							return opts
						},
					},
				}},
			}}},
			Footer: []core.Node{
				button(m, "Cancel", ui.ButtonGhost, nil, func() { open.Set(false) }),
				button(m, "Create", ui.ButtonPrimary, func() bool { return nonEmpty(titleVal.Get()) == "" }, create),
			},
		}
	}}
}
