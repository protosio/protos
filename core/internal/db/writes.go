package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/bokwoon95/sq"
	"github.com/nustiueudinastea/swarmion"
)

const (
	OperationSchemaOrdinarySQLWrite   = "io.protos.sql.write/v1"
	OperationSchemaInstanceDelete     = "io.protos.instances.delete/v1"
	OperationSchemaPeerDrainAuthorize = "io.protos.instances.peer-drain-authorize/v1"

	clockOverflowRetries     = 64
	defaultReplicationWait   = 2 * time.Second
)

var (
	// ErrWriteRejected reports that the fold refused a write, for example as
	// a conflict or Cedar authorization denial.
	ErrWriteRejected = errors.New("swarmion write rejected")
	// ErrPublishedWriteNoChange reports a write that changed nothing.
	ErrPublishedWriteNoChange = errors.New("published write operation made no content change")
	// ErrOperationReceiptUnavailable reports an operation with no record yet.
	ErrOperationReceiptUnavailable = errors.New("published write operation receipt unavailable")
	// ErrPublishedWriteConfirmationUnresolved reports a durable write whose
	// placement was not known before the caller's deadline.
	ErrPublishedWriteConfirmationUnresolved = errors.New("published write confirmation unresolved")
)

// PublishedWriteReceipt is what Protos keeps about one admitted write.
// Committed means placed in the folded state; Draft means staged offline.
type PublishedWriteReceipt struct {
	Committed             bool   `json:"committed,omitempty"`
	Draft                 bool   `json:"draft,omitempty"`
	Status                string `json:"status,omitempty"`
	Token                 string `json:"token,omitempty"`
	EventID               string `json:"event_id"`
	DraftID               uint64 `json:"draft_id,omitempty"`
	PublishedRootHash     string `json:"published_root_hash"`
	AuthorPeerID          string `json:"author_peer_id,omitempty"`
	OperationIntentDigest string `json:"operation_intent_digest,omitempty"`
	CheckpointCommitID    string `json:"checkpoint_commit_id,omitempty"`
	CheckpointRootHash    string `json:"checkpoint_root_hash,omitempty"`
}

// HasExactEventIdentity reports whether the receipt names a signed write or
// a staged draft that can be looked up again.
func (r PublishedWriteReceipt) HasExactEventIdentity() bool {
	return strings.TrimSpace(r.EventID) != "" || r.DraftID != 0
}

type PublishedWriteConfirmationStage string

const (
	PublishedWriteConfirmationNoChange           PublishedWriteConfirmationStage = "no_change"
	PublishedWriteConfirmationLocalAccepted      PublishedWriteConfirmationStage = "local_accepted"
	PublishedWriteConfirmationLocalDraft         PublishedWriteConfirmationStage = "local_draft"
	PublishedWriteConfirmationOtherPeerAvailable PublishedWriteConfirmationStage = "other_peer_available"
)

// WriteAvailability reports Swarmion's protocol-receipt replication status
// observed for a write.
type WriteAvailability struct {
	Available              bool
	RequiredOtherPeers     int
	ConfirmedOtherPeers    int
	CandidateScope         string
	EligiblePeerIDs        []string
	NoCurrentEligiblePeers bool
	ReasonCode             string
}

type PublishedWriteConfirmation struct {
	Receipt             PublishedWriteReceipt
	Stage               PublishedWriteConfirmationStage
	Availability        WriteAvailability
	AvailabilityPending bool
	AvailabilityError   string
}

func (confirmation PublishedWriteConfirmation) OtherPeerAvailable() bool {
	return confirmation.Stage == PublishedWriteConfirmationOtherPeerAvailable && confirmation.Availability.Available
}

// PublishedWriteConfirmationUnresolvedError carries the receipt of a durable
// write whose placement was still pending when the caller stopped waiting.
// The write must not be replayed: it is admitted under its token.
type PublishedWriteConfirmationUnresolvedError struct {
	Confirmation PublishedWriteConfirmation
	Cause        error
}

