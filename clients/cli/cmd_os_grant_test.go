package main

import (
	"context"
	"testing"

	pbApic "github.com/protosio/protos/apic/proto"
	"google.golang.org/grpc"
)

type fakeOSGrantClient struct {
	pbApic.ProtosClientApiClient

	apps           []*pbApic.App
	grants         []*pbApic.AppGrant
	lastPublishReq *pbApic.PublishOSReleaseRequest
	lastSetOSReq   *pbApic.SetInstanceOSVersionRequest
	lastSetGrant   *pbApic.SetAppGrantRequest
	lastRevokeID   string
}

func (f *fakeOSGrantClient) GetApps(_ context.Context, _ *pbApic.GetAppsRequest, _ ...grpc.CallOption) (*pbApic.GetAppsResponse, error) {
	return &pbApic.GetAppsResponse{Apps: f.apps}, nil
}

func (f *fakeOSGrantClient) PublishOSRelease(_ context.Context, in *pbApic.PublishOSReleaseRequest, _ ...grpc.CallOption) (*pbApic.PublishOSReleaseResponse, error) {
	f.lastPublishReq = in
	return &pbApic.PublishOSReleaseResponse{
		Version:         "0.2.0",
		Arch:            "amd64",
		SignerPublicKey: "pub123",
		VerityRootHash:  "deadbeef",
		SlotTotalBytes:  247795712,
		UkiTotalBytes:   16777216,
	}, nil
}

func (f *fakeOSGrantClient) SetInstanceOSVersion(_ context.Context, in *pbApic.SetInstanceOSVersionRequest, _ ...grpc.CallOption) (*pbApic.SetInstanceOSVersionResponse, error) {
	f.lastSetOSReq = in
	return &pbApic.SetInstanceOSVersionResponse{
		UpdatedInstanceIds: []string{"inst-1"},
	}, nil
}

func (f *fakeOSGrantClient) GetRuntimeState(_ context.Context, _ *pbApic.GetRuntimeStateRequest, _ ...grpc.CallOption) (*pbApic.GetRuntimeStateResponse, error) {
	return &pbApic.GetRuntimeStateResponse{
		State: &pbApic.RuntimeState{
			OsVersion:        "0.2.0",
			OsActiveSlot:     "B",
			OsBootCommitted:  true,
			OsVerityRootHash: "04fd5fdbbbe34920",
		},
	}, nil
}

func (f *fakeOSGrantClient) GetInstance(_ context.Context, in *pbApic.GetInstanceRequest, _ ...grpc.CallOption) (*pbApic.GetInstanceResponse, error) {
	return &pbApic.GetInstanceResponse{
		Instance: &pbApic.CloudInstance{
			Name:             in.GetName(),
			DesiredOsVersion: "0.2.0",
		},
	}, nil
}

func (f *fakeOSGrantClient) ListAppGrants(_ context.Context, in *pbApic.ListAppGrantsRequest, _ ...grpc.CallOption) (*pbApic.ListAppGrantsResponse, error) {
	out := make([]*pbApic.AppGrant, 0, len(f.grants))
	for _, g := range f.grants {
		if in.GetAppId() == "" || g.GetAppId() == in.GetAppId() {
			out = append(out, g)
		}
	}
	return &pbApic.ListAppGrantsResponse{Grants: out}, nil
}

func (f *fakeOSGrantClient) SetAppGrant(_ context.Context, in *pbApic.SetAppGrantRequest, _ ...grpc.CallOption) (*pbApic.SetAppGrantResponse, error) {
	f.lastSetGrant = in
	g := &pbApic.AppGrant{
		Id:          "grant-1",
		AppId:       in.GetAppId(),
		SpaceId:     in.GetSpaceId(),
		SubjectKind: in.GetSubjectKind(),
		SubjectId:   in.GetSubjectId(),
		Capability:  in.GetCapability(),
	}
	f.grants = append(f.grants, g)
	return &pbApic.SetAppGrantResponse{Grant: g}, nil
}

func (f *fakeOSGrantClient) RevokeAppGrant(_ context.Context, in *pbApic.RevokeAppGrantRequest, _ ...grpc.CallOption) (*pbApic.RevokeAppGrantResponse, error) {
	f.lastRevokeID = in.GetGrantId()
	return &pbApic.RevokeAppGrantResponse{}, nil
}

func TestOSAndAppGrantCLICommands(t *testing.T) {
	prev := client
	defer func() { client = prev }()

	fake := &fakeOSGrantClient{
		apps: []*pbApic.App{
			{Id: "app-local-1", Name: "probe-local"},
			{Id: "app-scw-2", Name: "probe-scw"},
		},
	}
	client = fake

	if err := publishOSRelease("/tmp/meta.json", "/tmp/priv.key", true, false); err != nil {
		t.Fatalf("publishOSRelease: %v", err)
	}
	if fake.lastPublishReq == nil || fake.lastPublishReq.GetMetaPath() != "/tmp/meta.json" || !fake.lastPublishReq.GetCopyChunks() {
		t.Fatalf("unexpected PublishOSRelease request: %+v", fake.lastPublishReq)
	}

	if err := setInstanceOSVersion("scw-node", "0.2.0", "https://os.example.com"); err != nil {
		t.Fatalf("setInstanceOSVersion: %v", err)
	}
	if fake.lastSetOSReq.GetInstance() != "scw-node" || fake.lastSetOSReq.GetDesiredOsVersion() != "0.2.0" {
		t.Fatalf("unexpected SetInstanceOSVersion request: %+v", fake.lastSetOSReq)
	}

	if err := showOSStatus("scw-node", true); err != nil {
		t.Fatalf("showOSStatus: %v", err)
	}

	// Verify app-name resolution for both target app and subject app.
	if err := setAppGrant("probe-local", "", "app", "probe-scw", "read_api"); err != nil {
		t.Fatalf("setAppGrant: %v", err)
	}
	if fake.lastSetGrant.GetAppId() != "app-local-1" || fake.lastSetGrant.GetSubjectId() != "app-scw-2" {
		t.Fatalf("expected app names resolved to IDs, got %+v", fake.lastSetGrant)
	}

	if err := listAppGrants("probe-local"); err != nil {
		t.Fatalf("listAppGrants: %v", err)
	}

	if err := revokeAppGrant("grant-1"); err != nil {
		t.Fatalf("revokeAppGrant: %v", err)
	}
	if fake.lastRevokeID != "grant-1" {
		t.Fatalf("lastRevokeID = %q, want grant-1", fake.lastRevokeID)
	}
}
