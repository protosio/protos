package osota

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/bokwoon95/sq"
	"github.com/protosio/protos/internal/db"
	"github.com/protosio/protos/internal/hostinit"
	"github.com/protosio/protos/internal/tasks"
	"github.com/protosio/protos/internal/util"
)

const (
	ReconcileTaskStream = "os.ota.reconcile"
	taskSubjectHostOS   = "host_os"

	defaultRebootGraceDelay = 2 * time.Second
)

var log = util.GetLogger("osota")

// ReconcilerOptions configures the declarative Swarmion OS OTA reconciler.
type ReconcilerOptions struct {
	LocalPeerID      string
	Arch             string
	DB               *db.DB
	Tasks            *tasks.Manager
	Store            *Store
	PeerSources      func() []RemoteSource
	QueryHostStatus  func(context.Context) (hostinit.HostOSStatus, error)
	LoadTrustedKeys  func() ([]ed25519.PublicKey, error)
	StageUpdate      func(context.Context, SystemUpdateOptions) (StageResult, error)
	RequestReboot    func(context.Context, string) error
	RebootGraceDelay time.Duration
}

// Reconciler watches this machine's desired_os_version in Swarmion DB, compares
// it against the running OS reported by PID 1 (protos-init), and stages verified
// Ed25519 + BLAKE3 FastCDC deltas over libp2p (with optional HTTPS fallback)
// through the durable tasks.Manager stream.
type Reconciler struct {
	localPeerID      string
	arch             string
	db               *db.DB
	tasks            *tasks.Manager
	store            *Store
	peerSources      func() []RemoteSource
	queryHostStatus  func(context.Context) (hostinit.HostOSStatus, error)
	loadTrustedKeys  func() ([]ed25519.PublicKey, error)
	stageUpdate      func(context.Context, SystemUpdateOptions) (StageResult, error)
	requestReboot    func(context.Context, string) error
	rebootGraceDelay time.Duration

	mu           sync.Mutex
	reconcileSig string
	rebootCancel context.CancelFunc
}

type reconcileOSTaskPayload struct {
	PeerID         string `json:"peer_id"`
	DesiredVersion string `json:"desired_version"`
	ReleaseURL     string `json:"release_url,omitempty"`
}

type reconcileOSTaskResult struct {
	PeerID           string  `json:"peer_id"`
	RunningVersion   string  `json:"running_version"`
	DesiredVersion   string  `json:"desired_version"`
	Staged           bool    `json:"staged"`
	TargetSlot       string  `json:"target_slot,omitempty"`
	StagedEntryName  string  `json:"staged_entry_name,omitempty"`
	VerityRootHash   string  `json:"verity_root_hash,omitempty"`
	SlotTotalBytes   uint64  `json:"slot_total_bytes,omitempty"`
	SlotReusedLocal  uint64  `json:"slot_reused_local,omitempty"`
	SlotFetchedBytes uint64  `json:"slot_fetched_bytes,omitempty"`
	SlotDeltaPercent float64 `json:"slot_delta_percent,omitempty"`
	WireBytesRx      uint64  `json:"wire_bytes_rx,omitempty"`
	RebootScheduled  bool    `json:"reboot_scheduled,omitempty"`
}

type localMachineOSIntent struct {
	MachineID        string
	Name             string
	DesiredOSVersion string
	OSReleaseURL     string
}

