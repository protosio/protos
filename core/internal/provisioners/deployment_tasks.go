package provisioners

import (
	"bytes"
	"context"
	stdsql "database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/protosio/protos/internal/db"
	"github.com/protosio/protos/internal/release"
	"github.com/protosio/protos/internal/tasks"
)

const (
	InstanceDeploymentTaskStream     = "provisioners.instance.deploy"
	InstanceLifecycleTaskStream      = "provisioners.instance.lifecycle"
	ProvisionerImageUploadTaskStream = "provisioners.image.upload"

	taskSubjectInstance         = "instance"
	taskSubjectProvisionerImage = "provisioner_image"

	instanceLifecycleOperationReconcile = "reconcile"
	instanceLifecycleOperationDelete    = "delete"
	instanceDeleteInvariantAbsent       = "instance_absent"
	instanceDeleteRecoveryObserveLimit  = 5 * time.Second
	instanceDeleteRecoveryModel         = "immutable_operation_recovery_v1"
	instanceOperationRecoveryVersion    = 1
	instancePeerDrainAuthorizationFact  = "instance_peer_drain_authorization"

	// Instance delete is an idempotent multi-phase lifecycle (mark deleting,
	// remove apps, durable peer removal, provider stop, record deletion). Allowing
	// a bounded number of attempts lets a delete that fails on a transient
	// control-plane error (APIC deadline, host-agent network reconfigure) resume
	// itself on the next task tick instead of needing a fresh RemoveInstance call.
	instanceDeleteMaxAttempts = 3
)

type deployInstanceTaskPayload struct {
	PendingInstanceID string          `json:"pending_instance_id"`
	InstanceName      string          `json:"instance_name"`
	CloudName         string          `json:"cloud_name"`
	CloudLocation     string          `json:"cloud_location"`
	Release           release.Release `json:"release"`
	MachineType       string          `json:"machine_type"`
}

type deployInstanceTaskResult struct {
	PendingInstanceID  string `json:"pending_instance_id"`
	InstanceID         string `json:"instance_id"`
	ProviderResourceID string `json:"provider_resource_id"`
	PublicIP           string `json:"public_ip"`
	PublicKey          string `json:"public_key"`
}

type instanceLifecycleTaskPayload struct {
	InstanceID      string                           `json:"instance_id"`
	InstanceName    string                           `json:"instance_name"`
	Operation       string                           `json:"operation"`
	DesiredStatus   string                           `json:"desired_status"`
	LocalOnly       bool                             `json:"local_only"`
	DesiredSig      string                           `json:"desired_sig,omitempty"`
	RequestedByAPI  bool                             `json:"requested_by_api,omitempty"`
	RecoveryModel   string                           `json:"recovery_model,omitempty"`
	DeleteOperation *instanceDeleteOperationIdentity `json:"delete_operation,omitempty"`
}

type instanceLifecycleTaskResult struct {
	InstanceID    string                          `json:"instance_id"`
	InstanceName  string                          `json:"instance_name"`
	Operation     string                          `json:"operation"`
	DesiredStatus string                          `json:"desired_status,omitempty"`
	Deleted       bool                            `json:"deleted,omitempty"`
	Changed       bool                            `json:"changed,omitempty"`
	DeleteReceipt *instanceDeleteOperationReceipt `json:"delete_receipt,omitempty"`
}

type instanceDeleteInvariant struct {
	Kind       string `json:"kind"`
	InstanceID string `json:"instance_id"`
	PeerID     string `json:"peer_id,omitempty"`
}

// instanceDeleteOperationIdentity is replicated before the final delete can
// publish. It is sufficient to resolve the original Swarmion event after a
// process restart even when DeleteReceipt was never checkpointed.
type instanceDeleteOperationIdentity struct {
	RecoveryVersion   int                        `json:"recovery_version"`
	Operation         db.PublishedWriteOperation `json:"operation"`
	ExpectedInvariant instanceDeleteInvariant    `json:"expected_invariant"`
}

func sameInstanceDeleteOperationIdentity(left, right instanceDeleteOperationIdentity) bool {
	return left.RecoveryVersion == right.RecoveryVersion &&
		left.Operation.Equal(right.Operation) &&
		left.ExpectedInvariant == right.ExpectedInvariant
}

// instanceDeleteEffectFactPayload is the immutable application meaning that
// is inserted in the same SQL transaction as the final record deletion. It
// deliberately excludes task progress and execution ownership.
type instanceDeleteEffectFactPayload struct {
	RecoveryVersion    int                        `json:"recovery_version"`
	PublishedOperation db.PublishedWriteOperation `json:"published_operation"`
	OperationID        string                     `json:"operation_id"`
	Operation          string                     `json:"operation"`
	ExpectedInvariant  instanceDeleteInvariant    `json:"expected_invariant"`
}

// instanceDeleteReceiptFactPayload contains only exact receipt identity
// available in the public runtime contract.
// Checkpoint and durability observations remain mutable projections and never
// participate in this fact's deterministic identity.
type instanceDeleteReceiptFactPayload struct {
	RecoveryVersion       int                        `json:"recovery_version"`
	PublishedOperation    db.PublishedWriteOperation `json:"published_operation"`
	OperationID           string                     `json:"operation_id"`
	Operation             string                     `json:"operation"`
	ExpectedInvariant     instanceDeleteInvariant    `json:"expected_invariant"`
	EventID               string                     `json:"event_id"`
	Draft                 bool                       `json:"draft,omitempty"`
	DraftID               uint64                     `json:"draft_id,omitempty"`
	PublishedRootHash     string                     `json:"published_root_hash"`
	OperationIntentDigest string                     `json:"operation_intent_digest"`
	OperationAuthorPeerID string                     `json:"operation_author_peer_id"`
}

