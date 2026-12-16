package main

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	pbApic "github.com/protosio/protos/apic/proto"
)

// filesView browses, edits, pins offline, and shares zero-knowledge capability
// links for the active Space's embedded SwarmFS encrypted Prolly-tree drive.
func filesView(cx *core.Scope, m *Model) core.Node {
	fileContent := core.NewSignal(cx, "")
	fileMeta := sig[*pbApic.ReadSpaceFileResponse](cx, nil)
	loadingFile := core.NewSignal(cx, false)
	shareLink := core.NewSignal(cx, "")
	newNoteOpen := core.NewSignal(cx, false)
	newFolderOpen := core.NewSignal(cx, false)
	confirmDelete := core.NewSignal(cx, false)

	selectedEntry := func() *pbApic.SpaceFileEntry {
		p := m.SelectedFilePath.Get()
		for _, e := range m.SpaceFiles.Get() {
			if e.GetPath() == p {
				return e
			}
		}
		return nil
	}

	navigateDir := func(dir string) {
		m.CurrentFilesPath.Set(strings.Trim(dir, "/"))
		m.SelectedFilePath.Set("")
		fileMeta.Set(nil)
		fileContent.Set("")
		shareLink.Set("")
		m.Run(m.refreshFiles)
	}

	openFile := func(entry *pbApic.SpaceFileEntry) {
		if entry.GetIsDir() {
			navigateDir(entry.GetPath())
			return
		}
		target := entry.GetPath()
		spaceID := m.EffectiveSpaceID()
		m.SelectedFilePath.Set(target)
		shareLink.Set("")
		loadingFile.Set(true)
		fileMeta.Set(nil)
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			resp, err := api.ReadSpaceFile(ctx, &pbApic.ReadSpaceFileRequest{
				SpaceId: spaceID,
				Path:    target,
			})
			m.post(func() {
				if m.SelectedFilePath.Get() != target {
					return
				}
				loadingFile.Set(false)
				if err == nil {
					fileMeta.Set(resp)
					fileContent.Set(strings.ToValidUTF8(string(resp.GetContent()), ""))
				}
			})
			return err
		})
	}

	saveFile := func() {
		target := m.SelectedFilePath.Get()
		if target == "" {
			return
		}
		spaceID := m.EffectiveSpaceID()
		body := []byte(fileContent.Get())
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			resp, err := api.WriteSpaceFile(ctx, &pbApic.WriteSpaceFileRequest{
				SpaceId: spaceID,
				Path:    target,
				Content: body,
				Message: "Updated " + path.Base(target),
			})
			if err != nil {
				return err
			}
			m.post(func() {
				if prev := fileMeta.Get(); prev != nil {
					fileMeta.Set(&pbApic.ReadSpaceFileResponse{
						SpaceId:     resp.GetSpaceId(),
						Path:        resp.GetPath(),
						Content:     body,
						SizeBytes:   resp.GetSizeBytes(),
						LogicalHash: resp.GetLogicalHash(),
						CommitHash:  resp.GetCommitHash(),
					})
				}
			})
			return m.refreshFiles(ctx, api)
		})
	}

	togglePin := func(target string, pinned bool) {
		spaceID := m.EffectiveSpaceID()
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.SetFilePinPolicy(ctx, &pbApic.SetFilePinPolicyRequest{
				SpaceId: spaceID,
				Path:    target,
				Pinned:  pinned,
			}); err != nil {
				return err
			}
			return m.refreshFiles(ctx, api)
		})
	}

	createShare := func(target string) {
		spaceID := m.EffectiveSpaceID()
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			resp, err := api.CreateFileShareLink(ctx, &pbApic.CreateFileShareLinkRequest{
				SpaceId: spaceID,
				Path:    target,
			})
			if err != nil {
				return err
			}
			uri := resp.GetCapabilityUri()
			m.post(func() {
				shareLink.Set(uri)
				cx.SetClipboard(uri)
				m.Toasts.Show(ui.ToastContent{Type: ui.ToastSuccess, Title: "Capability link copied", Description: "Decryption key stays in the #fragment."})
			})
			return nil
		})
	}

	deleteSelected := func() {
		target := m.SelectedFilePath.Get()
		if target == "" {
			return
		}
		spaceID := m.EffectiveSpaceID()
		m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
			if _, err := api.DeleteSpaceFile(ctx, &pbApic.DeleteSpaceFileRequest{
				SpaceId: spaceID,
				Path:    target,
			}); err != nil {
				return err
			}
			m.post(func() {
				m.SelectedFilePath.Set("")
				fileMeta.Set(nil)
				fileContent.Set("")
				shareLink.Set("")
			})
			return m.refreshFiles(ctx, api)
		})
	}

	breadcrumbs := core.Dynamic(func(cx *core.Scope) core.Node {
		spaceName := "Personal"
		if sp := m.ActiveSpace(); sp != nil {
			spaceName = sp.GetName()
		}
		nodes := []core.Node{
			ui.Button{Text: spaceName, Icon: lucide.FolderOpen, Variant: ui.ButtonGhost, Size: ui.SizeSmall, TestID: "crumb-root",
				OnPress: func() { navigateDir("") }},
		}
		cur := strings.Trim(m.CurrentFilesPath.Get(), "/")
		if cur != "" {
			parts := strings.Split(cur, "/")
			acc := ""
			for i, seg := range parts {
				if i > 0 {
					acc += "/"
				}
				acc += seg
				target := acc
				nodes = append(nodes,
					caption(cx, func() string { return "/" }),
					ui.Button{Text: seg, Variant: ui.ButtonGhost, Size: ui.SizeSmall, OnPress: func() { navigateDir(target) }},
				)
			}
		}
		return core.View{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 4, Wrap: core.Wrap}, Children: nodes}
	})

	telemetry := core.Dynamic(func(cx *core.Scope) core.Node {
		sum := m.StorageSummary.Get()
		if sum == nil {
			return nil
		}
		t := toneOK
		if !sum.GetHealthy() {
			t = toneWarn
		}
		return core.View{TestID: "swarmfs-telemetry", Style: core.Style{Padding: core.Edges{Left: 20, Right: 20, Bottom: 8}}, Children: []core.Node{
			card{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 14, Padding: core.Symmetric(9, 14)}, Children: []core.Node{
				dotLabel(cx, func() tone { return t }, func() string {
					return joinNonEmpty(" · ", "SwarmFS", orText(sum.GetCipher(), "Encrypted Prolly Tree"))
				}),
				caption(cx, func() string { return fmt.Sprintf("Scope /%s/%s", sum.GetScope(), sum.GetNamespace()) }),
				core.View{Style: core.Style{FlexGrow: 1}},
				caption(cx, func() string {
					return fmt.Sprintf("%s stored · %d pinned · head %s", byteCount(sum.GetBlobStoreBytes()), sum.GetPinnedPaths(), orText(shortHash(sum.GetHeadCommit(), 10), "init"))
				}),
			}},
		}}
	})

	list := core.Dynamic(func(cx *core.Scope) core.Node {
		entries := m.SpaceFiles.Get()
		if len(entries) == 0 {
			return emptyState(cx, lucide.Folder, "This folder is empty", "Create a note or folder in this Space's encrypted SwarmFS drive.",
				button(m, "New Note", ui.ButtonPrimary, nil, func() { newNoteOpen.Set(true) }),
				button(m, "New Folder", ui.ButtonOutline, nil, func() { newFolderOpen.Set(true) }))
		}
		rows := make([]core.Node, 0, len(entries))
		for _, e := range entries {
			e := e
			p := e.GetPath()
			icon := lucide.FileText
			if e.GetIsDir() {
				icon = lucide.Folder
			}
			metaText := "Folder"
			if !e.GetIsDir() {
				metaText = joinNonEmpty(" · ", formatBytesUint(e.GetSizeBytes()), unixLabel(e.GetModTimeUnix()))
			}
			rowChildren := []core.Node{
				iconTile(cx, icon, 32),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
					strong(func() string { return e.GetName() }),
					caption(cx, func() string { return metaText }),
				}},
			}
			if e.GetPinnedOffline() {
				rowChildren = append(rowChildren, chip(cx, lucide.Pin, func() string { return "Offline" }))
			}
			rowChildren = append(rowChildren, ui.Badge{Text: orText(capitalize(e.GetSyncState()), "Synced"), Variant: ui.BadgeNeutral})
			rows = append(rows, listRow{
				TestID:   "file-" + strings.ReplaceAll(p, "/", "_"),
				Label:    e.GetName(),
				Selected: func() bool { return m.SelectedFilePath.Get() == p },
				OnPress:  func() { openFile(e) },
				Children: rowChildren,
			})
		}
		return core.View{TestID: "files-list", Style: core.Style{Gap: 2}, Children: rows}
	})

	inspector := core.Dynamic(func(cx *core.Scope) core.Node {
		entry := selectedEntry()
		if entry == nil {
			return emptyState(cx, lucide.FileText, "Select a file", "Inspect its SwarmFS hash, pin it offline on this Mac, edit, or mint a zero-knowledge share link.")
		}
		target := entry.GetPath()
		pinned := entry.GetPinnedOffline()
		meta := fileMeta.Get()

		nodes := []core.Node{
			core.View{Style: core.Style{Direction: core.Row, Gap: 12, AlignItems: core.AlignCenter}, Children: []core.Node{
				iconTile(cx, lucide.FileText, 40),
				core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, MinWidth: core.Pt(0), Gap: 2}, Children: []core.Node{
					title(func() string { return entry.GetName() }),
					caption(cx, func() string { return "/" + target }),
				}},
				ui.IconButton{
					Icon: lucide.Trash, Label: "Delete " + entry.GetName(), Variant: ui.IconButtonGhost, TestID: "btn-delete-file",
					Tint: func() core.Color { return cx.Palette().Danger }, OnPress: func() { confirmDelete.Set(true) },
				},
			}},
			card{Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10, Padding: core.Symmetric(10, 12)}, Children: []core.Node{
				core.View{Style: core.Style{FlexGrow: 1, Gap: 2}, Children: []core.Node{
					strong(func() string { return "Keep offline on this Mac" }),
					caption(cx, func() string { return "Pin SwarmFS chunks locally even when offline." }),
				}},
				ui.Switch{
					TestID:   "file-pin-toggle",
					Label:    "Keep offline on this Mac",
					Checked:  func() bool { return pinned },
					OnChange: func(on bool) { togglePin(target, on) },
				},
			}},
			core.View{Style: core.Style{Direction: core.Row, Gap: 8}, Children: []core.Node{
				button(m, "Save file", ui.ButtonPrimary, func() bool { return loadingFile.Get() }, saveFile),
				button(m, "Copy Share Link", ui.ButtonOutline, nil, func() { createShare(target) }),
			}},
		}

		if uri := shareLink.Get(); uri != "" {
			nodes = append(nodes, group(cx, "Zero-knowledge capability link", monoPane(cx, func() string { return uri }, 52)))
		}

		if loadingFile.Get() {
			nodes = append(nodes, ui.Progress{Indeterminate: func() bool { return true }, Label: "Decrypting from SwarmFS"})
		} else {
			nodes = append(nodes, group(cx, "Content", ui.Input{
				TestID:    "file-editor",
				Multiline: true,
				Value:     fileContent.Get,
				OnChange:  fileContent.Set,
				Style:     monoStyle().Merge(core.Style{MinHeight: core.Pt(220)}),
			}))
		}

		nodes = append(nodes, group(cx, "SwarmFS integrity", details(cx,
			detail{Label: "Size", Value: formatBytesUint(entry.GetSizeBytes())},
			detail{Label: "Logical hash", Value: orText(meta.GetLogicalHash(), entry.GetLogicalHash()), Mono: true, Copy: true},
			detail{Label: "Commit hash", Value: meta.GetCommitHash(), Mono: true, Copy: true},
			detail{Label: "Sync state", Value: orText(capitalize(entry.GetSyncState()), "Synced")},
		)))

		return core.View{TestID: "file-inspector", Style: core.Style{Gap: 14}, Children: nodes}
	})

	return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
		core.View{Style: core.Style{Padding: core.Edges{Top: 14, Left: 20, Right: 20, Bottom: 8}}, Children: []core.Node{
			toolbarRow([]core.Node{breadcrumbs},
				button(m, "New Folder", ui.ButtonOutline, nil, func() { newFolderOpen.Set(true) }),
				button(m, "New Note", ui.ButtonPrimary, nil, func() { newNoteOpen.Set(true) }),
			),
		}},
		telemetry,
		split(cx, ui.ScrollView{Style: core.Style{FlexGrow: 1, FlexShrink: 1, FlexBasis: core.Pt(0), MinHeight: core.Pt(0)}, Children: []core.Node{
			core.View{TestID: "files", Style: core.Style{Padding: core.Symmetric(6, 12)}, Children: []core.Node{list}},
		}}, inspector, 400),
		newNoteSheet(m, newNoteOpen, func(createdPath string) {
			m.SelectedFilePath.Set(createdPath)
		}),
		newFolderSheet(m, newFolderOpen),
		ui.AlertDialog{
			Open: confirmDelete.Get, OnOpenChange: func(open bool, _ base.Reason) { confirmDelete.Set(open) },
			TitleFunc:   func() string { return "Delete " + path.Base(m.SelectedFilePath.Get()) + "?" },
			Description: "Removes the file from this Space's current SwarmFS tree (prior versions remain in SwarmFS history).",
			Actions: []ui.AlertAction{
				{Text: "Cancel", Role: core.AlertCancel},
				{Text: "Delete", Role: core.AlertDestructive, Variant: ui.ButtonDanger, TestID: "btn-confirm-delete-file", OnPress: deleteSelected},
			},
		},
	}}
}