func (e *PublishedWriteConfirmationUnresolvedError) Error() string {
	if e == nil {
		return ErrPublishedWriteConfirmationUnresolved.Error()
	}
	message := fmt.Sprintf("%s: event_id=%s", ErrPublishedWriteConfirmationUnresolved, e.Confirmation.Receipt.EventID)
	if e.Cause != nil {
		message += ": " + e.Cause.Error()
	}
	return message
}

func (e *PublishedWriteConfirmationUnresolvedError) Is(target error) bool {
	return target == ErrPublishedWriteConfirmationUnresolved
}

func PublishedWriteConfirmationFromError(err error) (PublishedWriteConfirmation, bool) {
	var unresolved *PublishedWriteConfirmationUnresolvedError
	if !errors.As(err, &unresolved) || unresolved == nil {
		return PublishedWriteConfirmation{}, false
	}
	return unresolved.Confirmation, true
}

// WriteRejectedError explains a rejected write.
type WriteRejectedError struct {
	Label   string
	Token   string
	EventID string
	Reason  string
	Detail  string
}

func (e *WriteRejectedError) Error() string {
	message := fmt.Sprintf("%s: %s (%s)", ErrWriteRejected, e.Label, e.Reason)
	if e.Detail != "" {
		message += ": " + e.Detail
	}
	return message
}

func (e *WriteRejectedError) Is(target error) bool { return target == ErrWriteRejected }

// PublishedWriteOperation names one logical write by a stable token, so a
// caller that crashes and retries reaches the same Swarmion request and gets
// the earlier receipt back instead of writing twice.
type PublishedWriteOperation struct {
	Schema       string `json:"schema"`
	OperationKey string `json:"key"`
	Digest       string `json:"intent_digest"`
	Author       string `json:"author_peer_id"`
}

func (operation PublishedWriteOperation) Validate() error {
	switch {
	case strings.TrimSpace(operation.Schema) == "":
		return fmt.Errorf("operation schema is empty")
	case strings.TrimSpace(operation.OperationKey) == "":
		return fmt.Errorf("operation key is empty")
	case strings.TrimSpace(operation.Digest) == "":
		return fmt.Errorf("operation intent digest is empty")
	}
	return nil
}

func (operation PublishedWriteOperation) Key() string          { return operation.OperationKey }
func (operation PublishedWriteOperation) IntentDigest() string { return operation.Digest }
func (operation PublishedWriteOperation) AuthorPeerID() string { return operation.Author }

func (operation PublishedWriteOperation) Equal(other PublishedWriteOperation) bool {
	return operation.Validate() == nil && operation == other
}

// Token is the Swarmion request ID of the operation.
func (operation PublishedWriteOperation) Token() string {
	return operation.Schema + "/" + operation.OperationKey
}