type uploadLocalImageTaskPayload struct {
	ImagePath       string `json:"image_path"`
	ImageName       string `json:"image_name"`
	ProvisionerName string `json:"provisioner_name"`
	Location        string `json:"location"`
	TimeoutSeconds  int64  `json:"timeout_seconds"`
}

type uploadLocalImageTaskResult struct {
	ImageID         string `json:"image_id"`
	ImageName       string `json:"image_name"`
	ProvisionerName string `json:"provisioner_name"`
	Location        string `json:"location"`
}

func (cm *Manager) registerTaskStreams() error {
	if err := tasks.Register(cm.tasks, tasks.Stream[deployInstanceTaskPayload, deployInstanceTaskResult]{
		Name:    InstanceDeploymentTaskStream,
		Recover: cm.recoverDeployInstanceTask,
		Run:     cm.runDeployInstanceTask,
	}); err != nil {
		return err
	}
	if err := tasks.Register(cm.tasks, tasks.Stream[instanceLifecycleTaskPayload, instanceLifecycleTaskResult]{
		Name:    InstanceLifecycleTaskStream,
		Recover: cm.recoverInstanceLifecycleTask,
		Run:     cm.runInstanceLifecycleTask,
	}); err != nil {
		return err
	}
	return tasks.Register(cm.tasks, tasks.Stream[uploadLocalImageTaskPayload, uploadLocalImageTaskResult]{
		Name: ProvisionerImageUploadTaskStream,
		Run:  cm.runUploadLocalImageTask,
	})
}

// recoverDeployInstanceTask prevents whole-operation replay once a provider
// resource or authenticated peer identity has been published. Those fields are
// replicated recovery authority: startup must preserve the running task until
// an explicit resume workflow continues that exact resource.
func (cm *Manager) recoverDeployInstanceTask(
	_ context.Context,
	recovery *tasks.RecoveryContext[deployInstanceTaskPayload],
) (tasks.StreamRecoveryDisposition, error) {
	payload := recovery.Payload()
	pendingID := strings.TrimSpace(payload.PendingInstanceID)
	if pendingID == "" {
		return tasks.StreamRecoveryReady, tasks.MarkPermanent(fmt.Errorf("deployment task missing pending instance id"))
	}
	instance, err := db.SelectOne(cm.db, createInstanceQueryMapper(pendingID))
	if err != nil {
		if errors.Is(err, stdsql.ErrNoRows) {
			return tasks.StreamRecoveryReady, nil
		}
		return tasks.StreamRecoveryDeferred, fmt.Errorf("inspect interrupted deployment %s: %w", pendingID, err)
	}
	if deploymentInstanceRequiresRecovery(instance) {
		return tasks.StreamRecoveryDeferred, nil
	}
	return tasks.StreamRecoveryReady, nil
}

func deploymentInstanceRequiresRecovery(instance InstanceInfo) bool {
	return strings.TrimSpace(instance.ProviderResourceID) != "" || strings.TrimSpace(instance.PublicKey) != ""
}

func classifyDeploymentTaskError(err error) error {
	if errors.Is(err, ErrInstanceInitializationRecoveryRequired) {
		return tasks.MarkPermanent(err)
	}
	return err
}

// recoverInstanceLifecycleTask resolves immutable delete operation facts before
// generic recovery changes interrupted running-state bookkeeping.
func (cm *Manager) recoverInstanceLifecycleTask(
	ctx context.Context,
	recovery *tasks.RecoveryContext[instanceLifecycleTaskPayload],
) (tasks.StreamRecoveryDisposition, error) {
	payload := recovery.Payload()
	if strings.TrimSpace(payload.Operation) != instanceLifecycleOperationDelete {
		return tasks.StreamRecoveryReady, nil
	}
	if err := validateInstanceDeleteTaskPayloadModel(payload, recovery.Task().ID); err != nil {
		return tasks.StreamRecoveryReady, tasks.MarkPermanent(err)
	}
	// Deletion is idempotent reconciliation, so an interrupted delete simply
	// runs again: it resumes from whatever the provider and the database
	// show now.
	return tasks.StreamRecoveryReady, nil
}

func validateInstanceDeleteTaskPayloadModel(payload instanceLifecycleTaskPayload, taskID string) error {
	model := strings.TrimSpace(payload.RecoveryModel)
	if model != instanceDeleteRecoveryModel {
		return fmt.Errorf(
			"instance delete task %s uses unsupported recovery model %q; preview key/digest-only facts are not accepted, immutable operation recovery v1 is required",
			strings.TrimSpace(taskID),
			model,
		)
	}
	if payload.DeleteOperation == nil {
		return fmt.Errorf("instance delete task %s is missing its immutable operation identity", strings.TrimSpace(taskID))
	}
	return validateInstanceDeleteOperationIdentity(
		*payload.DeleteOperation,
		strings.TrimSpace(taskID),
		strings.TrimSpace(payload.InstanceID),
		payload.LocalOnly,
	)
}

func newPendingInstanceID() string {
	return db.MustNewUUIDv7()
}

