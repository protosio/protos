package apic

import (
	"context"
	"fmt"
	"strings"

	pbApic "github.com/protosio/protos/apic/proto"
	"github.com/protosio/protos/internal/catalog"
	"github.com/protosio/protos/internal/chat"
	"github.com/protosio/protos/internal/spaces"
)

func (b *Backend) spacesManager() (*spaces.Manager, error) {
	if b.protosClient == nil || b.protosClient.SpacesManager == nil {
		if b.protosClient != nil && b.protosClient.DB != nil {
			return spaces.NewManager(b.protosClient.DB, b.protosClient.FilesManager), nil
		}
		return nil, fmt.Errorf("spaces manager is not configured")
	}
	return b.protosClient.SpacesManager, nil
}

func (b *Backend) chatManager() (*chat.Manager, error) {
	if b.protosClient != nil && b.protosClient.ChatManager != nil {
		return b.protosClient.ChatManager, nil
	}
	sm, err := b.spacesManager()
	if err != nil {
		return nil, err
	}
	return chat.NewManager(b.protosClient.DB, sm, b.protosClient.FilesManager), nil
}

//
// Certified Swarmion Epoch Checkpoints
//

func (b *Backend) CreateEpochCheckpoint(ctx context.Context, _ *pbApic.CreateEpochCheckpointRequest) (*pbApic.CreateEpochCheckpointResponse, error) {
	if b.protosClient == nil || b.protosClient.DB == nil {
		return nil, fmt.Errorf("database is not configured")
	}
	cp, err := b.protosClient.DB.CreateEpochCheckpoint(ctx)
	if err != nil {
		return nil, fmt.Errorf("create epoch checkpoint: %w", err)
	}
	return &pbApic.CreateEpochCheckpointResponse{
		EpochSeq:      cp.EpochSeq,
		EpochId:       cp.EpochID,
		GenesisCommit: cp.GenesisCommit,
		GenesisRoot:   cp.GenesisRoot,
	}, nil
}

//
// Spaces
//

func (b *Backend) ListSpaces(ctx context.Context, _ *pbApic.ListSpacesRequest) (*pbApic.ListSpacesResponse, error) {
	sm, err := b.spacesManager()
	if err != nil {
		return nil, err
	}
	list, err := sm.ListSpaces(ctx)
	if err != nil {
		return nil, err
	}
	resp := &pbApic.ListSpacesResponse{Spaces: make([]*pbApic.Space, 0, len(list))}
	for _, s := range list {
		resp.Spaces = append(resp.Spaces, spaceToProto(s))
	}
	return resp, nil
}

func (b *Backend) CreateSpace(ctx context.Context, in *pbApic.CreateSpaceRequest) (*pbApic.CreateSpaceResponse, error) {
	sm, err := b.spacesManager()
	if err != nil {
		return nil, err
	}
	sp, err := sm.CreateSpace(ctx, in.GetName(), in.GetKind(), in.GetColor(), in.GetDescription())
	if err != nil {
		return nil, err
	}
	if cm, err := b.chatManager(); err == nil {
		_, _, _ = cm.EnsureSpaceDefaults(ctx, sp.ID)
	}
	return &pbApic.CreateSpaceResponse{Space: spaceToProto(sp)}, nil
}

func spaceToProto(s spaces.Space) *pbApic.Space {
	return &pbApic.Space{
		Id:               s.ID,
		Name:             s.Name,
		Kind:             s.Kind,
		Color:            s.Color,
		SwarmfsScope:     s.SwarmFSScope,
		SwarmfsNamespace: s.SwarmFSNamespace,
		Description:      s.Description,
		CreatedAt:        s.CreatedAt,
	}
}

//
// SwarmFS Space Files
//

