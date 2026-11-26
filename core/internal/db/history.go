package db

import (
	"context"
	"errors"
	"strings"
	"time"
)

// Swarmion main keeps a linear folded write history rather than a Dolt
// branch DAG, and it exposes neither commit logs nor diffs (dolt_log,
// dolt_diff and AS OF are refused). Until Swarmion offers a read-only
// history/diff API, the DVC view shows the current head checkpoint as its
// only commit and diffs report ErrHistoryUnavailable.

const (
	CommitStateFinalized = "finalized"
	CommitStateTentative = "tentative"
)

// ErrHistoryUnavailable reports that commit history and diffs are disabled.
var ErrHistoryUnavailable = errors.New("database history is unavailable: Swarmion exposes no commit history or diff API yet")

type Commit struct {
	Hash            string
	Committer       string
	Email           string
	Date            time.Time
	Message         string
	SignerPublicKey string
	ParentHashes    []string
	Refs            []string
}

type CommitView struct {
	Commit
	States []string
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

// ExtractCommitSignerPublicKey reads a legacy signer line from a commit
// message. Head checkpoints carry none.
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

func (db *DB) headCommit() (Commit, error) {
	head, err := db.HeadCheckpoint(context.Background())
	if err != nil {
		return Commit{}, err
	}
	return Commit{
		Hash:    head.Commit,
		Message: "Swarmion head checkpoint (root " + head.Root + ")",
		Refs:    []string{"head"},
	}, nil
}

// GetLastCommit returns the head checkpoint; branch is ignored.
func (db *DB) GetLastCommit(string) (Commit, error) { return db.headCommit() }

// GetAllCommits returns the head checkpoint as the only commit.
func (db *DB) GetAllCommits() ([]Commit, error) {
	commit, err := db.headCommit()
	if err != nil {
		return nil, err
	}
	return []Commit{commit}, nil
}

// GetCombinedCommits returns the head checkpoint as the only commit.
func (db *DB) GetCombinedCommits(string, string) ([]CommitView, error) {
	commit, err := db.headCommit()
	if err != nil {
		return nil, err
	}
	return []CommitView{{Commit: commit, States: []string{CommitStateFinalized}}}, nil
}

// GetCommit returns the head checkpoint if ref names it.
func (db *DB) GetCommit(ref string) (Commit, error) {
	commit, err := db.headCommit()
	if err != nil {
		return Commit{}, err
	}
	if ref = strings.TrimSpace(ref); ref != "" && ref != commit.Hash && ref != "head" {
		return Commit{}, ErrHistoryUnavailable
	}
	return commit, nil
}

// GetCommitDiff is unavailable until Swarmion exposes history.
func (db *DB) GetCommitDiff(context.Context, string, string) (CommitDiff, error) {
	return CommitDiff{}, ErrHistoryUnavailable
}