func newInstanceDeleteOperationIdentity(
	store *db.DB,
	operationID string,
	instance InstanceInfo,
	localOnly bool,
	authorPeerID string,
) (instanceDeleteOperationIdentity, error) {
	operationID = strings.TrimSpace(operationID)
	if operationID == "" {
		return instanceDeleteOperationIdentity{}, fmt.Errorf("instance delete operation ID is empty")
	}
	peerID := ""
	if strings.TrimSpace(instance.PublicKey) != "" {
		peerID, _ = db.PeerIDFromPublicKeyString(instance.PublicKey)
	}
	invariant := instanceDeleteInvariant{
		Kind:       instanceDeleteInvariantAbsent,
		InstanceID: strings.TrimSpace(instance.ID),
		PeerID:     strings.TrimSpace(peerID),
	}
	operation, err := store.NewPublishedWriteOperation(
		db.OperationSchemaInstanceDelete,
		[]byte(operationID),
		[]byte(invariant.InstanceID),
		[]byte(strconv.FormatBool(localOnly)),
		[]byte(invariant.Kind),
		[]byte(invariant.PeerID),
	)
	if err != nil {
		return instanceDeleteOperationIdentity{}, err
	}
	if strings.TrimSpace(authorPeerID) != operation.AuthorPeerID() {
		return instanceDeleteOperationIdentity{}, fmt.Errorf(
			"instance delete author %q does not match runtime recovery author %q",
			strings.TrimSpace(authorPeerID), operation.AuthorPeerID(),
		)
	}
	return instanceDeleteOperationIdentity{
		RecoveryVersion:   instanceOperationRecoveryVersion,
		Operation:         operation,
		ExpectedInvariant: invariant,
	}, nil
}

func (identity instanceDeleteOperationIdentity) publishedWriteOperation() db.PublishedWriteOperation {
	return identity.Operation
}

func newInstanceDeleteEffectFact(
	operationID string,
	identity instanceDeleteOperationIdentity,
) (tasks.OperationFact, error) {
	return tasks.NewOperationFact(
		operationID,
		tasks.OperationFactKindEffect,
		identity.publishedWriteOperation(),
		taskSubjectInstance,
		identity.ExpectedInvariant.InstanceID,
		instanceDeleteEffectFactPayload{
			RecoveryVersion:    instanceOperationRecoveryVersion,
			PublishedOperation: identity.Operation,
			OperationID:        strings.TrimSpace(operationID),
			Operation:          instanceLifecycleOperationDelete,
			ExpectedInvariant:  identity.ExpectedInvariant,
		},
	)
}

func newInstanceDeleteReceiptFact(
	receipt instanceDeleteOperationReceipt,
	identity instanceDeleteOperationIdentity,
) (tasks.OperationFact, error) {
	return tasks.NewOperationFact(
		receipt.OperationID,
		tasks.OperationFactKindReceipt,
		identity.Operation,
		taskSubjectInstance,
		receipt.ExpectedInvariant.InstanceID,
		instanceDeleteReceiptFactPayload{
			RecoveryVersion:       instanceOperationRecoveryVersion,
			PublishedOperation:    identity.Operation,
			OperationID:           strings.TrimSpace(receipt.OperationID),
			Operation:             instanceLifecycleOperationDelete,
			ExpectedInvariant:     receipt.ExpectedInvariant,
			EventID:               strings.TrimSpace(receipt.EventID),
			Draft:                 receipt.Draft,
			DraftID:               receipt.DraftID,
			PublishedRootHash:     strings.TrimSpace(receipt.PublishedRootHash),
			OperationIntentDigest: strings.TrimSpace(receipt.OperationIntentDigest),
			OperationAuthorPeerID: strings.TrimSpace(receipt.OperationAuthorPeerID),
		},
	)
}

func instanceDeleteIdentityFromEffectFact(fact tasks.OperationFact) (instanceDeleteOperationIdentity, error) {
	var payload instanceDeleteEffectFactPayload
	if err := decodeOperationFactPayload(fact.Payload, &payload); err != nil {
		return instanceDeleteOperationIdentity{}, fmt.Errorf("decode instance delete effect fact: %w", err)
	}
	identity := instanceDeleteOperationIdentity{
		RecoveryVersion:   payload.RecoveryVersion,
		Operation:         payload.PublishedOperation,
		ExpectedInvariant: payload.ExpectedInvariant,
	}
	if payload.RecoveryVersion != instanceOperationRecoveryVersion ||
		payload.PublishedOperation.Key() != strings.TrimSpace(fact.OperationKey) ||
		payload.PublishedOperation.IntentDigest() != strings.TrimSpace(fact.IntentDigest) ||
		payload.PublishedOperation.AuthorPeerID() != strings.TrimSpace(fact.AuthorPeerID) ||
		strings.TrimSpace(payload.OperationID) != strings.TrimSpace(fact.TaskID) ||
		strings.TrimSpace(payload.Operation) != instanceLifecycleOperationDelete ||
		strings.TrimSpace(fact.SubjectType) != taskSubjectInstance ||
		strings.TrimSpace(fact.SubjectID) != strings.TrimSpace(payload.ExpectedInvariant.InstanceID) {
		return instanceDeleteOperationIdentity{}, fmt.Errorf("%w: invalid instance delete effect fact task_id=%s", tasks.ErrOperationFactConflict, fact.TaskID)
	}
	return identity, nil
}