func (b *Backend) ListSpaceFiles(ctx context.Context, in *pbApic.ListSpaceFilesRequest) (*pbApic.ListSpaceFilesResponse, error) {
	if b.protosClient == nil || b.protosClient.FilesManager == nil {
		return nil, fmt.Errorf("SwarmFS files manager is not configured")
	}
	sm, err := b.spacesManager()
	if err != nil {
		return nil, err
	}
	sp, err := sm.ResolveSpace(ctx, in.GetSpaceId())
	if err != nil {
		return nil, err
	}
	entries, err := b.protosClient.FilesManager.List(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace, in.GetPath())
	if err != nil {
		return nil, err
	}
	resp := &pbApic.ListSpaceFilesResponse{
		SpaceId: sp.ID,
		Path:    strings.TrimSpace(in.GetPath()),
		Entries: make([]*pbApic.SpaceFileEntry, 0, len(entries)),
	}
	for _, e := range entries {
		resp.Entries = append(resp.Entries, &pbApic.SpaceFileEntry{
			SpaceId:       e.SpaceID,
			Name:          e.Name,
			Path:          e.Path,
			IsDir:         e.IsDir,
			SizeBytes:     e.SizeBytes,
			ModTimeUnix:   e.ModTimeUnix,
			LogicalHash:   e.LogicalHash,
			PinnedOffline: e.PinnedOffline,
			SyncState:     e.SyncState,
		})
	}
	return resp, nil
}

func (b *Backend) ReadSpaceFile(ctx context.Context, in *pbApic.ReadSpaceFileRequest) (*pbApic.ReadSpaceFileResponse, error) {
	if b.protosClient == nil || b.protosClient.FilesManager == nil {
		return nil, fmt.Errorf("SwarmFS files manager is not configured")
	}
	sm, err := b.spacesManager()
	if err != nil {
		return nil, err
	}
	sp, err := sm.ResolveSpace(ctx, in.GetSpaceId())
	if err != nil {
		return nil, err
	}
	file, err := b.protosClient.FilesManager.ReadFile(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace, in.GetPath())
	if err != nil {
		return nil, err
	}
	return &pbApic.ReadSpaceFileResponse{
		SpaceId:     file.SpaceID,
		Path:        file.Path,
		Content:     file.Content,
		SizeBytes:   file.SizeBytes,
		LogicalHash: file.LogicalHash,
		CommitHash:  file.CommitHash,
	}, nil
}

func (b *Backend) WriteSpaceFile(ctx context.Context, in *pbApic.WriteSpaceFileRequest) (*pbApic.WriteSpaceFileResponse, error) {
	if b.protosClient == nil || b.protosClient.FilesManager == nil {
		return nil, fmt.Errorf("SwarmFS files manager is not configured")
	}
	sm, err := b.spacesManager()
	if err != nil {
		return nil, err
	}
	sp, err := sm.ResolveSpace(ctx, in.GetSpaceId())
	if err != nil {
		return nil, err
	}
	file, err := b.protosClient.FilesManager.WriteFile(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace, in.GetPath(), in.GetContent(), in.GetMessage())
	if err != nil {
		return nil, err
	}
	return &pbApic.WriteSpaceFileResponse{
		SpaceId:     file.SpaceID,
		Path:        file.Path,
		SizeBytes:   file.SizeBytes,
		LogicalHash: file.LogicalHash,
		CommitHash:  file.CommitHash,
	}, nil
}

func (b *Backend) CreateSpaceFolder(ctx context.Context, in *pbApic.CreateSpaceFolderRequest) (*pbApic.CreateSpaceFolderResponse, error) {
	if b.protosClient == nil || b.protosClient.FilesManager == nil {
		return nil, fmt.Errorf("SwarmFS files manager is not configured")
	}
	sm, err := b.spacesManager()
	if err != nil {
		return nil, err
	}
	sp, err := sm.ResolveSpace(ctx, in.GetSpaceId())
	if err != nil {
		return nil, err
	}
	if err := b.protosClient.FilesManager.CreateFolder(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace, in.GetPath()); err != nil {
		return nil, err
	}
	return &pbApic.CreateSpaceFolderResponse{}, nil
}