// IntentDigestOf hashes an operation schema and its length-framed parts.
func IntentDigestOf(schema string, parts ...[]byte) string {
	h := sha256.New()
	frame := func(b []byte) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		_, _ = h.Write(n[:])
		_, _ = h.Write(b)
	}
	frame([]byte(schema))
	for _, part := range parts {
		frame(part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// NewPublishedWriteOperation creates a fresh operation identity. Callers that
// must survive restarts persist it in their own workflow state first.
func (db *DB) NewPublishedWriteOperation(schema string, parts ...[]byte) (PublishedWriteOperation, error) {
	if db == nil {
		return PublishedWriteOperation{}, fmt.Errorf("db is nil")
	}
	key, err := NewUUIDv7()
	if err != nil {
		return PublishedWriteOperation{}, err
	}
	operation := PublishedWriteOperation{
		Schema:       schema,
		OperationKey: key,
		Digest:       IntentDigestOf(schema, parts...),
		Author:       db.signer.GetID(),
	}
	return operation, operation.Validate()
}

// OperationStatus is the current Swarmion status of an operation's request.
type OperationStatus struct {
	Kind    swarmion.StatusKind
	Receipt PublishedWriteReceipt
	Reason  string
	Detail  string
}

func (s OperationStatus) Accepted() bool {
	return s.Kind == swarmion.StatusPlaced || s.Kind == swarmion.StatusDraft
}
func (s OperationStatus) NoChange() bool { return s.Kind == swarmion.StatusNoChange }
func (s OperationStatus) Absent() bool {
	return s.Kind == swarmion.StatusNotAccepted || s.Kind == swarmion.StatusDropped
}
func (s OperationStatus) Rejected() bool { return s.Kind == swarmion.StatusRejected }
func (s OperationStatus) Pending() bool  { return s.Kind == swarmion.StatusPending }

// LookupPublishedWriteOperation reports the operation's status now.
func (db *DB) LookupPublishedWriteOperation(ctx context.Context, operation PublishedWriteOperation) (OperationStatus, error) {
	store, err := db.currentStore()
	if err != nil {
		return OperationStatus{}, err
	}
	status, err := store.Status(ctx, operation.Token())
	if err != nil {
		return OperationStatus{}, err
	}
	return operationStatus(status, operation), nil
}

// WaitPublishedWriteOperation waits until the operation is no longer pending.
func (db *DB) WaitPublishedWriteOperation(ctx context.Context, operation PublishedWriteOperation) (OperationStatus, error) {
	store, err := db.currentStore()
	if err != nil {
		return OperationStatus{}, err
	}
	status, err := waitSettled(ctx, store, operation.Token())
	if err != nil {
		return operationStatus(status, operation), err
	}
	return operationStatus(status, operation), nil
}

// WaitWriteReplicated blocks until at least minPeers distinct direct Swarmion
// neighbours return signed protocol receipts proving durable possession of the
// write identified by token.
func (db *DB) WaitWriteReplicated(ctx context.Context, token string, minPeers int) (swarmion.EventRef, error) {
	store, err := db.currentStore()
	if err != nil {
		return swarmion.EventRef{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return store.WaitReplicated(ctx, token, minPeers)
}

func operationStatus(status swarmion.LookupStatus, operation PublishedWriteOperation) OperationStatus {
	receipt := receiptFromStatus(status)
	receipt.AuthorPeerID = operation.Author
	receipt.OperationIntentDigest = operation.Digest
	return OperationStatus{Kind: status.Kind, Receipt: receipt, Reason: string(status.Reason), Detail: status.Detail}
}

func receiptFromStatus(status swarmion.LookupStatus) PublishedWriteReceipt {
	return PublishedWriteReceipt{
		Committed:          status.Kind == swarmion.StatusPlaced,
		Draft:              status.Kind == swarmion.StatusDraft,
		Status:             status.Kind.String(),
		Token:              status.Token,
		EventID:            eventIDString(status.EventID),
		DraftID:            status.DraftID,
		PublishedRootHash:  status.RootAfter,
		CheckpointCommitID: hashString(status.Checkpoint.Commit),
		CheckpointRootHash: hashString(status.Checkpoint.Root),
	}
}

// waitSettled waits on Changes until the request is no longer pending.
func waitSettled(ctx context.Context, store *swarmion.DB, token string) (swarmion.LookupStatus, error) {
	changes, stop := store.Changes()
	defer stop()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := store.Status(ctx, token)
		if err != nil {
			return status, err
		}
		if status.Kind != swarmion.StatusPending {
			return status, nil
		}
		select {
		case <-ctx.Done():
			return status, ctx.Err()
		case <-changes:
		case <-ticker.C:
		}
	}
}

type writeStatement struct {
	SQL  string
	Args []any
}

var writeTablePattern = regexp.MustCompile("(?i)^\\s*(?:INSERT\\s+(?:IGNORE\\s+)?INTO|REPLACE\\s+INTO|UPDATE|DELETE\\s+FROM)\\s+`?([A-Za-z0-9_]+)`?")

func statementTables(statements []writeStatement) []string {
	seen := map[string]struct{}{}
	var tables []string
	for _, statement := range statements {
		match := writeTablePattern.FindStringSubmatch(statement.SQL)
		if len(match) != 2 {
			continue
		}
		table := strings.ToLower(match[1])
		if _, ok := seen[table]; !ok {
			seen[table] = struct{}{}
			tables = append(tables, table)
		}
	}
	return tables
}

func prepareQuery(query sq.Query) (writeStatement, error) {
	statement, args, err := sq.ToSQL(sq.DialectMySQL, query, nil)
	if err != nil {
		return writeStatement{}, err
	}
	return writeStatement{SQL: statement, Args: args}, nil
}

// OperationWrites are the statements of one write, applied in the order
// deletes, updates, inserts, in a single Swarmion transaction.
type OperationWrites struct {
	Deletes []DeleteMapper
	Updates []UpdateMapper
	Inserts []InsertMapper
}

func (w OperationWrites) statements() ([]writeStatement, error) {
	var statements []writeStatement
	for _, mapper := range w.Deletes {
		statement, err := prepareQuery(mapper())
		if err != nil {
			return nil, fmt.Errorf("prepare delete: %w", err)
		}
		statements = append(statements, statement)
	}
	for _, mapper := range w.Updates {
		statement, err := prepareQuery(mapper())
		if err != nil {
			return nil, fmt.Errorf("prepare update: %w", err)
		}
		statements = append(statements, statement)
	}
	for _, mapper := range w.Inserts {
		statement, err := prepareQuery(mapper())
		if err != nil {
			return nil, fmt.Errorf("prepare insert: %w", err)
		}
		statements = append(statements, statement)
	}
	return statements, nil
}

// write runs statements as one Swarmion transaction under token and waits
// for its local placement. It returns the final status kind alongside the
// receipt; a rejection is returned as *WriteRejectedError.
func (db *DB) write(ctx context.Context, label, token string, statements []writeStatement) (PublishedWriteReceipt, swarmion.StatusKind, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultWriteTimeout)
		defer cancel()
	}
	store, err := db.currentStore()
	if err != nil {
		return PublishedWriteReceipt{}, "", err
	}
	if len(statements) == 0 {
		return PublishedWriteReceipt{}, swarmion.StatusNoChange, nil
	}
	tables := statementTables(statements)
	db.transactionMetrics.transactionsStarted.Add(1)

	run := func(tx *swarmion.Tx) error {
		for _, statement := range statements {
			if _, err := tx.Exec(ctx, statement.SQL, statement.Args...); err != nil {
				return fmt.Errorf("%s: %w", label, err)
			}
		}
		return nil
	}
	var receipt swarmion.Receipt
	droppedConflictedDraft := false
	for attempt := 0; ; attempt++ {
		db.transactionMetrics.commitsAttempted.Add(1)
		receipt, err = store.Transact(ctx, token, run)
		switch {
		case err == nil, errors.Is(err, swarmion.ErrAlreadyAdmitted):
			if errors.Is(err, swarmion.ErrAlreadyAdmitted) {
				db.transactionMetrics.operationTransactionsAlreadyAccepted.Add(1)
			}
			err = nil
		case errors.Is(err, swarmion.ErrClockOverflow) && attempt < clockOverflowRetries:
			select {
			case <-ctx.Done():
				return PublishedWriteReceipt{}, "", ctx.Err()
			case <-time.After(2 * time.Millisecond):
			}
			continue
		case errors.Is(err, swarmion.ErrDraftProjectionStopped) && !droppedConflictedDraft:
			droppedConflictedDraft = true
			dropped, dropErr := store.Drafts().DropConflicted(ctx)
			if dropErr != nil {
				return PublishedWriteReceipt{}, "", errors.Join(err, fmt.Errorf("drop conflicted drafts: %w", dropErr))
			}
			notifyLog.Warnf("dropped %d conflicted offline draft(s) before %s", len(dropped), label)
			continue
		default:
			db.transactionMetrics.operationTransactionsFailed.Add(1)
			return PublishedWriteReceipt{}, "", err
		}
		break
	}
	db.transactionMetrics.commitsSucceeded.Add(1)
	if !receipt.EventID.IsZero() {
		db.outcomes.track(receipt.EventID.String(), trackedWrite{label: label, token: token, tables: tables})
	}
	defer db.triggerTableChangeCallbacks(tables...)

	if receipt.Status == swarmion.StatusDraft {
		return PublishedWriteReceipt{Draft: true, Status: receipt.Status.String(), Token: token, DraftID: receipt.DraftID}, swarmion.StatusDraft, nil
	}
	status, err := waitSettled(ctx, store, token)
	result := receiptFromStatus(status)
	if result.EventID == "" {
		result.EventID = eventIDString(receipt.EventID)
	}
	if err != nil {
		return result, status.Kind, err
	}
	switch status.Kind {
	case swarmion.StatusPlaced, swarmion.StatusDraft:
		return result, status.Kind, nil
	case swarmion.StatusNoChange:
		db.transactionMetrics.noopCommitOutcomes.Add(1)
		return result, status.Kind, nil
	case swarmion.StatusRejected:
		db.transactionMetrics.typedConflicts.Add(1)
		return result, status.Kind, &WriteRejectedError{Label: label, Token: token, EventID: result.EventID, Reason: string(status.Reason), Detail: status.Detail}
	default:
		return result, status.Kind, fmt.Errorf("%s: unexpected swarmion status %s", label, status.Kind)
	}
}

func (db *DB) ordinaryToken() string {
	return fmt.Sprintf("%s/%s", OperationSchemaOrdinarySQLWrite, MustNewUUIDv7())
}

// confirm turns a write result into the confirmation API clients expect, using
// Swarmion's WaitReplicated protocol receipts whenever peers are responsive.
func (db *DB) confirm(ctx context.Context, label string, statements []writeStatement) (PublishedWriteConfirmation, error) {
	token := db.ordinaryToken()
	receipt, kind, err := db.write(ctx, label, token, statements)
	confirmation := PublishedWriteConfirmation{Receipt: receipt}
	if err != nil {
		if receipt.HasExactEventIdentity() && kind == swarmion.StatusPending {
			confirmation.AvailabilityPending = true
			return PublishedWriteConfirmation{}, &PublishedWriteConfirmationUnresolvedError{Confirmation: confirmation, Cause: err}
		}
		return PublishedWriteConfirmation{}, err
	}
	switch kind {
	case swarmion.StatusNoChange:
		confirmation.Stage = PublishedWriteConfirmationNoChange
	case swarmion.StatusDraft:
		confirmation.Stage = PublishedWriteConfirmationLocalDraft
	default:
		confirmation.Stage = PublishedWriteConfirmationLocalAccepted
	}

	peers := db.ParticipatingPeerIDs()
	confirmation.Availability = WriteAvailability{
		RequiredOtherPeers: 1,
		CandidateScope:     "current_logical_peers",
		EligiblePeerIDs:    peers,
	}
	if len(peers) == 0 {
		confirmation.AvailabilityPending = true
		confirmation.Availability.NoCurrentEligiblePeers = true
		confirmation.Availability.ReasonCode = "no_current_eligible_peers"
		return confirmation, nil
	}

	if kind == swarmion.StatusPlaced {
		if store, err := db.currentStore(); err == nil && store.Observe().Sync.ResponsivePeers > 0 {
			waitCtx, cancel := context.WithTimeout(ctx, defaultReplicationWait)
			_, repErr := store.WaitReplicated(waitCtx, token, 1)
			cancel()
			if repErr == nil {
				confirmation.Stage = PublishedWriteConfirmationOtherPeerAvailable
				confirmation.Availability.Available = true
				confirmation.Availability.ConfirmedOtherPeers = 1
				confirmation.AvailabilityPending = false
				return confirmation, nil
			}
			confirmation.AvailabilityError = repErr.Error()
			confirmation.Availability.ReasonCode = "insufficient_other_peer_receipts"
		}
	}
	confirmation.AvailabilityPending = true
	return confirmation, nil
}

func prepareMappers[M ~func() Q, Q sq.Query](kind string, mappers []M) ([]writeStatement, error) {
	statements := make([]writeStatement, 0, len(mappers))
	for _, mapper := range mappers {
		statement, err := prepareQuery(mapper())
		if err != nil {
			return nil, fmt.Errorf("prepare %s: %w", kind, err)
		}
		statements = append(statements, statement)
	}
	return statements, nil
}

func InsertWithAvailabilityContext(ctx context.Context, db *DB, mappers ...InsertMapper) (PublishedWriteConfirmation, error) {
	statements, err := prepareMappers("insert", mappers)
	if err != nil {
		return PublishedWriteConfirmation{}, err
	}
	return db.confirm(ctx, "insert", statements)
}

func UpdateWithAvailabilityContext(ctx context.Context, db *DB, mappers ...UpdateMapper) (PublishedWriteConfirmation, error) {
	statements, err := prepareMappers("update", mappers)
	if err != nil {
		return PublishedWriteConfirmation{}, err
	}
	return db.confirm(ctx, "update", statements)
}

func UpdateAndInsertWithAvailabilityContext(ctx context.Context, db *DB, updates []UpdateMapper, inserts []InsertMapper) (PublishedWriteConfirmation, error) {
	statements, err := OperationWrites{Updates: updates, Inserts: inserts}.statements()
	if err != nil {
		return PublishedWriteConfirmation{}, err
	}
	return db.confirm(ctx, "update and insert", statements)
}

func DeleteWithAvailabilityContext(ctx context.Context, db *DB, mappers ...DeleteMapper) (PublishedWriteConfirmation, error) {
	statements, err := prepareMappers("delete", mappers)
	if err != nil {
		return PublishedWriteConfirmation{}, err
	}
	return db.confirm(ctx, "delete", statements)
}

func InsertWithReceiptContext(ctx context.Context, db *DB, mappers ...InsertMapper) (PublishedWriteReceipt, error) {
	confirmation, err := InsertWithAvailabilityContext(ctx, db, mappers...)
	return confirmation.Receipt, err
}

func UpdateWithReceiptContext(ctx context.Context, db *DB, mappers ...UpdateMapper) (PublishedWriteReceipt, error) {
	confirmation, err := UpdateWithAvailabilityContext(ctx, db, mappers...)
	return confirmation.Receipt, err
}

func DeleteWithReceiptContext(ctx context.Context, db *DB, mappers ...DeleteMapper) (PublishedWriteReceipt, error) {
	confirmation, err := DeleteWithAvailabilityContext(ctx, db, mappers...)
	return confirmation.Receipt, err
}

// WriteOperationContext applies writes under the operation's stable token.
// Repeating it after a crash returns the earlier receipt instead of writing
// again. A write that changed nothing returns ErrPublishedWriteNoChange.
func (db *DB) WriteOperationContext(ctx context.Context, operation PublishedWriteOperation, writes OperationWrites) (PublishedWriteReceipt, error) {
	if err := operation.Validate(); err != nil {
		return PublishedWriteReceipt{}, err
	}
	statements, err := writes.statements()
	if err != nil {
		return PublishedWriteReceipt{}, err
	}
	receipt, kind, err := db.write(ctx, operation.Schema, operation.Token(), statements)
	receipt.AuthorPeerID = operation.Author
	receipt.OperationIntentDigest = operation.Digest
	if err != nil {
		return receipt, err
	}
	if kind == swarmion.StatusNoChange {
		return receipt, ErrPublishedWriteNoChange
	}
	return receipt, nil
}

// ExecContext runs one write statement as its own Swarmion transaction.
func (db *DB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	if db == nil {
		return nil, ErrNotInitialized
	}
	if _, _, err := db.write(ctx, "direct SQL", db.ordinaryToken(), []writeStatement{{SQL: query, Args: append([]any(nil), args...)}}); err != nil {
		return nil, err
	}
	return operationStatementResult{}, nil
}

type operationStatementResult struct{}

func (operationStatementResult) LastInsertId() (int64, error) { return 0, nil }
func (operationStatementResult) RowsAffected() (int64, error) { return 0, nil }

// PublishedWriteSettled reports whether a write's local status is no longer
// pending, so its outcome can be read back from the database.
func (db *DB) PublishedWriteSettled(ctx context.Context, receipt PublishedWriteReceipt) (bool, error) {
	store, err := db.currentStore()
	if err != nil {
		return false, err
	}
	token := strings.TrimSpace(receipt.Token)
	if token == "" {
		return false, fmt.Errorf("write receipt has no token")
	}
	status, err := store.Status(ctx, token)
	if err != nil {
		return false, err
	}
	return status.Kind != swarmion.StatusPending && status.Kind != swarmion.StatusNotAccepted, nil
}