func (cm *Manager) readInstanceDeleteReceiptFact(
	ctx context.Context,
	operationID string,
	identity instanceDeleteOperationIdentity,
) (instanceDeleteOperationReceipt, bool, error) {
	if cm == nil || cm.tasks == nil {
		return instanceDeleteOperationReceipt{}, false, fmt.Errorf("read instance delete receipt fact: manager is not configured")
	}
	fact, found, err := cm.tasks.OperationFact(ctx, operationID, tasks.OperationFactKindReceipt)
	if err != nil {
		return instanceDeleteOperationReceipt{}, false, fmt.Errorf("read instance delete receipt fact %s: %w", operationID, err)
	}
	if !found {
		return instanceDeleteOperationReceipt{}, false, nil
	}
	receipt, err := instanceDeleteReceiptFromFact(fact, identity)
	if err != nil {
		return instanceDeleteOperationReceipt{}, false, err
	}
	if err := validateInstanceDeleteOperationReceipt(
		receipt,
		identity,
		operationID,
		identity.ExpectedInvariant.InstanceID,
	); err != nil {
		return instanceDeleteOperationReceipt{}, false, fmt.Errorf(
			"%w: invalid instance delete receipt fact task_id=%s: %s",
			tasks.ErrOperationFactConflict,
			operationID,
			err.Error(),
		)
	}
	return receipt, true, nil
}

func instanceDeleteReceiptFactsMatch(left, right instanceDeleteOperationReceipt) bool {
	return left.OperationID == right.OperationID &&
		left.Operation == right.Operation &&
		left.ExpectedInvariant == right.ExpectedInvariant &&
		left.EventID == right.EventID &&
		left.Draft == right.Draft &&
		left.DraftID == right.DraftID &&
		left.PublishedRootHash == right.PublishedRootHash &&
		left.OperationIntentDigest == right.OperationIntentDigest &&
		left.OperationAuthorPeerID == right.OperationAuthorPeerID
}

func instanceDeleteReceiptFromFact(
	fact tasks.OperationFact,
	identity instanceDeleteOperationIdentity,
) (instanceDeleteOperationReceipt, error) {
	if fact.Kind != tasks.OperationFactKindReceipt {
		return instanceDeleteOperationReceipt{}, fmt.Errorf(
			"%w: unsupported instance delete receipt fact kind %q task_id=%s",
			tasks.ErrOperationFactConflict,
			fact.Kind,
			fact.TaskID,
		)
	}
	var payload instanceDeleteReceiptFactPayload
	if err := decodeOperationFactPayload(fact.Payload, &payload); err != nil {
		return instanceDeleteOperationReceipt{}, fmt.Errorf("decode instance delete receipt fact: %w", err)
	}
	receipt := instanceDeleteOperationReceipt{
		OperationID:           strings.TrimSpace(payload.OperationID),
		Operation:             strings.TrimSpace(payload.Operation),
		ExpectedInvariant:     payload.ExpectedInvariant,
		EventID:               strings.TrimSpace(payload.EventID),
		Draft:                 payload.Draft,
		DraftID:               payload.DraftID,
		PublishedRootHash:     strings.TrimSpace(payload.PublishedRootHash),
		OperationIntentDigest: strings.TrimSpace(payload.OperationIntentDigest),
		OperationAuthorPeerID: strings.TrimSpace(payload.OperationAuthorPeerID),
	}
	if strings.TrimSpace(fact.SubjectType) != taskSubjectInstance ||
		strings.TrimSpace(fact.SubjectID) != strings.TrimSpace(identity.ExpectedInvariant.InstanceID) ||
		payload.RecoveryVersion != instanceOperationRecoveryVersion ||
		!payload.PublishedOperation.Equal(identity.Operation) ||
		fact.OperationKey != identity.Operation.Key() ||
		fact.IntentDigest != identity.Operation.IntentDigest() ||
		fact.AuthorPeerID != identity.Operation.AuthorPeerID() ||
		receipt.OperationIntentDigest != identity.Operation.IntentDigest() ||
		receipt.OperationAuthorPeerID != identity.Operation.AuthorPeerID() {
		return instanceDeleteOperationReceipt{}, fmt.Errorf("%w: receipt/effect identity mismatch task_id=%s", tasks.ErrOperationFactConflict, fact.TaskID)
	}
	return receipt, nil
}

func decodeOperationFactPayload(payload []byte, destination any) error {
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return errors.New("operation fact payload contains trailing JSON value")
		}
		return fmt.Errorf("decode trailing operation fact payload: %w", err)
	}
	return nil
}

func validateInstanceDeleteOperationIdentity(
	identity instanceDeleteOperationIdentity,
	operationID string,
	instanceID string,
	localOnly bool,
) error {
	if identity.RecoveryVersion != instanceOperationRecoveryVersion {
		return fmt.Errorf("unsupported instance delete recovery version %d; preview key/digest-only state is not accepted", identity.RecoveryVersion)
	}
	if err := identity.Operation.Validate(); err != nil {
		return fmt.Errorf("instance delete operation: %w", err)
	}
	if identity.ExpectedInvariant.Kind != instanceDeleteInvariantAbsent ||
		strings.TrimSpace(identity.ExpectedInvariant.InstanceID) != strings.TrimSpace(instanceID) {
		return fmt.Errorf("instance delete operation has invalid expected invariant: %+v", identity.ExpectedInvariant)
	}
	expected := db.IntentDigestOf(
		db.OperationSchemaInstanceDelete,
		[]byte(strings.TrimSpace(operationID)),
		[]byte(strings.TrimSpace(instanceID)),
		[]byte(strconv.FormatBool(localOnly)),
		[]byte(identity.ExpectedInvariant.Kind),
		[]byte(strings.TrimSpace(identity.ExpectedInvariant.PeerID)),
	)
	if identity.Operation.Schema != db.OperationSchemaInstanceDelete || identity.Operation.IntentDigest() != expected {
		return fmt.Errorf("instance delete operation intent digest does not match its replicated invariant")
	}
	return nil
}

