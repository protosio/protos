package provisioners

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/protosio/protos/internal/db"
	"github.com/protosio/protos/internal/tasks"
)

// Instance deletion is declarative reconciliation over Swarmion desired
// state. desired_status=deleting is the replicated intent; the lifecycle
// executor converges the provider towards it, and every step is idempotent:
// a VM or volume that is already gone counts as deleted, and the final record
// removal runs under the delete operation's stable token, so repeating it
// returns the earlier receipt. Swarmion placement is not final, so a later
// flip of these writes is possible; the db layer logs and counts every flip
// on lifecycle tables (db.EventReceiptMetrics) so its frequency is measured,
// and the next reconcile pass converges again.

// instanceDeleteOperationReceipt records the write that removed the
// instance's records.
type instanceDeleteOperationReceipt struct {
	OperationID       string                  `json:"operation_id"`
	Operation         string                  `json:"operation"`
	ExpectedInvariant instanceDeleteInvariant `json:"expected_invariant"`

	Token                 string `json:"token,omitempty"`
	EventID               string `json:"event_id"`
	Draft                 bool   `json:"draft,omitempty"`
	DraftID               uint64 `json:"draft_id,omitempty"`
	PublishedRootHash     string `json:"published_root_hash"`
	OperationIntentDigest string `json:"operation_intent_digest,omitempty"`
	OperationAuthorPeerID string `json:"operation_author_peer_id,omitempty"`
	CheckpointCommitID    string `json:"checkpoint_commit_id,omitempty"`
	CheckpointRootHash    string `json:"checkpoint_root_hash,omitempty"`
	Status                string `json:"status,omitempty"`
	Placed                bool   `json:"placed,omitempty"`
}

func instanceDeleteReceiptFromPublished(
	operationID string,
	identity instanceDeleteOperationIdentity,
	published db.PublishedWriteReceipt,
) instanceDeleteOperationReceipt {
	return instanceDeleteOperationReceipt{
		OperationID:           strings.TrimSpace(operationID),
		Operation:             instanceLifecycleOperationDelete,
		ExpectedInvariant:     identity.ExpectedInvariant,
		Token:                 identity.Operation.Token(),
		EventID:               published.EventID,
		Draft:                 published.Draft,
		DraftID:               published.DraftID,
		PublishedRootHash:     published.PublishedRootHash,
		OperationIntentDigest: identity.Operation.IntentDigest(),
		OperationAuthorPeerID: identity.Operation.AuthorPeerID(),
		CheckpointCommitID:    published.CheckpointCommitID,
		CheckpointRootHash:    published.CheckpointRootHash,
		Status:                published.Status,
		Placed:                published.Committed,
	}
}

func validateInstanceDeleteOperationReceipt(
	receipt instanceDeleteOperationReceipt,
	identity instanceDeleteOperationIdentity,
	operationID string,
	instanceID string,
) error {
	switch {
	case strings.TrimSpace(receipt.OperationID) == "" || receipt.OperationID != strings.TrimSpace(operationID):
		return fmt.Errorf("instance delete receipt operation ID %q does not match task %q", receipt.OperationID, operationID)
	case receipt.Operation != instanceLifecycleOperationDelete:
		return fmt.Errorf("instance delete receipt operation is %q", receipt.Operation)
	case receipt.ExpectedInvariant.InstanceID != strings.TrimSpace(instanceID):
		return fmt.Errorf("instance delete receipt instance ID %q does not match task instance %q", receipt.ExpectedInvariant.InstanceID, instanceID)
	case receipt.ExpectedInvariant != identity.ExpectedInvariant:
		return fmt.Errorf("instance delete receipt invariant does not match the operation identity")
	case strings.TrimSpace(receipt.OperationIntentDigest) != strings.TrimSpace(identity.Operation.IntentDigest()):
		return fmt.Errorf("instance delete receipt intent digest does not match the operation identity")
	case strings.TrimSpace(receipt.EventID) == "" && (!receipt.Draft || receipt.DraftID == 0):
		return fmt.Errorf("instance delete receipt has no event ID")
	}
	return nil
}