func (b *Backend) DeleteSpaceFile(ctx context.Context, in *pbApic.DeleteSpaceFileRequest) (*pbApic.DeleteSpaceFileResponse, error) {
	if b.protosClient == nil || b.protosClient.FilesManager == nil {
		return nil, fmt.Errorf("SwarmFS files manager is not configured")
	}
	sm, err := b.spacesManager()
	if err != nil {
		return nil, err
	}
	sp, err := sm.ResolveSpace(ctx, in.GetSpaceId())
	if err != nil {
		return nil, err
	}
	if err := b.protosClient.FilesManager.Delete(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace, in.GetPath()); err != nil {
		return nil, err
	}
	return &pbApic.DeleteSpaceFileResponse{}, nil
}

func (b *Backend) SetFilePinPolicy(ctx context.Context, in *pbApic.SetFilePinPolicyRequest) (*pbApic.SetFilePinPolicyResponse, error) {
	if b.protosClient == nil || b.protosClient.FilesManager == nil {
		return nil, fmt.Errorf("SwarmFS files manager is not configured")
	}
	sm, err := b.spacesManager()
	if err != nil {
		return nil, err
	}
	sp, err := sm.ResolveSpace(ctx, in.GetSpaceId())
	if err != nil {
		return nil, err
	}
	if err := b.protosClient.FilesManager.SetPinPolicy(ctx, sp.ID, in.GetPath(), in.GetPinned()); err != nil {
		return nil, err
	}
	return &pbApic.SetFilePinPolicyResponse{}, nil
}

func (b *Backend) CreateFileShareLink(ctx context.Context, in *pbApic.CreateFileShareLinkRequest) (*pbApic.CreateFileShareLinkResponse, error) {
	if b.protosClient == nil || b.protosClient.FilesManager == nil {
		return nil, fmt.Errorf("SwarmFS files manager is not configured")
	}
	sm, err := b.spacesManager()
	if err != nil {
		return nil, err
	}
	sp, err := sm.ResolveSpace(ctx, in.GetSpaceId())
	if err != nil {
		return nil, err
	}
	uri, err := b.protosClient.FilesManager.CreateShareLink(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace, in.GetPath())
	if err != nil {
		return nil, err
	}
	return &pbApic.CreateFileShareLinkResponse{CapabilityUri: uri}, nil
}

func (b *Backend) GetStorageSummary(ctx context.Context, in *pbApic.GetStorageSummaryRequest) (*pbApic.GetStorageSummaryResponse, error) {
	if b.protosClient == nil || b.protosClient.FilesManager == nil {
		return nil, fmt.Errorf("SwarmFS files manager is not configured")
	}
	sm, err := b.spacesManager()
	if err != nil {
		return nil, err
	}
	sp, err := sm.ResolveSpace(ctx, in.GetSpaceId())
	if err != nil {
		return nil, err
	}
	summary, err := b.protosClient.FilesManager.StorageSummary(ctx, sp.ID, sp.Name, sp.SwarmFSScope, sp.SwarmFSNamespace)
	if err != nil {
		return nil, err
	}
	return &pbApic.GetStorageSummaryResponse{
		Summary: &pbApic.StorageSummary{
			SpaceId:        summary.SpaceID,
			Scope:          summary.Scope,
			Namespace:      summary.Namespace,
			HeadCommit:     summary.HeadCommit,
			TreeRoot:       summary.TreeRoot,
			BlobStoreBytes: summary.BlobStoreBytes,
			MountedSpaces:  int32(summary.MountedSpaces),
			PinnedPaths:    int32(summary.PinnedPaths),
			Reads:          summary.Reads,
			Writes:         summary.Writes,
			Cipher:         summary.Cipher,
			Healthy:        summary.Healthy,
		},
	}, nil
}