func (cm *Manager) runDeployInstanceTask(ctx context.Context, task *tasks.RunContext[deployInstanceTaskPayload]) (deployInstanceTaskResult, error) {
	payload := task.Payload()
	if payload.PendingInstanceID == "" {
		return deployInstanceTaskResult{}, fmt.Errorf("deployment task missing pending instance id")
	}
	pendingInstance, err := cm.getInstanceRecord(payload.PendingInstanceID)
	if err != nil {
		return deployInstanceTaskResult{}, tasks.MarkPermanent(fmt.Errorf("load deployment task authority: %w", err))
	}
	if err := cm.assertInstanceLifecycleExecutor(pendingInstance, instanceTaskOwner(task.Task())); err != nil {
		return deployInstanceTaskResult{}, tasks.MarkPermanent(err)
	}
	instance, err := cm.deployInstanceImperative(ctx, task.Update, payload.PendingInstanceID, payload.InstanceName, payload.CloudName, payload.CloudLocation, payload.Release, payload.MachineType)
	if err != nil {
		if errors.Is(err, ErrInstanceInitializationRecoveryRequired) {
			// Discovery/admission is irreversible without a coordinated drain.
			// Failing this attempt permanently prevents the task engine (or a
			// future MaxAttempts change) from replaying VM creation.
			return deployInstanceTaskResult{}, classifyDeploymentTaskError(err)
		}
		if persisted, lookupErr := db.SelectOne(cm.db, createInstanceQueryMapper(payload.PendingInstanceID)); lookupErr == nil && deploymentInstanceRequiresRecovery(persisted) {
			return deployInstanceTaskResult{}, classifyDeploymentTaskError(fmt.Errorf(
				"%w: instance=%s retained after deployment failure: %w",
				ErrInstanceInitializationRecoveryRequired,
				payload.PendingInstanceID,
				err,
			))
		}
		return deployInstanceTaskResult{}, err
	}
	return deployInstanceTaskResult{
		PendingInstanceID:  payload.PendingInstanceID,
		InstanceID:         instance.ID,
		ProviderResourceID: instance.ProviderResourceID,
		PublicIP:           instance.PublicIP,
		PublicKey:          instance.PublicKey,
	}, nil
}

func (cm *Manager) QueueDesiredInstanceReconciles(ctx context.Context) error {
	if cm == nil || cm.tasks == nil {
		return fmt.Errorf("task manager is not configured")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	instances, err := cm.GetInstancesContext(ctx, false)
	if err != nil {
		return err
	}
	var failures []string
	for _, instance := range instances {
		if IsDeletingInstance(instance) || IsUnmanagedInstance(instance) || strings.TrimSpace(instance.PublicKey) == "" {
			continue
		}
		ownerPeerID, ownerErr := instanceLifecycleOwner(instance)
		if ownerErr != nil || ownerPeerID != cm.localLifecycleExecutorPeerID() || cm.provisionerMutationDisabled {
			continue
		}
		desiredStatus := normalizeDesiredInstanceStatus(instance.DesiredStatus)
		if desiredStatus == "" {
			continue
		}
		sig := lifecycleDesiredSignature(instance, desiredStatus)
		if cm.lifecycleSignatureCurrent(instance.ID, sig) {
			continue
		}
		if _, err := cm.queueInstanceLifecycle(ctx, instance, instanceLifecycleOperationReconcile, desiredStatus, false, false, sig); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", instance.Name, err))
			continue
		}
		cm.setLifecycleSignature(instance.ID, sig)
	}
	if len(failures) > 0 {
		return fmt.Errorf("%s", strings.Join(failures, "; "))
	}
	return nil
}

func (cm *Manager) QueueStartInstance(ctx context.Context, id string) (tasks.Record, error) {
	return cm.queueSetInstanceDesiredStatus(ctx, id, ServerStateRunning)
}

func (cm *Manager) QueueStopInstance(ctx context.Context, id string) (tasks.Record, error) {
	return cm.queueSetInstanceDesiredStatus(ctx, id, ServerStateStopped)
}

func (cm *Manager) QueueDeleteInstance(ctx context.Context, id string) (tasks.Record, error) {
	return cm.queueDeleteInstance(ctx, id, false)
}

func (cm *Manager) QueueDeleteInstanceLocal(ctx context.Context, id string) (tasks.Record, error) {
	return cm.queueDeleteInstance(ctx, id, true)
}