// deleteInstanceImperative converges one instance towards deletion.
func (cm *Manager) deleteInstanceImperative(
	ctx context.Context,
	progress func(int, string, any) error,
	id string,
	localOnly bool,
	operationID string,
	operationIdentity instanceDeleteOperationIdentity,
	persistReceipt func(instanceDeleteOperationReceipt, int, string) error,
) error {
	ctx, cancel := instanceDeleteContext(ctx)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	if progress == nil {
		progress = func(int, string, any) error { return nil }
	}
	if err := validateInstanceDeleteOperationIdentity(operationIdentity, operationID, id, localOnly); err != nil {
		return err
	}

	// A previous attempt may already have removed the records.
	status, err := cm.db.LookupPublishedWriteOperation(ctx, operationIdentity.publishedWriteOperation())
	if err != nil {
		return fmt.Errorf("look up instance delete operation %s: %w", operationID, err)
	}
	switch {
	case status.Pending():
		if status, err = cm.db.WaitPublishedWriteOperation(ctx, operationIdentity.publishedWriteOperation()); err != nil {
			return fmt.Errorf("wait for instance delete operation %s: %w", operationID, err)
		}
	case status.Rejected():
		// The record removal was ordered after a conflicting write and
		// rejected. Desired state still says deleting: converge again.
		log.Warnf("instance delete operation %s was rejected (%s: %s); reconciling again", operationID, status.Reason, status.Detail)
	}
	if status.Accepted() {
		return cm.completeInstanceDelete(ctx, operationID, operationIdentity, status.Receipt, persistReceipt)
	}

	instance, err := cm.getInstanceRecord(id)
	if err != nil {
		if errors.Is(err, stdsql.ErrNoRows) {
			// Already gone from desired state: nothing to converge.
			log.Infof("instance %s is already absent; delete operation %s has nothing to do", id, operationID)
			return nil
		}
		return fmt.Errorf("could not retrieve instance '%s': %w", id, err)
	}
	if err := cm.assertInstanceLifecycleExecutor(instance, operationIdentity.Operation.AuthorPeerID()); err != nil {
		return err
	}
	if strings.TrimSpace(instance.PublicKey) == "" && cm.tasks != nil {
		if task, found, taskErr := cm.tasks.LatestForSubject(InstanceDeploymentTaskStream, taskSubjectInstance, instance.ID); taskErr == nil && found {
			if cancelErr := cm.tasks.Cancel(task.ID, "instance removed"); cancelErr != nil {
				log.Warnf("failed to cancel deployment task for instance '%s': %s", instance.Name, cancelErr.Error())
			}
		}
	}
	if err := progress(10, "marking instance deleting", map[string]string{"instance_id": instance.ID, "instance_name": instance.Name}); err != nil {
		return err
	}
	if err := cm.markInstanceDeleting(ctx, instance); err != nil {
		return err
	}
	instance.DesiredStatus = ServerStateDeleting
	return cm.executeInstanceDelete(ctx, progress, id, localOnly, operationID, operationIdentity, instance, persistReceipt)
}

// executeInstanceDelete removes the provider resources, then the records.
func (cm *Manager) executeInstanceDelete(
	ctx context.Context,
	progress func(int, string, any) error,
	id string,
	localOnly bool,
	operationID string,
	operationIdentity instanceDeleteOperationIdentity,
	instance InstanceInfo,
	persistReceipt func(instanceDeleteOperationReceipt, int, string) error,
) error {
	if err := cm.assertInstanceLifecycleExecutor(instance, operationIdentity.Operation.AuthorPeerID()); err != nil {
		return err
	}
	if !localOnly && !IsUnmanagedInstance(instance) && (instance.Kind == KindCloudVM || instance.Kind == KindLocalVM) {
		if err := cm.deleteProviderInstance(ctx, progress, id, instance); err != nil {
			return err
		}
	}
	if err := progress(90, "deleting instance records", map[string]string{"instance_id": instance.ID}); err != nil {
		return err
	}
	if err := cm.deleteInstanceRecords(ctx, operationID, operationIdentity, instance, persistReceipt); err != nil {
		return fmt.Errorf("failed to delete instance '%s': %w", id, err)
	}
	if err := cm.deleteInstanceSSHKey(instance.ID); err != nil {
		log.Warnf("failed to delete SSH key for instance '%s': %s", instance.Name, err.Error())
	}
	return nil
}