//
// Continuity & Resilience
//

func (b *Backend) GetContinuityStatus(ctx context.Context, in *pbApic.GetContinuityStatusRequest) (*pbApic.GetContinuityStatusResponse, error) {
	sm, err := b.spacesManager()
	if err != nil {
		return nil, err
	}
	st, err := sm.GetContinuityStatus(ctx, in.GetSpaceId())
	if err != nil {
		return nil, err
	}
	resp := &pbApic.ContinuityStatus{
		SpaceId:            st.SpaceID,
		SpaceName:          st.SpaceName,
		ResilienceScore:    int32(st.ResilienceScore),
		Headline:           st.Headline,
		Summary:            st.Summary,
		EpochSeq:           st.EpochSeq,
		EpochId:            st.EpochID,
		ArchivedEpochs:     int32(st.ArchivedEpochs),
		HeadCommit:         st.HeadCommit,
		SwarmfsBytes:       st.SwarmFSBytes,
		SwarmfsHealthy:     st.SwarmFSHealthy,
		SwarmfsCipher:      st.SwarmFSCipher,
		VaultSealedSecrets: int32(st.VaultSealedSecrets),
		CedarMembers:       int32(st.CedarMembers),
		CedarPolicies:      int32(st.CedarPolicies),
		ResponsivePeers:    int32(st.ResponsivePeers),
	}
	for _, c := range st.Copies {
		resp.Copies = append(resp.Copies, &pbApic.ContinuityCopy{
			Name:      c.Name,
			Kind:      c.Kind,
			Location:  c.Location,
			Status:    c.Status,
			Detail:    c.Detail,
			LastCheck: c.LastCheck,
		})
	}
	for _, s := range st.Snapshots {
		resp.Snapshots = append(resp.Snapshots, continuitySnapshotToProto(s))
	}
	return &pbApic.GetContinuityStatusResponse{Status: resp}, nil
}

func (b *Backend) CreateContinuitySnapshot(ctx context.Context, in *pbApic.CreateContinuitySnapshotRequest) (*pbApic.CreateContinuitySnapshotResponse, error) {
	sm, err := b.spacesManager()
	if err != nil {
		return nil, err
	}
	snap, err := sm.CreateSnapshot(ctx, in.GetSpaceId(), in.GetLabel())
	if err != nil {
		return nil, err
	}
	return &pbApic.CreateContinuitySnapshotResponse{Snapshot: continuitySnapshotToProto(snap)}, nil
}

func continuitySnapshotToProto(s spaces.ContinuitySnapshot) *pbApic.ContinuitySnapshot {
	return &pbApic.ContinuitySnapshot{
		Id:         s.ID,
		SpaceId:    s.SpaceID,
		TargetKind: s.TargetKind,
		Label:      s.Label,
		CommitHash: s.CommitHash,
		RootHash:   s.RootHash,
		SwarmfsRef: s.SwarmFSRef,
		SizeBytes:  s.SizeBytes,
		VerifiedAt: s.VerifiedAt,
		Status:     s.Status,
		CreatedAt:  s.CreatedAt,
	}
}

//
// App Catalog & Default-Deny Grants
//

func (b *Backend) ListAppCatalog(_ context.Context, _ *pbApic.ListAppCatalogRequest) (*pbApic.ListAppCatalogResponse, error) {
	items := catalog.List()
	resp := &pbApic.ListAppCatalogResponse{Items: make([]*pbApic.AppCatalogItem, 0, len(items))}
	for _, item := range items {
		resp.Items = append(resp.Items, &pbApic.AppCatalogItem{
			Id:           item.ID,
			Name:         item.Name,
			Category:     item.Category,
			Mode:         item.Mode,
			Summary:      item.Summary,
			InstallerRef: item.InstallerRef,
			WebPort:      int32(item.WebPort),
			Persistence:  item.Persistence,
			Permissions:  append([]string(nil), item.Permissions...),
			ManifestCue:  item.ManifestCUE,
		})
	}
	return resp, nil
}