func (cm *Manager) queueSetInstanceDesiredStatus(ctx context.Context, id string, desiredStatus string) (tasks.Record, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return tasks.Record{}, err
	}
	unlock, err := cm.acquireInstanceLifecycle(ctx, id)
	if err != nil {
		return tasks.Record{}, err
	}
	defer unlock()
	instance, err := cm.getInstanceRecordContext(ctx, id)
	if err != nil {
		return tasks.Record{}, fmt.Errorf("could not retrieve instance '%s': %w", id, err)
	}
	desiredStatus = normalizeDesiredInstanceStatus(desiredStatus)
	if desiredStatus == "" {
		return tasks.Record{}, fmt.Errorf("invalid desired instance status")
	}
	if IsDeletingInstance(instance) {
		return tasks.Record{}, fmt.Errorf(
			"%w: instance '%s' has replicated desired status %q",
			ErrInstanceLifecycleConflict,
			instance.Name,
			instance.DesiredStatus,
		)
	}
	if _, err := cm.lifecycleTaskOwner(instance); err != nil {
		return tasks.Record{}, err
	}
	// Any peer may write desired state; the lifecycle owner's reconcile task
	// converges the provider towards it.
	if cm.tasks != nil {
		deleteSubject := instanceLifecycleSubjectID(instance.ID, instanceLifecycleOperationDelete)
		if task, found, lookupErr := cm.tasks.LatestForSubjectContext(ctx, InstanceLifecycleTaskStream, taskSubjectInstance, deleteSubject); lookupErr != nil {
			return tasks.Record{}, fmt.Errorf("inspect delete ownership for instance '%s': %w", instance.Name, lookupErr)
		} else if found && isActiveLifecycleTask(task) {
			return tasks.Record{}, fmt.Errorf(
				"%w: instance '%s' is owned by active delete task %s",
				ErrInstanceLifecycleConflict,
				instance.Name,
				task.ID,
			)
		}
	}
	instance.DesiredStatus = desiredStatus
	im, _ := createInstanceLifecycleUpdateMapper(instance)
	if _, err := db.UpdateWithAvailabilityContext(ctx, cm.db, im); err != nil {
		return tasks.Record{}, fmt.Errorf("failed to save instance '%s': %w", id, err)
	}
	persisted, err := cm.getInstanceRecordContext(ctx, instance.ID)
	if err != nil || persisted.DesiredStatus != desiredStatus {
		return tasks.Record{}, fmt.Errorf("%w: instance '%s' desired status update was not accepted", ErrInstanceLifecycleConflict, instance.Name)
	}
	sig := lifecycleDesiredSignature(instance, desiredStatus)
	cm.clearLifecycleSignature(instance.ID)
	record, err := cm.queueInstanceLifecycle(ctx, instance, instanceLifecycleOperationReconcile, desiredStatus, false, true, sig)
	if err != nil {
		return tasks.Record{}, err
	}
	cm.setLifecycleSignature(instance.ID, sig)
	log.Infof("Queued desired status '%s' for instance '%s' as task '%s'", desiredStatus, instance.Name, record.ID)
	return record, nil
}

func (cm *Manager) queueDeleteInstance(ctx context.Context, id string, localOnly bool) (tasks.Record, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return tasks.Record{}, err
	}
	unlock, err := cm.acquireInstanceLifecycle(ctx, id)
	if err != nil {
		return tasks.Record{}, err
	}
	defer unlock()
	instance, err := cm.getInstanceRecordContext(ctx, id)
	if err != nil {
		return tasks.Record{}, fmt.Errorf("could not retrieve instance '%s': %w", id, err)
	}
	if _, err := cm.lifecycleTaskOwner(instance); err != nil {
		return tasks.Record{}, err
	}
	record, err := cm.queueInstanceLifecycle(ctx, instance, instanceLifecycleOperationDelete, ServerStateDeleting, localOnly, true, "")
	if err != nil {
		return tasks.Record{}, err
	}
	cm.clearLifecycleSignature(instance.ID)
	log.Infof("Queued delete for instance '%s' as task '%s'", instance.Name, record.ID)
	return record, nil
}

func (cm *Manager) queueInstanceLifecycle(ctx context.Context, instance InstanceInfo, operation string, desiredStatus string, localOnly bool, requestedByAPI bool, desiredSig string) (tasks.Record, error) {
	if cm == nil || cm.tasks == nil {
		return tasks.Record{}, fmt.Errorf("task manager is not configured")
	}
	operation = strings.TrimSpace(operation)
	if operation == "" {
		return tasks.Record{}, fmt.Errorf("instance lifecycle operation is empty")
	}
	ownerPeerID, err := cm.lifecycleTaskOwner(instance)
	if err != nil {
		return tasks.Record{}, err
	}
	title := fmt.Sprintf("Reconcile instance %s", instance.Name)
	message := "queued"
	maxAttempts := 1
	taskID := ""
	var deleteOperation *instanceDeleteOperationIdentity
	recoveryModel := ""
	if operation == instanceLifecycleOperationDelete {
		title = fmt.Sprintf("Delete instance %s", instance.Name)
		maxAttempts = instanceDeleteMaxAttempts
		var err error
		taskID, err = db.NewUUIDv7()
		if err != nil {
			return tasks.Record{}, err
		}
		identity, err := newInstanceDeleteOperationIdentity(cm.db, taskID, instance, localOnly, ownerPeerID)
		if err != nil {
			return tasks.Record{}, err
		}
		deleteOperation = &identity
		recoveryModel = instanceDeleteRecoveryModel
	}
	record, _, err := tasks.EnqueueUniqueContext(ctx, cm.tasks, tasks.EnqueueUniqueOptions[instanceLifecycleTaskPayload]{
		EnqueueOptions: tasks.EnqueueOptions[instanceLifecycleTaskPayload]{
			ID:          taskID,
			Stream:      InstanceLifecycleTaskStream,
			SubjectType: taskSubjectInstance,
			SubjectID:   instanceLifecycleSubjectID(instance.ID, operation),
			OwnerPeerID: ownerPeerID,
			Title:       title,
			Message:     message,
			Payload: instanceLifecycleTaskPayload{
				InstanceID:      instance.ID,
				InstanceName:    instance.Name,
				Operation:       operation,
				DesiredStatus:   desiredStatus,
				LocalOnly:       localOnly,
				DesiredSig:      desiredSig,
				RequestedByAPI:  requestedByAPI,
				RecoveryModel:   recoveryModel,
				DeleteOperation: deleteOperation,
			},
			MaxAttempts: maxAttempts,
		},
	})
	return record, err
}