func NewReconciler(opts ReconcilerOptions) *Reconciler {
	arch := strings.TrimSpace(opts.Arch)
	if arch == "" {
		arch = runtime.GOARCH
	}
	queryStatus := opts.QueryHostStatus
	if queryStatus == nil {
		queryStatus = hostinit.QueryHostOSStatusIfManaged
	}
	loadKeys := opts.LoadTrustedKeys
	if loadKeys == nil {
		loadKeys = LoadDefaultTrustedKeys
	}
	stageFn := opts.StageUpdate
	if stageFn == nil {
		stageFn = StageSystemUpdate
	}
	rebootFn := opts.RequestReboot
	if rebootFn == nil {
		rebootFn = hostinit.RequestRebootIfManaged
	}
	grace := opts.RebootGraceDelay
	if grace == 0 {
		grace = defaultRebootGraceDelay
	}

	r := &Reconciler{
		localPeerID:      strings.TrimSpace(opts.LocalPeerID),
		arch:             arch,
		db:               opts.DB,
		tasks:            opts.Tasks,
		store:            opts.Store,
		peerSources:      opts.PeerSources,
		queryHostStatus:  queryStatus,
		loadTrustedKeys:  loadKeys,
		stageUpdate:      stageFn,
		requestReboot:    rebootFn,
		rebootGraceDelay: grace,
	}
	if r.tasks != nil {
		if err := tasks.RegisterIfAbsent(r.tasks, tasks.Stream[reconcileOSTaskPayload, reconcileOSTaskResult]{
			Name: ReconcileTaskStream,
			Run:  r.runReconcileTask,
		}); err != nil {
			log.Errorf("failed to register os.ota.reconcile task stream: %v", err)
		}
	}
	return r
}

// Stop cancels any pending post-staging reboot timer.
func (r *Reconciler) Stop() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	cancel := r.rebootCancel
	r.rebootCancel = nil
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