// deleteProviderInstance stops and deletes the VM and its volumes. Resources
// the provider no longer has are treated as deleted.
func (cm *Manager) deleteProviderInstance(ctx context.Context, progress func(int, string, any) error, id string, instance InstanceInfo) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	provider, err := cm.GetProvisioner(instance.KindID)
	if err != nil {
		return fmt.Errorf("could not retrieve cloud '%s': %w", id, err)
	}
	computeProvider, err := requireComputeProvisioner(provider)
	if err != nil {
		return err
	}
	volumeProvider, err := requireVolumeProvisioner(provider)
	if err != nil {
		return err
	}
	if err := provider.Init(); err != nil {
		return fmt.Errorf("could not init cloud '%s': %w", id, err)
	}
	if err := progress(50, "loading provider instance", map[string]string{"instance_id": instance.ID, "provisioner": instance.KindID}); err != nil {
		return err
	}
	vmInfo, providerInstanceID, err := getProviderInstanceInfo(computeProvider, instance)
	if err != nil {
		if errors.Is(err, ErrInstanceNotFound) {
			log.Infof("provider instance for '%s' is already gone", instance.Name)
			return nil
		}
		return fmt.Errorf("failed to get details for instance '%s': %w", id, err)
	}
	if vmInfo.Status == ServerStateRunning {
		log.Infof("Stopping instance '%s' (%s)", instance.Name, providerInstanceID)
		if err := progress(60, "stopping provider instance", map[string]string{"instance_id": instance.ID, "provider_instance_id": providerInstanceID}); err != nil {
			return err
		}
		if err := computeProvider.StopInstance(providerInstanceID, instance.Location); err != nil && !errors.Is(err, ErrInstanceNotFound) {
			log.Warnf("failed to stop instance '%s' before delete; attempting provider delete anyway: %s", id, err.Error())
		}
	}
	for _, vol := range vmInfo.Volumes {
		log.Infof("Deleting volume '%s' (%s) for instance '%s'", vol.Name, vol.VolumeID, id)
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := progress(70, "deleting provider volume", map[string]string{"instance_id": instance.ID, "volume_id": vol.VolumeID}); err != nil {
			return err
		}
		if err := volumeProvider.DeleteVolume(vol.VolumeID, instance.Location); err != nil && !errors.Is(err, ErrInstanceNotFound) {
			return fmt.Errorf("could not delete volume '%s' for instance '%s': %w", vol.VolumeID, id, err)
		}
	}
	log.Infof("Deleting instance '%s' (%s)", instance.Name, providerInstanceID)
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := progress(80, "deleting provider instance", map[string]string{"instance_id": instance.ID, "provider_instance_id": providerInstanceID}); err != nil {
		return err
	}
	if err := computeProvider.DeleteInstance(providerInstanceID, instance.Location); err != nil {
		if !errors.Is(err, ErrInstanceNotFound) {
			return fmt.Errorf("could not delete instance '%s': %w", id, err)
		}
		log.Infof("provider instance '%s' was already deleted", providerInstanceID)
	}
	if cm.afterProviderDelete != nil {
		cm.afterProviderDelete(providerInstanceID)
	}
	return nil
}

// deleteInstanceRecords removes the instance's rows and records the delete
// effect fact in one write under the operation's token.
func (cm *Manager) deleteInstanceRecords(
	ctx context.Context,
	operationID string,
	operationIdentity instanceDeleteOperationIdentity,
	instance InstanceInfo,
	persistReceipt func(instanceDeleteOperationReceipt, int, string) error,
) error {
	if cm == nil || cm.db == nil {
		return fmt.Errorf("provisioner manager database is not configured")
	}
	if strings.TrimSpace(instance.ID) == "" {
		return fmt.Errorf("instance ID is empty")
	}
	operationID = strings.TrimSpace(operationID)
	if operationID == "" {
		return fmt.Errorf("instance delete operation ID is empty")
	}
	if persistReceipt == nil {
		return fmt.Errorf("instance delete receipt persistence is not configured")
	}
	effectFact, err := newInstanceDeleteEffectFact(operationID, operationIdentity)
	if err != nil {
		return fmt.Errorf("build instance delete effect fact: %w", err)
	}
	publisher := cm.publishDeleteOperation
	if publisher == nil {
		publisher = func(ctx context.Context, operation db.PublishedWriteOperation, instance InstanceInfo) (db.PublishedWriteReceipt, error) {
			im, cmmd := createInstanceDeleteMapper(instance.ID)
			return cm.db.WriteOperationContext(ctx, operation, db.OperationWrites{
				Deletes: []db.DeleteMapper{
					db.CreatePeerDeleteMapper(instance.PublicKey),
					createAppDeleteByInstanceMapper(instance.ID),
					im,
					cmmd,
				},
				Inserts: []db.InsertMapper{tasks.InsertOperationFactMapper(effectFact)},
			})
		}
	}
	published, err := publisher(ctx, operationIdentity.publishedWriteOperation(), instance)
	if err != nil {
		return err
	}
	if cm.afterInstanceDeletePublished != nil {
		cm.afterInstanceDeletePublished(published)
	}
	return cm.completeInstanceDelete(ctx, operationID, operationIdentity, published, persistReceipt)
}

// completeInstanceDelete records the delete receipt on the task.
func (cm *Manager) completeInstanceDelete(
	ctx context.Context,
	operationID string,
	operationIdentity instanceDeleteOperationIdentity,
	published db.PublishedWriteReceipt,
	persistReceipt func(instanceDeleteOperationReceipt, int, string) error,
) error {
	receipt := instanceDeleteReceiptFromPublished(operationID, operationIdentity, published)
	if err := persistReceipt(receipt, 94, "instance records deleted"); err != nil {
		return fmt.Errorf("persist instance delete receipt operation_id=%s event_id=%s: %w", receipt.OperationID, receipt.EventID, err)
	}
	if err := cm.deleteInstanceSSHKey(operationIdentity.ExpectedInvariant.InstanceID); err != nil {
		log.Warnf("failed to delete SSH key for instance '%s': %s", operationIdentity.ExpectedInvariant.InstanceID, err.Error())
	}
	return ctx.Err()
}