func (cm *Manager) runInstanceLifecycleTask(ctx context.Context, task *tasks.RunContext[instanceLifecycleTaskPayload]) (instanceLifecycleTaskResult, error) {
	payload := task.Payload()
	instanceID := strings.TrimSpace(payload.InstanceID)
	if instanceID == "" {
		return instanceLifecycleTaskResult{}, fmt.Errorf("instance lifecycle task missing instance id")
	}
	operation := strings.TrimSpace(payload.Operation)
	switch operation {
	case instanceLifecycleOperationReconcile:
		instance, err := cm.getInstanceRecord(instanceID)
		if err != nil {
			return instanceLifecycleTaskResult{}, tasks.MarkPermanent(fmt.Errorf("load reconcile authority: %w", err))
		}
		if err := cm.assertInstanceLifecycleExecutor(instance, instanceTaskOwner(task.Task())); err != nil {
			return instanceLifecycleTaskResult{}, tasks.MarkPermanent(err)
		}
		if err := task.Update(10, "reconciling desired instance state", lifecycleTaskDetails(payload)); err != nil {
			return instanceLifecycleTaskResult{}, err
		}
		changed, instance, err := cm.reconcileDesiredInstance(ctx, task.Progress, instanceID)
		if err != nil {
			cm.clearLifecycleSignature(instanceID)
			return instanceLifecycleTaskResult{}, err
		}
		return instanceLifecycleTaskResult{
			InstanceID:    instance.ID,
			InstanceName:  instance.Name,
			Operation:     operation,
			DesiredStatus: instance.DesiredStatus,
			Changed:       changed,
		}, nil
	case instanceLifecycleOperationDelete:
		if err := validateInstanceDeleteTaskPayloadModel(payload, task.Task().ID); err != nil {
			return instanceLifecycleTaskResult{}, tasks.MarkPermanent(err)
		}
		identity := payload.DeleteOperation
		persistedInstance, persistedErr := cm.getInstanceRecord(instanceID)
		if persistedErr != nil && !errors.Is(persistedErr, stdsql.ErrNoRows) {
			return instanceLifecycleTaskResult{}, tasks.MarkPermanent(fmt.Errorf("load delete authority: %w", persistedErr))
		}
		authorityInstance := persistedInstance
		if persistedErr != nil {
			authorityInstance = InstanceInfo{ID: instanceID, LifecycleOwnerPeerID: identity.Operation.AuthorPeerID()}
		}
		if err := cm.assertInstanceLifecycleExecutor(authorityInstance, instanceTaskOwner(task.Task())); err != nil {
			return instanceLifecycleTaskResult{}, tasks.MarkPermanent(err)
		}
		if strings.TrimSpace(identity.Operation.AuthorPeerID()) != strings.TrimSpace(authorityInstance.LifecycleOwnerPeerID) {
			return instanceLifecycleTaskResult{}, tasks.MarkPermanent(fmt.Errorf(
				"%w: instance=%s persisted_owner=%s delete_author=%s",
				ErrInstanceLifecycleOwnerConflict,
				instanceID,
				authorityInstance.LifecycleOwnerPeerID,
				identity.Operation.AuthorPeerID(),
			))
		}
		if err := validateInstanceDeleteOperationIdentity(*identity, task.Task().ID, instanceID, payload.LocalOnly); err != nil {
			return instanceLifecycleTaskResult{}, err
		}
		if err := task.Update(5, "deleting instance", lifecycleTaskDetails(payload)); err != nil {
			return instanceLifecycleTaskResult{}, err
		}
		var completedDeleteReceipt *instanceDeleteOperationReceipt
		err := cm.deleteInstanceImperative(
			ctx,
			task.Update,
			instanceID,
			payload.LocalOnly,
			task.Task().ID,
			*identity,
			func(next instanceDeleteOperationReceipt, _ int, _ string) error {
				fact, err := newInstanceDeleteReceiptFact(next, *identity)
				if err != nil {
					return err
				}
				if err := task.RecordOperationFact(ctx, fact); err != nil {
					return err
				}
				stored, found, err := cm.readInstanceDeleteReceiptFact(
					context.WithoutCancel(ctx),
					task.Task().ID,
					*identity,
				)
				if err != nil {
					return tasks.MarkPermanent(err)
				}
				if !found || !instanceDeleteReceiptFactsMatch(next, stored) {
					return tasks.MarkPermanent(fmt.Errorf(
						"%w: stored instance delete receipt fact disagrees with publication task_id=%s",
						tasks.ErrOperationFactConflict,
						task.Task().ID,
					))
				}
				completedDeleteReceipt = cloneInstanceDeleteOperationReceipt(&next)
				return nil
			},
		)
		if err != nil {
			if errors.Is(err, ErrInstanceDeleteInvariantConflict) {
				return instanceLifecycleTaskResult{}, tasks.MarkPermanent(err)
			}
			if errors.Is(err, db.ErrOperationReceiptUnavailable) ||
				errors.Is(err, db.ErrPublishedWriteConfirmationUnresolved) {
				return instanceLifecycleTaskResult{}, tasks.MarkDeferred(err)
			}
			return instanceLifecycleTaskResult{}, err
		}
		return instanceLifecycleTaskResult{
			InstanceID:    instanceID,
			InstanceName:  payload.InstanceName,
			Operation:     operation,
			Deleted:       true,
			DeleteReceipt: cloneInstanceDeleteOperationReceipt(completedDeleteReceipt),
		}, nil
	default:
		return instanceLifecycleTaskResult{}, fmt.Errorf("unsupported instance lifecycle operation %q", operation)
	}
}

func instanceLifecycleSubjectID(instanceID string, operation string) string {
	return strings.TrimSpace(instanceID) + "/" + strings.TrimSpace(operation)
}