func (b *Backend) ListAppGrants(ctx context.Context, in *pbApic.ListAppGrantsRequest) (*pbApic.ListAppGrantsResponse, error) {
	grants, err := catalog.ListGrants(ctx, b.protosClient.DB, in.GetAppId())
	if err != nil {
		return nil, err
	}
	resp := &pbApic.ListAppGrantsResponse{Grants: make([]*pbApic.AppGrant, 0, len(grants))}
	for _, g := range grants {
		resp.Grants = append(resp.Grants, appGrantToProto(g))
	}
	return resp, nil
}

func (b *Backend) SetAppGrant(ctx context.Context, in *pbApic.SetAppGrantRequest) (*pbApic.SetAppGrantResponse, error) {
	actor := "admin"
	if info, err := b.GetUserInfo(ctx, &pbApic.GetUserInfoRequest{}); err == nil && info.GetUsername() != "" {
		actor = info.GetUsername()
	}
	g, err := catalog.SetGrant(ctx, b.protosClient.DB, in.GetAppId(), in.GetSpaceId(), in.GetSubjectKind(), in.GetSubjectId(), in.GetCapability(), actor)
	if err != nil {
		return nil, err
	}
	return &pbApic.SetAppGrantResponse{Grant: appGrantToProto(g)}, nil
}

func (b *Backend) RevokeAppGrant(ctx context.Context, in *pbApic.RevokeAppGrantRequest) (*pbApic.RevokeAppGrantResponse, error) {
	if err := catalog.RevokeGrant(ctx, b.protosClient.DB, in.GetGrantId()); err != nil {
		return nil, err
	}
	return &pbApic.RevokeAppGrantResponse{}, nil
}

func appGrantToProto(g catalog.AppGrant) *pbApic.AppGrant {
	return &pbApic.AppGrant{
		Id:          g.ID,
		AppId:       g.AppID,
		SpaceId:     g.SpaceID,
		SubjectKind: g.SubjectKind,
		SubjectId:   g.SubjectID,
		Capability:  g.Capability,
		GrantedBy:   g.GrantedBy,
		CreatedAt:   g.CreatedAt,
	}
}

//
// Sovereign Personas & Durable Replicated Chat
//

func (b *Backend) ListPersonas(ctx context.Context, in *pbApic.ListPersonasRequest) (*pbApic.ListPersonasResponse, error) {
	cm, err := b.chatManager()
	if err != nil {
		return nil, err
	}
	list, err := cm.ListPersonas(ctx, in.GetSpaceId())
	if err != nil {
		return nil, err
	}
	resp := &pbApic.ListPersonasResponse{Personas: make([]*pbApic.Persona, 0, len(list))}
	for _, p := range list {
		resp.Personas = append(resp.Personas, personaToProto(p))
	}
	return resp, nil
}

func (b *Backend) CreatePersona(ctx context.Context, in *pbApic.CreatePersonaRequest) (*pbApic.CreatePersonaResponse, error) {
	cm, err := b.chatManager()
	if err != nil {
		return nil, err
	}
	p, err := cm.CreatePersona(ctx, in.GetSpaceId(), in.GetName(), in.GetRole(), in.GetDescription(), in.GetAutonomyTier(), in.GetHostMachineId())
	if err != nil {
		return nil, err
	}
	return &pbApic.CreatePersonaResponse{Persona: personaToProto(p)}, nil
}

func (b *Backend) UpdatePersonaAutonomy(ctx context.Context, in *pbApic.UpdatePersonaAutonomyRequest) (*pbApic.UpdatePersonaAutonomyResponse, error) {
	cm, err := b.chatManager()
	if err != nil {
		return nil, err
	}
	p, err := cm.UpdatePersonaAutonomy(ctx, in.GetPersonaId(), in.GetAutonomyTier())
	if err != nil {
		return nil, err
	}
	return &pbApic.UpdatePersonaAutonomyResponse{Persona: personaToProto(p)}, nil
}