func newNoteSheet(m *Model, open *core.Signal[bool], onCreated func(string)) core.Node {
	return core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
		name := core.NewSignal(cx, "note.md")
		body := core.NewSignal(cx, "# Sovereign Note\n\nStored inside SwarmFS encrypted Prolly trees.\n")
		create := func() {
			rel := strings.Trim(nonEmpty(name.Get()), "/")
			if dir := strings.Trim(m.CurrentFilesPath.Get(), "/"); dir != "" {
				rel = dir + "/" + rel
			}
			spaceID := m.EffectiveSpaceID()
			content := []byte(body.Get())
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				if _, err := api.WriteSpaceFile(ctx, &pbApic.WriteSpaceFileRequest{
					SpaceId: spaceID,
					Path:    rel,
					Content: content,
					Message: "Created " + rel,
				}); err != nil {
					return err
				}
				m.post(func() {
					open.Set(false)
					if onCreated != nil {
						onCreated(rel)
					}
				})
				return m.refreshFiles(ctx, api)
			})
		}
		return ui.Dialog{
			Open: open.Get, OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
			TestID: "new-note-sheet", Title: "New Note in SwarmFS",
			Description: "Encrypted locally before committing to this Space's Prolly tree.",
			Style:       core.Style{Width: core.Pt(500)},
			Children: []core.Node{core.View{Style: core.Style{Gap: 12}, Children: []core.Node{
				field(cx, "File name", name, 0, func(in *ui.Input) { in.Placeholder = "notes.md" }),
				core.View{Style: core.Style{Gap: 4}, Children: []core.Node{
					caption(cx, func() string { return "Content" }),
					ui.Input{TestID: "field-note-body", Multiline: true, Value: body.Get, OnChange: body.Set,
						Style: monoStyle().Merge(core.Style{MinHeight: core.Pt(160)})},
				}},
			}}},
			Footer: []core.Node{
				button(m, "Cancel", ui.ButtonGhost, nil, func() { open.Set(false) }),
				button(m, "Create note", ui.ButtonPrimary, func() bool { return nonEmpty(name.Get()) == "" }, create),
			},
		}
	}}
}

