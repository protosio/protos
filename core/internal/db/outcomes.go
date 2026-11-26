package db

import (
	"context"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/nustiueudinastea/swarmion"
)

// lifecycleTables hold VM lifecycle and drain state. A flip of a write that
// touched them is logged loudly: reconcilers act on that state, so these
// are the flips whose real-world frequency matters.
var lifecycleTables = map[string]struct{}{
	"machines":                {},
	"cloud_machines_metadata": {},
	"task_operation_facts":    {},
}

const (
	outcomeBatchLimit   = 256
	maxTrackedOwnWrites = 4096
)

type trackedWrite struct {
	label  string
	token  string
	tables []string
}

// outcomeTracker counts Swarmion write outcomes for this peer's writes and
// remembers recent writes so a flip can be attributed to the tables it
// touched. OutcomeEvent carries no request token or table names, so writes
// made before this process started are reported by event ID alone.
type outcomeTracker struct {
	mu     sync.Mutex
	writes map[string]trackedWrite
	order  []string

	accepted          atomic.Uint64
	rejected          atomic.Uint64
	rewound           atomic.Uint64
	lifecycleRewound  atomic.Uint64
	lifecycleRejected atomic.Uint64
}

func (t *outcomeTracker) init() {
	t.writes = map[string]trackedWrite{}
}

func (t *outcomeTracker) track(eventID string, write trackedWrite) {
	if eventID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.writes[eventID]; ok {
		return
	}
	t.writes[eventID] = write
	t.order = append(t.order, eventID)
	if len(t.order) > maxTrackedOwnWrites {
		evict := t.order[0]
		t.order = t.order[1:]
		delete(t.writes, evict)
	}
}

func (t *outcomeTracker) lookup(eventID string) (trackedWrite, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	write, ok := t.writes[eventID]
	return write, ok
}

func touchesLifecycle(tables []string) bool {
	for _, table := range tables {
		if _, ok := lifecycleTables[table]; ok {
			return true
		}
	}
	return false
}

// drainOutcomes reads and acknowledges this peer's unacknowledged outcomes.
func (db *DB) drainOutcomes(ctx context.Context, store *swarmion.DB) {
	for ctx.Err() == nil {
		answer, err := store.Outcomes(ctx, outcomeBatchLimit)
		if err != nil {
			if ctx.Err() == nil {
				notifyLog.Debugf("read swarmion outcomes: %v", err)
			}
			return
		}
		if len(answer.Events) == 0 {
			return
		}
		for _, event := range answer.Events {
			db.recordOutcome(event)
		}
		store.AckOutcomes(answer.AckSeq)
		if len(answer.Events) < outcomeBatchLimit {
			return
		}
	}
}

func (db *DB) recordOutcome(event swarmion.OutcomeEvent) {
	t := &db.outcomes
	eventID := event.WriteID.String()
	write, known := t.lookup(eventID)
	lifecycle := known && touchesLifecycle(write.tables)
	if event.Accepted {
		t.accepted.Add(1)
	} else {
		t.rejected.Add(1)
		if lifecycle {
			t.lifecycleRejected.Add(1)
		}
	}
	if !event.Rewound && event.Accepted {
		return
	}
	verdict := "rejected"
	if event.Accepted {
		verdict = "re-accepted"
	}
	if event.Rewound {
		t.rewound.Add(1)
		if lifecycle {
			t.lifecycleRewound.Add(1)
		}
	}
	tables := "unknown (written before this process started)"
	label := ""
	if known {
		sorted := append([]string(nil), write.tables...)
		sort.Strings(sorted)
		tables = strings.Join(sorted, ",")
		label = write.label
	}
	switch {
	case event.Rewound && lifecycle:
		notifyLog.Warnf("swarmion placement flip on lifecycle tables: write %s (%s) %s after rewind; tables=%s reason=%s detail=%q",
			eventID, label, verdict, tables, event.Reason, event.Detail)
	case event.Rewound:
		notifyLog.Infof("swarmion placement flip: write %s (%s) %s after rewind; tables=%s reason=%s",
			eventID, label, verdict, tables, event.Reason)
	default:
		notifyLog.Infof("swarmion write %s (%s) rejected; tables=%s reason=%s detail=%q",
			eventID, label, tables, event.Reason, event.Detail)
	}
}

// EventReceiptMetrics counts outcomes of this peer's writes since the process
// started. RewoundOutcomes are placement flips: the measure of how often
// accepting non-final placement matters in practice.
type EventReceiptMetrics struct {
	ContentDissentObservations uint64
	AcceptedOutcomes           uint64
	RejectedOutcomes           uint64
	RewoundOutcomes            uint64
	LifecycleRewoundOutcomes   uint64
	LifecycleRejectedOutcomes  uint64
}

func (db *DB) EventReceiptMetrics() EventReceiptMetrics {
	if db == nil {
		return EventReceiptMetrics{}
	}
	t := &db.outcomes
	return EventReceiptMetrics{
		AcceptedOutcomes:          t.accepted.Load(),
		RejectedOutcomes:          t.rejected.Load(),
		RewoundOutcomes:           t.rewound.Load(),
		LifecycleRewoundOutcomes:  t.lifecycleRewound.Load(),
		LifecycleRejectedOutcomes: t.lifecycleRejected.Load(),
	}
}