func (b *Backend) ListChatThreads(ctx context.Context, in *pbApic.ListChatThreadsRequest) (*pbApic.ListChatThreadsResponse, error) {
	cm, err := b.chatManager()
	if err != nil {
		return nil, err
	}
	threads, err := cm.ListThreads(ctx, in.GetSpaceId())
	if err != nil {
		return nil, err
	}
	resp := &pbApic.ListChatThreadsResponse{Threads: make([]*pbApic.ChatThread, 0, len(threads))}
	for _, th := range threads {
		resp.Threads = append(resp.Threads, chatThreadToProto(th))
	}
	return resp, nil
}

func (b *Backend) CreateChatThread(ctx context.Context, in *pbApic.CreateChatThreadRequest) (*pbApic.CreateChatThreadResponse, error) {
	cm, err := b.chatManager()
	if err != nil {
		return nil, err
	}
	th, err := cm.CreateThread(ctx, in.GetSpaceId(), in.GetTitle(), in.GetKind(), in.GetPersonaId())
	if err != nil {
		return nil, err
	}
	return &pbApic.CreateChatThreadResponse{Thread: chatThreadToProto(th)}, nil
}

func (b *Backend) ListChatMessages(ctx context.Context, in *pbApic.ListChatMessagesRequest) (*pbApic.ListChatMessagesResponse, error) {
	cm, err := b.chatManager()
	if err != nil {
		return nil, err
	}
	msgs, err := cm.ListMessages(ctx, in.GetThreadId())
	if err != nil {
		return nil, err
	}
	resp := &pbApic.ListChatMessagesResponse{Messages: make([]*pbApic.ChatMessage, 0, len(msgs))}
	for _, m := range msgs {
		resp.Messages = append(resp.Messages, chatMessageToProto(m))
	}
	return resp, nil
}

func (b *Backend) SendChatMessage(ctx context.Context, in *pbApic.SendChatMessageRequest) (*pbApic.SendChatMessageResponse, error) {
	cm, err := b.chatManager()
	if err != nil {
		return nil, err
	}
	senderName, senderDevice := b.localActorLabels(ctx)
	userMsg, replyMsg, err := cm.SendMessage(ctx, in.GetThreadId(), in.GetText(), senderName, senderDevice)
	if err != nil {
		return nil, err
	}
	return &pbApic.SendChatMessageResponse{
		UserMessage:  chatMessageToProto(userMsg),
		ReplyMessage: chatMessageToProto(replyMsg),
	}, nil
}

func (b *Backend) ResolveChatApproval(ctx context.Context, in *pbApic.ResolveChatApprovalRequest) (*pbApic.ResolveChatApprovalResponse, error) {
	cm, err := b.chatManager()
	if err != nil {
		return nil, err
	}
	actorName, actorDevice := b.localActorLabels(ctx)
	outcome, err := cm.ResolveApproval(ctx, in.GetMessageId(), in.GetApprove(), actorName, actorDevice)
	if err != nil {
		return nil, err
	}
	return &pbApic.ResolveChatApprovalResponse{OutcomeMessage: chatMessageToProto(outcome)}, nil
}

func (b *Backend) localActorLabels(ctx context.Context) (string, string) {
	name := "You"
	device := "This Mac"
	if info, err := b.GetUserInfo(ctx, &pbApic.GetUserInfoRequest{}); err == nil && info.GetUsername() != "" {
		name = info.GetUsername()
	}
	if b.protosClient != nil && b.protosClient.Manager != nil {
		if dev, err := b.protosClient.Manager.GetCurrentDevice(); err == nil && strings.TrimSpace(dev.Name) != "" {
			device = dev.Name
		}
	}
	return name, device
}

