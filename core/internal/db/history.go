package db

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nustiueudinastea/swarmion"
)

const (
	CommitStateFinalized   = "finalized"
	CommitStateTentative   = "tentative"
	CommitStatePropagating = "propagating"
	CommitStateDraft       = "draft"
	CommitStateStable      = "stable"

	defaultHistoryLimit = 200
	maxDiffRows         = 500
)

// ErrHistoryUnavailable reports that commit history cannot be loaded.
var ErrHistoryUnavailable = errors.New("database history is unavailable")

type Commit struct {
	Hash            string
	RootHash        string
	Committer       string
	Email           string
	Date            time.Time
	Message         string
	SignerPublicKey string
	AuthorID        string
	WriteID         string
	Seq             uint64
	EpochSeq        uint64
	EpochID         string
	ParentHashes    []string
	Refs            []string
}

type CommitView struct {
	Commit
	States          []string
	ReplicatedPeers int
	Truncated       bool
}

type CommitDiffValue struct {
	Value string
	Null  bool
}

type CommitDiffField struct {
	Name      string
	Before    CommitDiffValue
	After     CommitDiffValue
	BeforeCUE string
	AfterCUE  string
	Changed   bool
}

type CommitDiffRow struct {
	ChangeType   string
	Key          string
	Fields       []CommitDiffField
	BeforeValues map[string]CommitDiffValue
	AfterValues  map[string]CommitDiffValue
	BeforeCUE    string
	AfterCUE     string
	CUE          string
}

type CommitDiffTable struct {
	Name      string
	Rows      []CommitDiffRow
	CUE       string
	SQL       string
	Truncated bool
}

type CommitDiffTaskContext struct {
	ID            string
	Stream        string
	SubjectType   string
	SubjectID     string
	OwnerPeerID   string
	Status        string
	Title         string
	Message       string
	Progress      int
	ChangeSources []string
	EventCount    int
	Summary       string
}

type CommitDiff struct {
	BaseHash     string
	TargetHash   string
	Tables       []CommitDiffTable
	RelatedTasks []CommitDiffTaskContext
	CUE          string
	SQL          string
	UnifiedDiff  string
	Truncated    bool
	Message      string
}

// ExtractCommitSignerPublicKey reads a signer line from a commit message if present.
func ExtractCommitSignerPublicKey(message string) string {
	for _, line := range strings.Split(message, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(key) != "swarmion.writer.public_key" {
			continue
		}
		return strings.TrimSpace(value)
	}
	return ""
}

