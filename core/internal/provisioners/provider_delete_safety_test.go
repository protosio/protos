package provisioners

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/protosio/protos/internal/db"
	"github.com/protosio/protos/internal/pcrypto"
)

// These tests cover deletion as idempotent reconciliation: provider absence
// counts as deleted, an inconclusive provider lookup never removes records,
// and running a delete again after it completed does nothing.

type deleteFixture struct {
	t           *testing.T
	store       *db.DB
	manager     *Manager
	instance    InstanceInfo
	operationID string
	identity    instanceDeleteOperationIdentity
	provider    *fakeStopFailDeleteProvider
	receipts    []instanceDeleteOperationReceipt
}

func instanceWithTestLifecycleOwner(t *testing.T, store *db.DB, instance InstanceInfo) InstanceInfo {
	t.Helper()
	peerID := strings.TrimSpace(store.LocalPeerID())
	if peerID == "" {
		t.Fatal("test database peer identity is unavailable")
	}
	instance.LifecycleOwnerPeerID = peerID
	return instance
}

func deleteTestInstance(t *testing.T) InstanceInfo {
	t.Helper()
	key, err := pcrypto.GetLocalKey(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return InstanceInfo{
		ID:                  db.MustNewUUIDv7(),
		Name:                "delete-test",
		PublicKey:           key.PublicString(),
		PublicIP:            "203.0.113.42",
		Kind:                KindCloudVM,
		KindID:              "delete-provider",
		ProviderResourceID:  "provider-resource-42",
		DesiredStatus:       ServerStateRunning,
		ReplicationPriority: 17,
		Location:            "test-region",
		Architecture:        "x86_64",
	}
}

func newDeleteFixture(t *testing.T) *deleteFixture {
	t.Helper()
	store := openProvisionerTestDB(t)
	instance := instanceWithTestLifecycleOwner(t, store, deleteTestInstance(t))
	machine, metadata := createInstanceInsertMapper(instance)
	if _, err := db.InsertWithReceiptContext(context.Background(), store, machine, metadata); err != nil {
		t.Fatalf("insert instance: %v", err)
	}
	provider := &fakeStopFailDeleteProvider{instances: map[string]InstanceInfo{
		instance.ProviderResourceID: {
			ID:                 instance.ProviderResourceID,
			ProviderResourceID: instance.ProviderResourceID,
			Status:             ServerStateRunning,
		},
	}}
	manager := newLifecycleTestManager(t, store, newProvisionerRegistry(fakeStopFailDeleteFactory{provider: provider}))
	if err := manager.AddProvisioner(instance.KindID, fakeStopFailDeleteType.String(), nil); err != nil {
		t.Fatal(err)
	}
	operationID := db.MustNewUUIDv7()
	identity, err := newInstanceDeleteOperationIdentity(store, operationID, instance, false, store.LocalPeerID())
	if err != nil {
		t.Fatal(err)
	}
	return &deleteFixture{
		t:           t,
		store:       store,
		manager:     manager,
		instance:    instance,
		operationID: operationID,
		identity:    identity,
		provider:    provider,
	}
}

func (f *deleteFixture) runDelete() error {
	return f.manager.deleteInstanceImperative(
		context.Background(),
		nil,
		f.instance.ID,
		false,
		f.operationID,
		f.identity,
		func(receipt instanceDeleteOperationReceipt, _ int, _ string) error {
			f.receipts = append(f.receipts, receipt)
			return nil
		},
	)
}

func (f *deleteFixture) instanceExists() bool {
	f.t.Helper()
	_, err := f.manager.getInstanceRecord(f.instance.ID)
	if errors.Is(err, stdsql.ErrNoRows) {
		return false
	}
	if err != nil {
		f.t.Fatalf("read instance: %v", err)
	}
	return true
}

func TestProviderLookupErrorDoesNotRemoveRecords(t *testing.T) {
	f := newDeleteFixture(t)
	f.provider.getErr = errors.New("credential endpoint returned resource not found")

	err := f.runDelete()
	if err == nil || !strings.Contains(err.Error(), "credential endpoint") {
		t.Fatalf("delete error = %v, want provider lookup failure", err)
	}
	if f.provider.deleteCalls != 0 {
		t.Fatalf("provider delete calls = %d, want 0 after an inconclusive lookup", f.provider.deleteCalls)
	}
	if !f.instanceExists() {
		t.Fatal("instance records were removed although the provider instance may be live")
	}
	stored, err := f.manager.getInstanceRecord(f.instance.ID)
	if err != nil || !IsDeletingInstance(stored) {
		t.Fatalf("instance = %+v (%v), want desired status deleting", stored, err)
	}
}

func TestProviderAbsenceCountsAsDeleted(t *testing.T) {
	f := newDeleteFixture(t)
	f.provider.getErr = fmt.Errorf("%w: %s", ErrInstanceNotFound, f.instance.ProviderResourceID)

	if err := f.runDelete(); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if f.provider.deleteCalls != 0 {
		t.Fatalf("provider delete calls = %d, want 0 for an already-absent instance", f.provider.deleteCalls)
	}
	if f.instanceExists() {
		t.Fatal("instance records remain after delete")
	}
	if len(f.receipts) != 1 || f.receipts[0].EventID == "" || !f.receipts[0].Placed {
		t.Fatalf("receipts = %+v, want one placed delete receipt", f.receipts)
	}
}

func TestProviderNotFoundOnDeleteCountsAsDeleted(t *testing.T) {
	f := newDeleteFixture(t)
	f.provider.deleteErr = fmt.Errorf("%w: %s", ErrInstanceNotFound, f.instance.ProviderResourceID)

	if err := f.runDelete(); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if f.provider.deleteCalls != 1 {
		t.Fatalf("provider delete calls = %d, want 1", f.provider.deleteCalls)
	}
	if f.instanceExists() {
		t.Fatal("instance records remain after delete")
	}
}

func TestVolumeFailurePreservesInstanceForRetry(t *testing.T) {
	f := newDeleteFixture(t)
	providerInstance := f.provider.instances[f.instance.ProviderResourceID]
	providerInstance.Volumes = []VolumeInfo{{VolumeID: "attached-volume-id", Name: f.instance.Name}}
	f.provider.instances[f.instance.ProviderResourceID] = providerInstance
	volumeErr := errors.New("provider volume remains attached")
	f.provider.volumeErr = volumeErr

	if err := f.runDelete(); !errors.Is(err, volumeErr) {
		t.Fatalf("delete error = %v, want provider volume failure", err)
	}
	if f.provider.deleteCalls != 0 {
		t.Fatalf("provider instance delete calls = %d, want 0 after volume failure", f.provider.deleteCalls)
	}
	if !f.instanceExists() {
		t.Fatal("instance records were removed after a volume failure")
	}

	// The retry converges once the volume can be removed.
	f.provider.volumeErr = nil
	if err := f.runDelete(); err != nil {
		t.Fatalf("retry delete: %v", err)
	}
	if f.instanceExists() {
		t.Fatal("instance records remain after retry")
	}
}

func TestRepeatedDeleteIsIdempotent(t *testing.T) {
	f := newDeleteFixture(t)
	if err := f.runDelete(); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if f.provider.stopCalls != 1 || f.provider.deleteCalls != 1 {
		t.Fatalf("provider stop/delete calls = %d/%d, want 1/1", f.provider.stopCalls, f.provider.deleteCalls)
	}
	first := f.receipts[len(f.receipts)-1]

	// A crash after the record removal reruns the task: the operation token
	// resolves to the earlier write and the provider is not touched again.
	if err := f.runDelete(); err != nil {
		t.Fatalf("repeat delete: %v", err)
	}
	if f.provider.stopCalls != 1 || f.provider.deleteCalls != 1 {
		t.Fatalf("provider stop/delete calls after repeat = %d/%d, want 1/1", f.provider.stopCalls, f.provider.deleteCalls)
	}
	again := f.receipts[len(f.receipts)-1]
	if again.EventID != first.EventID {
		t.Fatalf("repeat receipt event %s, want the earlier %s", again.EventID, first.EventID)
	}
}

func TestDraftDeleteReceiptValidates(t *testing.T) {
	f := newDeleteFixture(t)
	draftReceipt := instanceDeleteReceiptFromPublished(f.operationID, f.identity, db.PublishedWriteReceipt{
		Draft:   true,
		DraftID: 7,
		Status:  "draft",
		Token:   f.identity.Operation.Token(),
	})
	if err := validateInstanceDeleteOperationReceipt(draftReceipt, f.identity, f.operationID, f.instance.ID); err != nil {
		t.Fatalf("draft delete receipt rejected: %v", err)
	}
	emptyReceipt := draftReceipt
	emptyReceipt.Draft = false
	emptyReceipt.DraftID = 0
	if err := validateInstanceDeleteOperationReceipt(emptyReceipt, f.identity, f.operationID, f.instance.ID); err == nil {
		t.Fatal("expected receipt without event ID or draft ID to fail validation")
	}
}

func TestUnmanagedInstanceSkipsProviderStatusAndDelete(t *testing.T) {
	f := newDeleteFixture(t)
	unmanaged := InstanceInfo{
		ID:            db.MustNewUUIDv7(),
		Name:          "manual-local-vm",
		Kind:          KindLocalVM,
		KindID:        "local-id",
		DesiredStatus: ServerStateRunning,
		PublicKey:     f.instance.PublicKey,
		PublicIP:      "127.0.0.1",
	}
	if !IsUnmanagedInstance(unmanaged) {
		t.Fatalf("expected KindID=%q to be treated as unmanaged", unmanaged.KindID)
	}
	status, err := f.manager.retrieveInstanceStatus(unmanaged)
	if err != nil {
		t.Fatalf("retrieveInstanceStatus on unmanaged instance failed: %v", err)
	}
	if status != ServerStateRunning {
		t.Fatalf("unmanaged status = %q, want %q", status, ServerStateRunning)
	}
}