func personaToProto(p chat.Persona) *pbApic.Persona {
	return &pbApic.Persona{
		Id:            p.ID,
		SpaceId:       p.SpaceID,
		Name:          p.Name,
		Role:          p.Role,
		Description:   p.Description,
		HostMachineId: p.HostMachineID,
		AutonomyTier:  p.AutonomyTier,
		PublicKey:     p.PublicKey,
		Status:        p.Status,
		CreatedAt:     p.CreatedAt,
	}
}

func chatThreadToProto(t chat.Thread) *pbApic.ChatThread {
	return &pbApic.ChatThread{
		Id:        t.ID,
		SpaceId:   t.SpaceID,
		Title:     t.Title,
		Kind:      t.Kind,
		PersonaId: t.PersonaID,
		Pinned:    t.Pinned,
		UpdatedAt: t.UpdatedAt,
		CreatedAt: t.CreatedAt,
	}
}

func chatMessageToProto(m chat.Message) *pbApic.ChatMessage {
	out := &pbApic.ChatMessage{
		Id:              m.ID,
		ThreadId:        m.ThreadID,
		SpaceId:         m.SpaceID,
		AuthorKind:      m.AuthorKind,
		AuthorId:        m.AuthorID,
		AuthorName:      m.AuthorName,
		AuthorDevice:    m.AuthorDevice,
		Summary:         m.Summary,
		PlanSteps:       append([]string(nil), m.PlanSteps...),
		ApprovalStatus:  m.ApprovalStatus,
		ApprovalTitle:   m.ApprovalTitle,
		WriteEventId:    m.WriteEventID,
		ReplicatedPeers: int32(m.ReplicatedPeers),
		CreatedAt:       m.CreatedAt,
	}
	for _, tr := range m.Trace {
		out.Trace = append(out.Trace, &pbApic.ChatTraceEntry{
			Tool:   tr.Tool,
			Detail: tr.Detail,
			Status: tr.Status,
		})
	}
	return out
}

//
// Declarative Protos OS A/B Delta OTA Rollout
//

func (b *Backend) SetInstanceOSVersion(ctx context.Context, in *pbApic.SetInstanceOSVersionRequest) (*pbApic.SetInstanceOSVersionResponse, error) {
	if b.protosClient == nil || b.protosClient.ProvisionerManager == nil {
		return nil, fmt.Errorf("provisioner manager is not configured")
	}
	updatedIDs, confirmation, err := b.protosClient.ProvisionerManager.SetInstanceOSVersion(
		ctx,
		in.GetInstance(),
		in.GetDesiredOsVersion(),
		in.GetOsReleaseUrl(),
	)
	if err != nil {
		return nil, err
	}
	return &pbApic.SetInstanceOSVersionResponse{
		UpdatedInstanceIds: updatedIDs,
		Confirmation:       publishedWriteConfirmationToProto(confirmation),
	}, nil
}

func (b *Backend) PublishOSRelease(_ context.Context, in *pbApic.PublishOSReleaseRequest) (*pbApic.PublishOSReleaseResponse, error) {
	if b.protosClient == nil || b.protosClient.OSOTAProvider == nil {
		return nil, fmt.Errorf("OS OTA provider is not configured")
	}
	sr, pubB64, err := b.protosClient.OSOTAProvider.PublishFromMeta(
		in.GetMetaPath(),
		in.GetPrivKeyPath(),
		in.GetCopyChunks(),
	)
	if err != nil {
		return nil, err
	}
	return &pbApic.PublishOSReleaseResponse{
		Version:         sr.Manifest.Version,
		Arch:            sr.Manifest.Arch,
		SignerPublicKey: pubB64,
		VerityRootHash:  sr.Manifest.VerityRootHash,
		SlotTotalBytes:  sr.Manifest.SlotTotalBytes,
		UkiTotalBytes:   sr.Manifest.UKITotalBytes,
	}, nil
}