func (db *DB) collectLogEntries(ctx context.Context, store *swarmion.DB, limit int) ([]swarmion.LogEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if limit <= 0 {
		limit = defaultHistoryLimit
	}
	var entries []swarmion.LogEntry
	cursor := ""
	for len(entries) < limit {
		pageSize := limit - len(entries)
		if pageSize > 128 {
			pageSize = 128
		}
		opts := []swarmion.LogOption{swarmion.WithLogLimit(pageSize)}
		if cursor != "" {
			opts = append(opts, swarmion.WithLogCursor(cursor))
		}
		page, err := store.Log(ctx, opts...)
		if err != nil {
			return nil, err
		}
		entries = append(entries, page.Entries...)
		if page.NextCursor == "" || len(page.Entries) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return entries, nil
}

func (db *DB) entryToCommitView(entry swarmion.LogEntry, idx int, obs swarmion.Observation) CommitView {
	isHead := idx == 0 || (entry.Commit != "" && entry.Commit == hashString(obs.Head.Commit))
	isGenesis := entry.WriteID == ""
	isCertifiedEpoch := entry.EpochSeq < obs.Epoch.EpochSeq || (isGenesis && entry.EpochSeq > 0)

	var refs []string
	if isHead {
		refs = append(refs, "head")
	}
	if isGenesis && entry.EpochSeq > 0 {
		refs = append(refs, fmt.Sprintf("epoch-%d-cut", entry.EpochSeq))
	} else if isGenesis {
		refs = append(refs, "genesis")
	}

	var parents []string
	if strings.TrimSpace(entry.ParentCommit) != "" {
		parents = []string{entry.ParentCommit}
	}
	if entry.Truncated && strings.TrimSpace(entry.TruncatedAnchorCommit) != "" && len(parents) == 0 {
		parents = []string{entry.TruncatedAnchorCommit}
	}

	var date time.Time
	if entry.HLCWallMs > 0 {
		date = time.UnixMilli(entry.HLCWallMs).UTC()
	}

	message := db.summarizeLogEntry(entry, isGenesis)
	var states []string
	if isCertifiedEpoch {
		states = append(states, CommitStateFinalized, CommitStateStable)
	} else if isGenesis && entry.EpochSeq == 0 {
		states = append(states, CommitStateFinalized, CommitStateStable)
	} else {
		states = append(states, CommitStateTentative)
		if obs.Sync.PendingWrites > 0 {
			states = append(states, CommitStatePropagating)
		}
	}

	committer := "system"
	if entry.Author != "" {
		committer = entry.Author
		if len(committer) > 12 {
			committer = committer[:12]
		}
	}

	return CommitView{
		Commit: Commit{
			Hash:            entry.Commit,
			RootHash:        entry.Root,
			Committer:       committer,
			Date:            date,
			Message:         message,
			SignerPublicKey: entry.Author,
			AuthorID:        entry.Author,
			WriteID:         entry.WriteID,
			Seq:             entry.Seq,
			EpochSeq:        entry.EpochSeq,
			EpochID:         entry.EpochID,
			ParentHashes:    parents,
			Refs:            refs,
		},
		States:          states,
		ReplicatedPeers: obs.Sync.MatchedPeers,
		Truncated:       entry.Truncated,
	}
}

func (db *DB) summarizeLogEntry(entry swarmion.LogEntry, isGenesis bool) string {
	if isGenesis {
		if entry.EpochSeq > 0 {
			return fmt.Sprintf("Certified checkpoint · Epoch %d cut", entry.EpochSeq)
		}
		return "Genesis · Cedar policy & Space schema initialized"
	}
	if tracked, ok := db.outcomes.lookup(entry.WriteID); ok {
		if len(tracked.tables) > 0 {
			return fmt.Sprintf("%s (%s)", tracked.label, strings.Join(tracked.tables, ", "))
		}
		if tracked.label != "" {
			return tracked.label
		}
	}
	shortWrite := entry.WriteID
	if len(shortWrite) > 10 {
		shortWrite = shortWrite[:10]
	}
	return fmt.Sprintf("Signed write #%d (%s)", entry.Seq, shortWrite)
}

// GetLastCommit returns the latest materialized commit from the Swarmion log.
func (db *DB) GetLastCommit(string) (Commit, error) {
	commits, err := db.GetCombinedCommits("main", "tentative")
	if err != nil {
		return Commit{}, err
	}
	if len(commits) == 0 {
		return Commit{}, ErrHistoryUnavailable
	}
	return commits[0].Commit, nil
}

// GetAllCommits returns all visible commits across the active and archived
// Swarmion epochs, newest first.
func (db *DB) GetAllCommits() ([]Commit, error) {
	views, err := db.GetCombinedCommits("main", "tentative")
	if err != nil {
		return nil, err
	}
	out := make([]Commit, 0, len(views))
	for _, view := range views {
		out = append(out, view.Commit)
	}
	return out, nil
}

// GetCombinedCommits returns the full live Swarmion commit DAG across active
// and archived epochs, annotated with finalized/tentative/draft states.
func (db *DB) GetCombinedCommits(string, string) ([]CommitView, error) {
	store, err := db.currentStore()
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	obs := store.Observe()
	entries, err := db.collectLogEntries(ctx, store, defaultHistoryLimit)
	if err != nil {
		return nil, fmt.Errorf("read swarmion commit log: %w", err)
	}
	views := make([]CommitView, 0, len(entries)+2)

	// Surface parked offline drafts above HEAD so users can see uncommitted local work.
	for _, draft := range store.Drafts().Parked() {
		views = append(views, CommitView{
			Commit: Commit{
				Hash:      fmt.Sprintf("draft-%d", draft.DraftID),
				Committer: "local draft",
				Message:   fmt.Sprintf("Offline draft #%d (%s)", draft.DraftID, draft.RequestID),
				EpochSeq:  obs.Epoch.EpochSeq,
				EpochID:   digestString(obs.Epoch.EpochID),
				Refs:      []string{"draft"},
			},
			States: []string{CommitStateDraft, CommitStateTentative},
		})
	}

	for i, entry := range entries {
		views = append(views, db.entryToCommitView(entry, i, obs))
	}
	if len(views) == 0 {
		head, err := store.Head(ctx)
		if err != nil {
			return nil, err
		}
		views = append(views, CommitView{
			Commit: Commit{
				Hash:     hashString(head.Commit),
				RootHash: hashString(head.Root),
				Message:  "Swarmion head checkpoint",
				Refs:     []string{"head"},
			},
			States: []string{CommitStateFinalized, CommitStateStable},
		})
	}
	return views, nil
}

// GetCommit returns a specific commit by hash, prefix, or "head".
func (db *DB) GetCommit(ref string) (Commit, error) {
	commits, err := db.GetAllCommits()
	if err != nil {
		return Commit{}, err
	}
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.EqualFold(ref, "head") {
		if len(commits) == 0 {
			return Commit{}, ErrHistoryUnavailable
		}
		return commits[0], nil
	}
	lower := strings.ToLower(ref)
	for _, commit := range commits {
		if strings.EqualFold(commit.Hash, ref) || strings.HasPrefix(strings.ToLower(commit.Hash), lower) {
			return commit, nil
		}
	}
	return Commit{}, ErrHistoryUnavailable
}

// GetCommitDiff computes the real Swarmion SQL/CUE/structured diff between
// baseHash and targetHash. When baseHash is empty, it diffs targetHash against
// its parent commit in the Swarmion history.
func (db *DB) GetCommitDiff(ctx context.Context, targetHash string, baseHash string) (CommitDiff, error) {
	store, err := db.currentStore()
	if err != nil {
		return CommitDiff{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	entries, err := db.collectLogEntries(ctx, store, defaultHistoryLimit)
	if err != nil {
		return CommitDiff{}, fmt.Errorf("load history for diff: %w", err)
	}
	entryByCommit := make(map[string]swarmion.LogEntry, len(entries))
	for _, entry := range entries {
		entryByCommit[strings.ToLower(entry.Commit)] = entry
	}

	targetCP, err := db.resolveCheckpoint(ctx, store, targetHash)
	if err != nil {
		return CommitDiff{}, err
	}
	targetHex := hashString(targetCP.Commit)
	if targetHex == "" {
		targetHex = hashString(targetCP.Root)
	}

	var baseCP swarmion.Checkpoint
	baseHash = strings.TrimSpace(baseHash)
	if baseHash != "" {
		baseCP, err = db.resolveCheckpoint(ctx, store, baseHash)
		if err != nil {
			return CommitDiff{}, err
		}
	} else if entry, ok := entryByCommit[strings.ToLower(targetHex)]; ok && entry.ParentCommit != "" {
		h, err := swarmion.ParseHash(entry.ParentCommit)
		if err != nil {
			return CommitDiff{}, err
		}
		baseCP = swarmion.Checkpoint{Commit: h}
	} else {
		// Genesis or parentless epoch cut commit: compare against itself cleanly.
		return CommitDiff{
			BaseHash:   "",
			TargetHash: targetHex,
			Message:    "Epoch genesis / certified cut anchor (no parent write in epoch)",
			CUE:        fmt.Sprintf("// Anchor commit %s\n", targetHex),
			SQL:        fmt.Sprintf("-- Anchor commit %s\n", targetHex),
		}, nil
	}

	baseHex := hashString(baseCP.Commit)
	if baseHex == "" {
		baseHex = hashString(baseCP.Root)
	}

	rawDiff, err := store.Diff(ctx, baseCP, targetCP)
	if err != nil {
		return CommitDiff{}, fmt.Errorf("compute swarmion diff %s..%s: %w", baseHex, targetHex, err)
	}

	return formatSwarmionDiff(baseHex, targetHex, rawDiff), nil
}

func formatSwarmionDiff(baseHex, targetHex string, raw swarmion.Diff) CommitDiff {
	byTable := map[string]*CommitDiffTable{}
	var tableNames []string
	truncated := false

	for idx, rowChange := range raw.Rows {
		if idx >= maxDiffRows {
			truncated = true
			break
		}
		tbl, ok := byTable[rowChange.Table]
		if !ok {
			tbl = &CommitDiffTable{Name: rowChange.Table}
			byTable[rowChange.Table] = tbl
			tableNames = append(tableNames, rowChange.Table)
		}
		tbl.Rows = append(tbl.Rows, buildDiffRow(rowChange))
	}
	sort.Strings(tableNames)

	result := CommitDiff{
		BaseHash:   baseHex,
		TargetHash: targetHex,
		Truncated:  truncated,
	}
	var allCUE, allSQL, allUnified strings.Builder
	totalRows := 0
	for _, name := range tableNames {
		tbl := byTable[name]
		totalRows += len(tbl.Rows)
		tbl.CUE, tbl.SQL = renderTableDiff(tbl)
		result.Tables = append(result.Tables, *tbl)
		if tbl.CUE != "" {
			allCUE.WriteString(tbl.CUE)
			allCUE.WriteString("\n")
		}
		if tbl.SQL != "" {
			allSQL.WriteString(tbl.SQL)
			allSQL.WriteString("\n")
		}
		allUnified.WriteString(renderUnifiedTableDiff(tbl))
	}
	result.CUE = strings.TrimSpace(allCUE.String())
	result.SQL = strings.TrimSpace(allSQL.String())
	result.UnifiedDiff = strings.TrimSpace(allUnified.String())

	if totalRows == 0 && len(raw.Tables) == 0 {
		result.Message = fmt.Sprintf("No row differences between %s and %s", shortRef(baseHex), shortRef(targetHex))
	} else {
		result.Message = fmt.Sprintf("%d table(s) · %d row change(s) (%s → %s)", len(result.Tables), totalRows, shortRef(baseHex), shortRef(targetHex))
	}
	return result
}

func buildDiffRow(rc swarmion.RowChange) CommitDiffRow {
	keyParts := make([]string, 0, len(rc.Key))
	for _, col := range rc.Key {
		keyParts = append(keyParts, fmt.Sprintf("%s=%s", col.Name, formatDiffCell(col.Value).Value))
	}
	beforeMap := make(map[string]CommitDiffValue, len(rc.Before))
	for _, col := range rc.Before {
		beforeMap[col.Name] = formatDiffCell(col.Value)
	}
	afterMap := make(map[string]CommitDiffValue, len(rc.After))
	for _, col := range rc.After {
		afterMap[col.Name] = formatDiffCell(col.Value)
	}
	changedSet := make(map[string]struct{}, len(rc.ChangedColumns))
	for _, name := range rc.ChangedColumns {
		changedSet[name] = struct{}{}
	}
	fieldOrder := make([]string, 0, len(beforeMap)+len(afterMap))
	seen := map[string]struct{}{}
	for _, col := range rc.After {
		if _, ok := seen[col.Name]; !ok {
			seen[col.Name] = struct{}{}
			fieldOrder = append(fieldOrder, col.Name)
		}
	}
	for _, col := range rc.Before {
		if _, ok := seen[col.Name]; !ok {
			seen[col.Name] = struct{}{}
			fieldOrder = append(fieldOrder, col.Name)
		}
	}

	fields := make([]CommitDiffField, 0, len(fieldOrder))
	for _, name := range fieldOrder {
		before, hasBefore := beforeMap[name]
		after, hasAfter := afterMap[name]
		_, listedChanged := changedSet[name]
		changed := listedChanged || hasBefore != hasAfter || before != after
		fields = append(fields, CommitDiffField{
			Name:      name,
			Before:    before,
			After:     after,
			BeforeCUE: cueLiteral(before),
			AfterCUE:  cueLiteral(after),
			Changed:   changed,
		})
	}
	row := CommitDiffRow{
		ChangeType:   normalizeChangeType(rc.Op),
		Key:          strings.Join(keyParts, ", "),
		Fields:       fields,
		BeforeValues: beforeMap,
		AfterValues:  afterMap,
	}
	row.BeforeCUE = renderRowCUE(beforeMap, fieldOrder)
	row.AfterCUE = renderRowCUE(afterMap, fieldOrder)
	row.CUE = renderRowDiffCUE(row)
	return row
}

func normalizeChangeType(op string) string {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case "insert", "added":
		return "added"
	case "delete", "removed":
		return "removed"
	default:
		return "modified"
	}
}

func formatDiffCell(val any) CommitDiffValue {
	if val == nil {
		return CommitDiffValue{Null: true, Value: "NULL"}
	}
	switch v := val.(type) {
	case []byte:
		return CommitDiffValue{Value: string(v)}
	case string:
		return CommitDiffValue{Value: v}
	case time.Time:
		return CommitDiffValue{Value: v.UTC().Format(time.RFC3339)}
	case map[string]any, []any:
		raw, err := json.Marshal(v)
		if err == nil {
			return CommitDiffValue{Value: string(raw)}
		}
		return CommitDiffValue{Value: fmt.Sprint(v)}
	default:
		return CommitDiffValue{Value: fmt.Sprint(v)}
	}
}

func cueLiteral(v CommitDiffValue) string {
	if v.Null {
		return "null"
	}
	raw, err := json.Marshal(v.Value)
	if err != nil {
		return fmt.Sprintf("%q", v.Value)
	}
	return string(raw)
}

func renderRowCUE(values map[string]CommitDiffValue, order []string) string {
	if len(values) == 0 {
		return "{}"
	}
	var b strings.Builder
	b.WriteString("{\n")
	for _, k := range order {
		if v, ok := values[k]; ok {
			fmt.Fprintf(&b, "\t%s: %s\n", k, cueLiteral(v))
		}
	}
	b.WriteString("}")
	return b.String()
}

func renderRowDiffCUE(row CommitDiffRow) string {
	var b strings.Builder
	fmt.Fprintf(&b, "// %s %s\n", row.ChangeType, row.Key)
	for _, f := range row.Fields {
		if !f.Changed && row.ChangeType == "modified" {
			continue
		}
		switch row.ChangeType {
		case "added":
			fmt.Fprintf(&b, "+ %s: %s\n", f.Name, f.AfterCUE)
		case "removed":
			fmt.Fprintf(&b, "- %s: %s\n", f.Name, f.BeforeCUE)
		default:
			fmt.Fprintf(&b, "- %s: %s\n+ %s: %s\n", f.Name, f.BeforeCUE, f.Name, f.AfterCUE)
		}
	}
	return strings.TrimSpace(b.String())
}

func renderTableDiff(tbl *CommitDiffTable) (string, string) {
	var cueBuf, sqlBuf strings.Builder
	fmt.Fprintf(&cueBuf, "table %q: {\n", tbl.Name)
	for _, row := range tbl.Rows {
		fmt.Fprintf(&cueBuf, "  // [%s] %s\n", row.ChangeType, row.Key)
		for _, line := range strings.Split(row.CUE, "\n") {
			if strings.HasPrefix(line, "//") {
				continue
			}
			fmt.Fprintf(&cueBuf, "  %s\n", line)
		}
		sqlBuf.WriteString(renderRowSQL(tbl.Name, row))
		sqlBuf.WriteString("\n")
	}
	cueBuf.WriteString("}\n")
	return strings.TrimSpace(cueBuf.String()), strings.TrimSpace(sqlBuf.String())
}

func renderUnifiedTableDiff(tbl *CommitDiffTable) string {
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", tbl.Name, tbl.Name)
	for _, row := range tbl.Rows {
		fmt.Fprintf(&b, "@@ %s (%s) @@\n", row.Key, row.ChangeType)
		for _, f := range row.Fields {
			if !f.Changed && row.ChangeType == "modified" {
				continue
			}
			switch row.ChangeType {
			case "added":
				fmt.Fprintf(&b, "+  %s = %s\n", f.Name, f.After.Value)
			case "removed":
				fmt.Fprintf(&b, "-  %s = %s\n", f.Name, f.Before.Value)
			default:
				fmt.Fprintf(&b, "-  %s = %s\n+  %s = %s\n", f.Name, f.Before.Value, f.Name, f.After.Value)
			}
		}
	}
	return b.String()
}

func renderRowSQL(table string, row CommitDiffRow) string {
	switch row.ChangeType {
	case "added":
		cols := make([]string, 0, len(row.Fields))
		vals := make([]string, 0, len(row.Fields))
		for _, f := range row.Fields {
			cols = append(cols, f.Name)
			vals = append(vals, sqlLiteral(f.After))
		}
		return fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s);", table, strings.Join(cols, ", "), strings.Join(vals, ", "))
	case "removed":
		return fmt.Sprintf("DELETE FROM %s WHERE %s;", table, sqlWhereFromKey(row.Key))
	default:
		sets := make([]string, 0, len(row.Fields))
		for _, f := range row.Fields {
			if f.Changed {
				sets = append(sets, fmt.Sprintf("%s = %s", f.Name, sqlLiteral(f.After)))
			}
		}
		if len(sets) == 0 {
			return fmt.Sprintf("-- UPDATE %s (%s) unchanged", table, row.Key)
		}
		return fmt.Sprintf("UPDATE %s SET %s WHERE %s;", table, strings.Join(sets, ", "), sqlWhereFromKey(row.Key))
	}
}

func sqlLiteral(v CommitDiffValue) string {
	if v.Null {
		return "NULL"
	}
	return "'" + strings.ReplaceAll(v.Value, "'", "''") + "'"
}

func sqlWhereFromKey(key string) string {
	parts := strings.Split(key, ", ")
	clauses := make([]string, 0, len(parts))
	for _, p := range parts {
		k, v, ok := strings.Cut(p, "=")
		if !ok {
			continue
		}
		clauses = append(clauses, fmt.Sprintf("%s = '%s'", strings.TrimSpace(k), strings.ReplaceAll(v, "'", "''")))
	}
	if len(clauses) == 0 {
		return "1 = 1"
	}
	return strings.Join(clauses, " AND ")
}

func shortRef(hash string) string {
	if len(hash) <= 10 {
		return hash
	}
	return hash[:10]
}
