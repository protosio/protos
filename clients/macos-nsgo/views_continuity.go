package main

import (
	"context"
	"fmt"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// continuityView shows Digital Continuity & Resilience: real-time score,
// Swarmion certified epoch boundary, SwarmFS scrub integrity, Vault sealed
// secrets, Sovereign Copies, and verified Continuity Snapshots.
func continuityView(cx *core.Scope, m *Model) core.Node {
	createSnapshot := func() {
		spaceID := m.EffectiveSpaceID()
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.CreateContinuitySnapshot(ctx, &pbApic.CreateContinuitySnapshotRequest{
				SpaceId: spaceID,
				Label:   "Verified checkpoint & SwarmFS scrub",
			}); err != nil {
				return err
			}
			_ = m.refreshContinuity(ctx, api)
			_ = m.refreshHome(ctx, api)
			return m.refreshHistory(ctx, api)
		})
	}

	return core.Dynamic(func(cx *core.Scope) core.Node {
		st := m.Continuity.Get()
		if st == nil {
			return core.View{Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}, Children: []core.Node{
				ui.Spinner{Size: 22, Label: "Checking continuity"},
			}}
		}

		score := st.GetResilienceScore()
		scoreTone := toneOK
		if score < 50 {
			scoreTone = toneWarn
		}

		hero := card{TestID: "continuity-hero", Style: core.Style{Direction: core.Row, Gap: 18, AlignItems: core.AlignCenter, Padding: core.All(18)}, Children: []core.Node{
			core.View{Style: core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 4}, Children: []core.Node{
				ui.ProgressRing{Size: 64, LineWidth: 5, Value: func() float32 { return float32(score) / 100.0 }, Label: "Resilience score"},
				strong(func() string { return fmt.Sprintf("%d / 100", score) }),
			}},
			core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 4}, Children: []core.Node{
				core.View{Style: core.Style{Direction: core.Row, Gap: 8, AlignItems: core.AlignCenter}, Children: []core.Node{
					title(func() string { return orText(st.GetHeadline(), "Digital Continuity") }),
					ui.Badge{Text: orText(st.GetSpaceName(), "Personal"), Variant: toneBadge(scoreTone)},
				}},
				para(cx, orText(st.GetSummary(), "Your Swarmion state, encrypted SwarmFS files, and sealed keys remain portable across devices and clouds."), false),
			}},
			button(m, "Create Snapshot", ui.ButtonPrimary, nil, createSnapshot),
		}}

		stats := statRow(
			stat(cx, "Certified Epoch", func() string { return fmt.Sprintf("Epoch %d", st.GetEpochSeq()) },
				func() string {
					return fmt.Sprintf("%d archived · head %s", st.GetArchivedEpochs(), orText(shortHash(st.GetHeadCommit(), 10), "init"))
				}, func() tone { return toneOK }),
			stat(cx, "SwarmFS Store", func() string { return byteCount(st.GetSwarmfsBytes()) },
				func() string { return orText(st.GetSwarmfsCipher(), "Encrypted Prolly Tree") },
				func() tone {
					if st.GetSwarmfsHealthy() {
						return toneOK
					}
					return toneWarn
				}),
			stat(cx, "Vault Sealed", func() string { return fmt.Sprintf("%d secrets", st.GetVaultSealedSecrets()) },
				func() string { return "X25519 + XChaCha20-Poly1305 envelopes" }, nil),
			stat(cx, "Cedar Auth", func() string { return fmt.Sprintf("%d policies", st.GetCedarPolicies()) },
				func() string { return fmt.Sprintf("%d authorized member keys", st.GetCedarMembers()) }, nil),
		)

		copies := st.GetCopies()
		copyRows := make([]core.Node, 0, len(copies)*2)
		for i, c := range copies {
			c := c
			if i > 0 {
				copyRows = append(copyRows, hairline(cx))
			}
			icon := lucide.Laptop
			if c.GetKind() == "machine" {
				icon = lucide.Server
			}
			copyRows = append(copyRows, core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter, Padding: core.Symmetric(10, 14)}, Children: []core.Node{
				iconTile(cx, icon, 32),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
					strong(func() string { return c.GetName() }),
					caption(cx, func() string { return joinNonEmpty(" · ", c.GetLocation(), c.GetDetail()) }),
				}},
				statusBadgeOf(func() string { return c.GetStatus() }),
			}})
		}
		if len(copyRows) == 0 {
			copyRows = append(copyRows, core.View{Style: core.Style{Padding: core.All(14)}, Children: []core.Node{
				caption(cx, func() string { return "No sovereign copies discovered yet." }),
			}})
		}

		snaps := st.GetSnapshots()
		snapRows := make([]core.Node, 0, len(snaps)*2)
		for i, s := range snaps {
			s := s
			if i > 0 {
				snapRows = append(snapRows, hairline(cx))
			}
			snapRows = append(snapRows, core.View{TestID: "snapshot-" + s.GetId(), Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter, Padding: core.Symmetric(10, 14)}, Children: []core.Node{
				iconTile(cx, lucide.ShieldCheck, 32),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
					strong(func() string { return orText(s.GetLabel(), "Verified Snapshot") }),
					caption(cx, func() string {
						return joinNonEmpty(" · ", s.GetTargetKind(), "commit "+shortHash(s.GetCommitHash(), 10), "SwarmFS "+shortHash(s.GetSwarmfsRef(), 10), byteCount(s.GetSizeBytes()), relativeTime(s.GetCreatedAt()))
					}),
				}},
				ui.Badge{Text: orText(capitalize(s.GetStatus()), "Verified"), Variant: ui.BadgeSuccess},
			}})
		}
		if len(snapRows) == 0 {
			snapRows = append(snapRows, core.View{Style: core.Style{Padding: core.All(14)}, Children: []core.Node{
				caption(cx, func() string { return "No snapshots yet. Click Create Snapshot to cut a certified Swarmion epoch and scrub SwarmFS." }),
			}})
		}

		return scrollBody(18,
			hero,
			stats,
			group(cx, "Sovereign Copies", card{TestID: "continuity-copies", Style: core.Style{Padding: core.All(0), Gap: 0}, Children: copyRows}),
			group(cx, "Verified Snapshots", card{TestID: "continuity-snapshots", Style: core.Style{Padding: core.All(0), Gap: 0}, Children: snapRows}),
		)
	})
}