// Notify inspects the local machine's declarative desired_os_version in Swarmion
// DB and schedules a durable os.ota.reconcile task whenever this Protos OS host
// diverges from its desired OS version.
func (r *Reconciler) Notify() {
	if r == nil || r.db == nil || r.tasks == nil || !r.db.Initialized() || r.localPeerID == "" {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	intent, ok, err := r.localDesiredOSIntent(ctx)
	if err != nil {
		log.Debugf("failed to inspect desired OS version: %v", err)
		return
	}
	if !ok || intent.DesiredOSVersion == "" {
		return
	}

	hostStatus, err := r.queryHostStatus(ctx)
	if err != nil {
		log.Debugf("failed to query host OS status from protos-init: %v", err)
		return
	}
	if !hostStatus.Managed {
		return
	}
	if strings.EqualFold(strings.TrimSpace(hostStatus.OSVersion), intent.DesiredOSVersion) {
		r.mu.Lock()
		r.reconcileSig = intentSignature(intent, hostStatus)
		r.mu.Unlock()
		return
	}
	if !hostStatus.BootCommitted {
		log.Debugf("deferring OS update to %s until current slot %s boot is committed", intent.DesiredOSVersion, hostStatus.ActiveSlot)
		return
	}

	sig := intentSignature(intent, hostStatus)
	r.mu.Lock()
	if sig == r.reconcileSig {
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()

	_, inserted, err := tasks.EnqueueUniqueContext(ctx, r.tasks, tasks.EnqueueUniqueOptions[reconcileOSTaskPayload]{
		EnqueueOptions: tasks.EnqueueOptions[reconcileOSTaskPayload]{
			Stream:      ReconcileTaskStream,
			SubjectType: taskSubjectHostOS,
			SubjectID:   r.localPeerID,
			Title:       fmt.Sprintf("Update Protos OS to %s", intent.DesiredOSVersion),
			Message:     "queued",
			Payload: reconcileOSTaskPayload{
				PeerID:         r.localPeerID,
				DesiredVersion: intent.DesiredOSVersion,
				ReleaseURL:     intent.OSReleaseURL,
			},
			MaxAttempts: 1,
		},
	})
	if err != nil {
		log.Errorf("failed to queue OS OTA reconcile task for version %s: %v", intent.DesiredOSVersion, err)
		return
	}
	if inserted {
		r.mu.Lock()
		r.reconcileSig = sig
		r.mu.Unlock()
		log.Infof("queued declarative OS OTA update: current=%s (slot=%s) desired=%s",
			hostStatus.OSVersion, hostStatus.ActiveSlot, intent.DesiredOSVersion)
	}
}

func (r *Reconciler) clearSignature() {
	r.mu.Lock()
	r.reconcileSig = ""
	r.mu.Unlock()
}

func (r *Reconciler) runReconcileTask(ctx context.Context, task *tasks.RunContext[reconcileOSTaskPayload]) (reconcileOSTaskResult, error) {
	if err := task.Update(5, "checking host OS status", map[string]string{"peer_id": r.localPeerID}); err != nil {
		return reconcileOSTaskResult{}, err
	}
	intent, ok, err := r.localDesiredOSIntent(ctx)
	if err != nil {
		r.clearSignature()
		return reconcileOSTaskResult{}, fmt.Errorf("read desired OS version: %w", err)
	}
	if !ok || intent.DesiredOSVersion == "" {
		return reconcileOSTaskResult{PeerID: r.localPeerID, Staged: false}, nil
	}

	hostStatus, err := r.queryHostStatus(ctx)
	if err != nil {
		r.clearSignature()
		return reconcileOSTaskResult{}, fmt.Errorf("query host OS status: %w", err)
	}
	if !hostStatus.Managed {
		return reconcileOSTaskResult{PeerID: r.localPeerID, DesiredVersion: intent.DesiredOSVersion, Staged: false}, nil
	}
	if strings.EqualFold(strings.TrimSpace(hostStatus.OSVersion), intent.DesiredOSVersion) {
		return reconcileOSTaskResult{
			PeerID:         r.localPeerID,
			RunningVersion: hostStatus.OSVersion,
			DesiredVersion: intent.DesiredOSVersion,
			TargetSlot:     hostStatus.ActiveSlot,
			VerityRootHash: hostStatus.VerityRootHash,
			Staged:         false,
		}, nil
	}
	if !hostStatus.BootCommitted {
		r.clearSignature()
		return reconcileOSTaskResult{}, fmt.Errorf("current OS boot on slot %s is not committed yet", hostStatus.ActiveSlot)
	}

	trustedKeys, err := r.loadTrustedKeys()
	if err != nil || len(trustedKeys) == 0 {
		r.clearSignature()
		if err == nil {
			err = fmt.Errorf("no trusted OS release public keys configured")
		}
		return reconcileOSTaskResult{}, err
	}

	var peerSources []RemoteSource
	if r.peerSources != nil {
		peerSources = r.peerSources()
	}
	var primary RemoteSource
	var fallback RemoteSource
	if len(peerSources) > 0 {
		primary = NewMultiSource(peerSources, trustedKeys)
	}
	if url := strings.TrimSpace(intent.OSReleaseURL); url != "" {
		httpSrc := NewHTTPClient(url)
		if primary == nil {
			primary = httpSrc
		} else {
			fallback = httpSrc
		}
	}
	if primary == nil {
		r.clearSignature()
		return reconcileOSTaskResult{}, fmt.Errorf("no connected libp2p peers or fallback os_release_url available to fetch OS %s", intent.DesiredOSVersion)
	}

	if err := task.Update(20, fmt.Sprintf("fetching and staging OS %s delta into slot %s", intent.DesiredOSVersion, hostStatus.InactiveSlot), map[string]any{
		"running_version": hostStatus.OSVersion,
		"desired_version": intent.DesiredOSVersion,
		"inactive_slot":   hostStatus.InactiveSlot,
		"peer_sources":    len(peerSources),
	}); err != nil {
		return reconcileOSTaskResult{}, err
	}

	stageRes, err := r.stageUpdate(ctx, SystemUpdateOptions{
		Arch:           r.arch,
		TargetVersion:  intent.DesiredOSVersion,
		BootTries:      3,
		TrustedKeys:    trustedKeys,
		Source:         primary,
		FallbackSource: fallback,
		LocalStore:     r.store,
		Reboot:         false, // Reboot cleanly after durable task result is committed!
		Logf: func(format string, args ...any) {
			log.Infof(format, args...)
		},
	})
	if err != nil {
		r.clearSignature()
		return reconcileOSTaskResult{}, fmt.Errorf("stage OS update %s: %w", intent.DesiredOSVersion, err)
	}

	res := reconcileOSTaskResult{
		PeerID:           r.localPeerID,
		RunningVersion:   hostStatus.OSVersion,
		DesiredVersion:   stageRes.Version,
		Staged:           true,
		TargetSlot:       stageRes.TargetSlot,
		StagedEntryName:  stageRes.StagedEntryName,
		VerityRootHash:   stageRes.VerityRootHash,
		SlotTotalBytes:   stageRes.SlotTotalBytes,
		SlotReusedLocal:  stageRes.SlotReusedLocal,
		SlotFetchedBytes: stageRes.SlotFetchedBytes,
		SlotDeltaPercent: stageRes.SlotDeltaPercent,
		WireBytesRx:      stageRes.WireStats.WireBytesRx,
		RebootScheduled:  true,
	}
	if err := task.Update(95, fmt.Sprintf("staged OS %s into slot %s (%.2f%% delta); scheduling reboot",
		stageRes.Version, stageRes.TargetSlot, stageRes.SlotDeltaPercent), res); err != nil {
		return reconcileOSTaskResult{}, err
	}

	r.scheduleGracefulReboot(fmt.Sprintf("os_delta_update:%s", stageRes.Version))
	return res, nil
}

func (r *Reconciler) scheduleGracefulReboot(reason string) {
	if r.requestReboot == nil {
		return
	}
	r.mu.Lock()
	if r.rebootCancel != nil {
		r.rebootCancel()
	}
	rctx, cancel := context.WithCancel(context.Background())
	r.rebootCancel = cancel
	delay := r.rebootGraceDelay
	r.mu.Unlock()

	go func() {
		if delay > 0 {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			select {
			case <-rctx.Done():
				return
			case <-timer.C:
			}
		}
		if rctx.Err() != nil {
			return
		}
		log.Infof("triggering clean PID-1 reboot into newly staged OS slot (reason=%s)", reason)
		if err := r.requestReboot(rctx, reason); err != nil {
			log.Errorf("failed to request reboot after OS staging: %v", err)
			r.clearSignature()
		}
	}()
}

func (r *Reconciler) localDesiredOSIntent(ctx context.Context) (localMachineOSIntent, bool, error) {
	m := sq.New[db.MACHINE]("")
	cmm := sq.New[db.CLOUD_MACHINE_METADATA]("")
	query := sq.From(m).Join(cmm, cmm.ID.Eq(m.ID))

	type rowRecord struct {
		ID               string
		Name             string
		PublicKey        string
		DesiredOSVersion string
		OSReleaseURL     string
	}
	rows, err := db.SelectMultipleContext(ctx, r.db, func() (sq.SelectQuery, func(row *sq.Row) rowRecord) {
		return query, func(row *sq.Row) rowRecord {
			return rowRecord{
				ID:               row.StringField(m.ID),
				Name:             row.StringField(m.NAME),
				PublicKey:        row.StringField(cmm.PUBLIC_KEY),
				DesiredOSVersion: strings.TrimSpace(row.StringField(m.DESIRED_OS_VERSION)),
				OSReleaseURL:     strings.TrimSpace(row.StringField(m.OS_RELEASE_URL)),
			}
		}
	})
	if err != nil {
		return localMachineOSIntent{}, false, err
	}
	for _, row := range rows {
		peerID, pErr := db.PeerIDFromPublicKeyString(row.PublicKey)
		if pErr != nil || peerID != r.localPeerID {
			continue
		}
		return localMachineOSIntent{
			MachineID:        row.ID,
			Name:             row.Name,
			DesiredOSVersion: row.DesiredOSVersion,
			OSReleaseURL:     row.OSReleaseURL,
		}, true, nil
	}
	return localMachineOSIntent{}, false, nil
}

func intentSignature(intent localMachineOSIntent, status hostinit.HostOSStatus) string {
	return strings.Join([]string{
		intent.MachineID,
		intent.DesiredOSVersion,
		intent.OSReleaseURL,
		status.ActiveSlot,
		status.OSVersion,
	}, "\x00")
}
