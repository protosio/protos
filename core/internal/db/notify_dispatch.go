package db

import (
	"context"
	"sort"
	"sync"

	"github.com/protosio/protos/internal/util"
	"github.com/rs/xid"
)

func (db *DB) RegisterTableChangeCallback(tableName string, notifier Notifier) {
	if db == nil || notifier == nil {
		return
	}
	if db.tableChangeCallbacks == nil {
		db.tableChangeCallbacks = util.NewMap[string, tableChangeCallback]()
	}
	guid := xid.New()
	db.tableChangeCallbacks.Set(guid.String(), tableChangeCallback{
		tableName: tableName,
		notifier:  notifier,
	})
}

func (db *DB) RegisterRuntimeChangeCallback(notifier Notifier) {
	if db == nil || notifier == nil {
		return
	}
	if db.runtimeCallbacks == nil {
		db.runtimeCallbacks = util.NewMap[string, Notifier]()
	}
	guid := xid.New()
	db.runtimeCallbacks.Set(guid.String(), notifier)
}

func (db *DB) WatchChanges(ctx context.Context) (<-chan ChangeEvent, func()) {
	ch := make(chan ChangeEvent, 1)
	if db == nil {
		close(ch)
		return ch, func() {}
	}
	notifier := &changeWatchNotifier{ch: ch}
	guid := xid.New().String()
	if db.tableChangeCallbacks == nil {
		db.tableChangeCallbacks = util.NewMap[string, tableChangeCallback]()
	}
	db.tableChangeCallbacks.Set(guid, tableChangeCallback{notifier: notifier})

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			db.tableChangeCallbacks.Delete(guid)
		})
	}
	if ctx != nil {
		go func() {
			<-ctx.Done()
			cancel()
		}()
	}
	return ch, cancel
}

type changeWatchNotifier struct {
	ch chan ChangeEvent
}

func (n *changeWatchNotifier) Notify() {
	n.NotifyChange(nil)
}

func (n *changeWatchNotifier) NotifyChange(tableNames []string) {
	event := ChangeEvent{TableNames: append([]string(nil), tableNames...)}
	select {
	case n.ch <- event:
	default:
	}
}

func (db *DB) triggerPublishedTableChangeCallbacks(tableNames ...string) {
	if len(tableNames) == 0 {
		db.triggerAllTableChangeCallbacks()
		return
	}
	db.triggerTableChangeCallbacks(tableNames...)
}

func (db *DB) triggerTableChangeCallbacks(tableNames ...string) {
	if db == nil {
		return
	}
	if len(tableNames) == 0 {
		db.triggerRuntimeChangeCallbacks()
		return
	}
	if db.deferTableChangeCallbacks(tableNames...) {
		return
	}
	db.dispatchTableChangeCallbacks(true, tableNames...)
}

func (db *DB) triggerAllTableChangeCallbacks() {
	if db == nil {
		return
	}
	if db.deferTableChangeCallbacks() {
		return
	}
	db.dispatchTableChangeCallbacks(true)
}

func (db *DB) triggerRuntimeChangeCallbacks() {
	if db == nil {
		return
	}
	db.dispatchRuntimeChangeCallbacks(true)
}

func (db *DB) dispatchRuntimeChangeCallbacks(async bool) {
	seen := map[uintptr]struct{}{}
	notify := func(notifier Notifier) {
		if id, ok := notifierIdentity(notifier); ok {
			if _, found := seen[id]; found {
				return
			}
			seen[id] = struct{}{}
		}
		if async {
			notifyChangeAsync(notifier, nil)
		} else {
			notifySafely(notifier, nil)
		}
	}

	if db.tableChangeCallbacks != nil {
		for _, callback := range db.tableChangeCallbacks.Snapshot() {
			if callback.tableName != "" {
				continue
			}
			notify(callback.notifier)
		}
	}
	if db.runtimeCallbacks != nil {
		for _, notifier := range db.runtimeCallbacks.Snapshot() {
			notify(notifier)
		}
	}
}

func (db *DB) dispatchTableChangeCallbacks(async bool, tableNames ...string) {
	if db.tableChangeCallbacks == nil {
		return
	}
	tableSet := make(map[string]struct{}, len(tableNames))
	for _, tableName := range tableNames {
		tableSet[tableName] = struct{}{}
	}

	seen := map[uintptr]struct{}{}
	for _, callback := range db.tableChangeCallbacks.Snapshot() {
		if len(tableSet) > 0 && callback.tableName != "" {
			if _, found := tableSet[callback.tableName]; !found {
				continue
			}
		}
		if id, ok := notifierIdentity(callback.notifier); ok {
			if _, found := seen[id]; found {
				continue
			}
			seen[id] = struct{}{}
		}
		if async {
			notifyChangeAsync(callback.notifier, tableNames)
		} else {
			notifySafely(callback.notifier, tableNames)
		}
	}
}

func (db *DB) DeferNotifications() func(async bool) {
	if db == nil {
		return func(bool) {}
	}
	db.notificationMu.Lock()
	db.notificationDepth++
	db.notificationMu.Unlock()

	var once sync.Once
	return func(async bool) {
		once.Do(func() {
			tableNames, flush := db.releaseDeferredNotifications()
			if flush {
				db.dispatchTableChangeCallbacks(async, tableNames...)
			}
		})
	}
}

func (db *DB) deferTableChangeCallbacks(tableNames ...string) bool {
	db.notificationMu.Lock()
	defer db.notificationMu.Unlock()
	if db.notificationDepth == 0 {
		return false
	}
	db.addPendingNotificationLocked(tableNames...)
	return true
}

func (db *DB) releaseDeferredNotifications() ([]string, bool) {
	db.notificationMu.Lock()
	defer db.notificationMu.Unlock()
	if db.notificationDepth > 0 {
		db.notificationDepth--
	}
	if db.notificationDepth > 0 {
		return nil, false
	}
	if db.pendingNotifyAll {
		db.pendingNotifyAll = false
		db.pendingNotifyTables = nil
		return nil, true
	}
	if len(db.pendingNotifyTables) == 0 {
		return nil, false
	}
	tableNames := make([]string, 0, len(db.pendingNotifyTables))
	for tableName := range db.pendingNotifyTables {
		tableNames = append(tableNames, tableName)
	}
	sort.Strings(tableNames)
	db.pendingNotifyTables = nil
	return tableNames, true
}

func (db *DB) addPendingNotificationLocked(tableNames ...string) {
	if len(tableNames) == 0 {
		db.pendingNotifyAll = true
		db.pendingNotifyTables = nil
		return
	}
	if db.pendingNotifyAll {
		return
	}
	if db.pendingNotifyTables == nil {
		db.pendingNotifyTables = map[string]struct{}{}
	}
	for _, tableName := range tableNames {
		if tableName != "" {
			db.pendingNotifyTables[tableName] = struct{}{}
		}
	}
}