func newFolderSheet(m *Model, open *core.Signal[bool]) core.Node {
	return core.Show{When: open.Get, Then: func(cx *core.Scope) core.Node {
		name := core.NewSignal(cx, "")
		create := func() {
			rel := strings.Trim(nonEmpty(name.Get()), "/")
			if dir := strings.Trim(m.CurrentFilesPath.Get(), "/"); dir != "" {
				rel = dir + "/" + rel
			}
			spaceID := m.EffectiveSpaceID()
			m.Run(func(ctx context.Context, api pbApic.ProtosClientApiClient) error {
				if _, err := api.CreateSpaceFolder(ctx, &pbApic.CreateSpaceFolderRequest{
					SpaceId: spaceID,
					Path:    rel,
				}); err != nil {
					return err
				}
				m.post(func() { open.Set(false) })
				return m.refreshFiles(ctx, api)
			})
		}
		return ui.Dialog{
			Open: open.Get, OnOpenChange: func(v bool, _ base.Reason) { open.Set(v) },
			TestID: "new-folder-sheet", Title: "New Folder",
			Style:  core.Style{Width: core.Pt(420)},
			Children: []core.Node{
				field(cx, "Folder name", name, 0, func(in *ui.Input) { in.Placeholder = "Projects" }),
			},
			Footer: []core.Node{
				button(m, "Cancel", ui.ButtonGhost, nil, func() { open.Set(false) }),
				button(m, "Create folder", ui.ButtonPrimary, func() bool { return nonEmpty(name.Get()) == "" }, create),
			},
		}
	}}
}