func isActiveLifecycleTask(record tasks.Record) bool {
	return record.Status == tasks.StatusPending || record.Status == tasks.StatusRunning
}

func lifecycleTaskDetails(payload instanceLifecycleTaskPayload) map[string]any {
	return map[string]any{
		"instance_id":      payload.InstanceID,
		"instance_name":    payload.InstanceName,
		"operation":        payload.Operation,
		"desired_status":   payload.DesiredStatus,
		"local_only":       payload.LocalOnly,
		"requested_by_api": payload.RequestedByAPI,
	}
}

func cloneInstanceDeleteOperationReceipt(receipt *instanceDeleteOperationReceipt) *instanceDeleteOperationReceipt {
	if receipt == nil {
		return nil
	}
	cloned := *receipt
	return &cloned
}

func (cm *Manager) QueueUploadLocalImage(ctx context.Context, imagePath string, imageName string, provisionerName string, location string, timeout time.Duration) (tasks.Record, error) {
	if cm == nil || cm.tasks == nil {
		return tasks.Record{}, fmt.Errorf("task manager is not configured")
	}
	if imagePath == "" {
		return tasks.Record{}, fmt.Errorf("image path is empty")
	}
	if imageName == "" {
		return tasks.Record{}, fmt.Errorf("image name is empty")
	}
	if provisionerName == "" {
		return tasks.Record{}, fmt.Errorf("provisioner name is empty")
	}
	return tasks.EnqueueContext(ctx, cm.tasks, tasks.EnqueueOptions[uploadLocalImageTaskPayload]{
		Stream:      ProvisionerImageUploadTaskStream,
		SubjectType: taskSubjectProvisionerImage,
		SubjectID:   uploadLocalImageSubjectID(provisionerName, location, imageName),
		Title:       fmt.Sprintf("Upload image %s", imageName),
		Message:     "queued",
		Payload: uploadLocalImageTaskPayload{
			ImagePath:       imagePath,
			ImageName:       imageName,
			ProvisionerName: provisionerName,
			Location:        location,
			TimeoutSeconds:  int64(timeout / time.Second),
		},
	})
}

func (cm *Manager) runUploadLocalImageTask(ctx context.Context, task *tasks.RunContext[uploadLocalImageTaskPayload]) (uploadLocalImageTaskResult, error) {
	payload := task.Payload()
	progress := func(progress int, message string, details any, durable bool) error {
		if durable {
			return task.Update(progress, message, details)
		}
		return task.Progress(progress, message, details)
	}
	imageID, err := cm.uploadLocalImageImperative(
		ctx,
		progress,
		payload.ImagePath,
		payload.ImageName,
		payload.ProvisionerName,
		payload.Location,
		time.Duration(payload.TimeoutSeconds)*time.Second,
	)
	if err != nil {
		return uploadLocalImageTaskResult{}, err
	}
	return uploadLocalImageTaskResult{
		ImageID:         imageID,
		ImageName:       payload.ImageName,
		ProvisionerName: payload.ProvisionerName,
		Location:        payload.Location,
	}, nil
}

func uploadLocalImageSubjectID(provisionerName string, location string, imageName string) string {
	if location == "" {
		return fmt.Sprintf("%s/%s", provisionerName, imageName)
	}
	return fmt.Sprintf("%s/%s/%s", provisionerName, location, imageName)
}

func (cm *Manager) updateDeploymentPlaceholder(ctx context.Context, instance InstanceInfo) error {
	im, cmm := createInstanceUpdateMapper(instance)
	if _, err := db.UpdateWithAvailabilityContext(ctx, cm.db, im, cmm); err != nil {
		return fmt.Errorf("failed to update pending instance '%s': %w", instance.Name, err)
	}
	return nil
}

// persistDiscoveredDeploymentIdentity crosses the irreversible deployment
// boundary in one published SQL transaction. The machine identity and PEER row
// must become visible together before AddPeer or Init can run; a crash cannot
// leave an admitted identity represented only by provider-side state.
func (cm *Manager) persistDiscoveredDeploymentIdentity(ctx context.Context, pendingID string, instance InstanceInfo) error {
	pendingID = strings.TrimSpace(pendingID)
	if pendingID == "" {
		return fmt.Errorf("pending instance id is empty")
	}
	if strings.TrimSpace(instance.PublicKey) == "" {
		return fmt.Errorf("discovered peer public key is empty")
	}
	if _, err := db.SelectOne(cm.db, createInstanceQueryMapper(pendingID)); err != nil {
		return fmt.Errorf("pending instance '%s' no longer exists: %w", pendingID, err)
	}
	instance.ID = pendingID
	im, cmm := createInstanceUpdateMapper(instance)
	if _, err := db.UpdateAndInsertWithAvailabilityContext(
		ctx,
		cm.db,
		[]db.UpdateMapper{im, cmm},
		[]db.InsertMapper{db.CreatePeerInsertMapper(instance.PublicKey)},
	); err != nil {
		return fmt.Errorf("persist discovered identity for pending instance '%s': %w", pendingID, err)
	}
	return nil
}

func (cm *Manager) completeDeploymentInstance(ctx context.Context, pendingID string, instance InstanceInfo) error {
	if _, err := db.SelectOne(cm.db, createInstanceQueryMapper(pendingID)); err != nil {
		return fmt.Errorf("pending instance '%s' no longer exists: %w", pendingID, err)
	}
	instance.ID = pendingID
	im, cmm := createInstanceFinalizeMapper(pendingID, instance)
	if _, err := db.UpdateWithAvailabilityContext(ctx, cm.db, im, cmm); err != nil {
		return err
	}
	return nil
}
