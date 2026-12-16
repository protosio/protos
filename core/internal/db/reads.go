package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/bokwoon95/sq"
	"github.com/nustiueudinastea/swarmion"
	"github.com/nustiueudinastea/swarmion/sqlread"
)

// GetSqlDB returns the read-only database/sql view of the live state: the
// folded root with this peer's drafts applied. Writes through it fail.
func (db *DB) GetSqlDB() *sql.DB {
	if db == nil {
		return nil
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	return db.sqldb
}

func (db *DB) readDB() (*sql.DB, error) {
	sqldb := db.GetSqlDB()
	if sqldb == nil {
		return nil, ErrNotInitialized
	}
	return sqldb, nil
}

// ReadRows runs a read query and hands the rows to consume.
func (db *DB) ReadRows(ctx context.Context, query string, args []any, consume func(*sql.Rows) error) error {
	if consume == nil {
		return fmt.Errorf("row consumer is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sqldb, err := db.readDB()
	if err != nil {
		return err
	}
	return readRows(ctx, sqldb, query, args, consume)
}

func readRows(ctx context.Context, sqldb *sql.DB, query string, args []any, consume func(*sql.Rows) error) error {
	rows, err := sqldb.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	if err := consume(rows); err != nil {
		return err
	}
	return rows.Err()
}

// ReadRowsAsOf runs a read against one materialized checkpoint commit or root.
// Supports both queries with an explicit `AS OF ?` first placeholder and plain
// SELECT queries pinned through Swarmion's sqlread.OpenAt.
func (db *DB) ReadRowsAsOf(ctx context.Context, checkpointCommitID string, query string, args []any, consume func(*sql.Rows) error) error {
	checkpointCommitID = strings.TrimSpace(checkpointCommitID)
	if checkpointCommitID == "" {
		return fmt.Errorf("checkpoint commit ID is empty")
	}
	normalized := strings.ToLower(query)
	if asOfIndex := strings.Index(normalized, " as of ?"); asOfIndex >= 0 {
		if firstBind := strings.Index(query, "?"); firstBind != asOfIndex+len(" as of ") {
			return fmt.Errorf("AS OF ? must be the first query bind parameter")
		}
		query = query[:asOfIndex] + query[asOfIndex+len(" as of ?"):]
	}
	store, err := db.currentStore()
	if err != nil {
		return err
	}
	cp, err := db.resolveCheckpoint(ctx, store, checkpointCommitID)
	if err != nil {
		return err
	}
	pinned, err := sqlread.OpenAt(store, cp)
	if err != nil {
		return fmt.Errorf("open checkpoint %s: %w", checkpointCommitID, err)
	}
	defer pinned.Close()
	if ctx == nil {
		ctx = context.Background()
	}
	return readRows(ctx, pinned, query, args, consume)
}

// resolveCheckpoint accepts a full commit hash, root hash, hash prefix from
// the branch log, or "head".
func (db *DB) resolveCheckpoint(ctx context.Context, store *swarmion.DB, ref string) (swarmion.Checkpoint, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.EqualFold(ref, "head") {
		return store.Head(ctx)
	}
	if strings.HasPrefix(ref, "commit/") {
		ref = strings.TrimPrefix(ref, "commit/")
	} else if strings.HasPrefix(ref, "root/") {
		h, err := swarmion.ParseHash(strings.TrimPrefix(ref, "root/"))
		if err != nil {
			return swarmion.Checkpoint{}, fmt.Errorf("parse root hash %q: %w", ref, err)
		}
		return swarmion.Checkpoint{Root: h}, nil
	}
	if h, err := swarmion.ParseHash(ref); err == nil {
		return swarmion.Checkpoint{Commit: h}, nil
	}
	// Try matching a short hash prefix from the commit log.
	entries, err := db.collectLogEntries(ctx, store, defaultHistoryLimit)
	if err == nil {
		lower := strings.ToLower(ref)
		for _, entry := range entries {
			if strings.HasPrefix(strings.ToLower(entry.Commit), lower) {
				h, err := swarmion.ParseHash(entry.Commit)
				if err == nil {
					return swarmion.Checkpoint{Commit: h}, nil
				}
			}
			if strings.HasPrefix(strings.ToLower(entry.Root), lower) {
				h, err := swarmion.ParseHash(entry.Root)
				if err == nil {
					return swarmion.Checkpoint{Root: h}, nil
				}
			}
		}
	}
	return swarmion.Checkpoint{}, fmt.Errorf("unknown checkpoint reference %q", ref)
}

// HeadCheckpoint returns the durable materialized checkpoint.
func (db *DB) HeadCheckpoint(ctx context.Context) (swarmion.Checkpoint, error) {
	store, err := db.currentStore()
	if err != nil {
		return swarmion.Checkpoint{}, err
	}
	return store.Head(ctx)
}

func SelectOne[T any](db *DB, mc QueryMapper[T]) (T, error) {
	return SelectOneContext(context.Background(), db, mc)
}

func SelectOneContext[T any](ctx context.Context, db *DB, mc QueryMapper[T]) (T, error) {
	var zero T
	if db == nil {
		return zero, fmt.Errorf("db is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sqldb, err := db.readDB()
	if err != nil {
		return zero, err
	}
	query, mapper := mc()
	res, err := sq.FetchOneContext(ctx, sqldb, query.SetDialect(sq.DialectMySQL), mapper)
	if err != nil {
		return zero, fmt.Errorf("failed to select one: %w", err)
	}
	return res, nil
}

func SelectMultiple[T any](db *DB, mc QueryMapper[T]) ([]T, error) {
	return SelectMultipleContext(context.Background(), db, mc)
}

func SelectMultipleContext[T any](ctx context.Context, db *DB, mc QueryMapper[T]) ([]T, error) {
	if db == nil {
		return nil, fmt.Errorf("db is nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	sqldb, err := db.readDB()
	if err != nil {
		return nil, err
	}
	query, mapper := mc()
	res, err := sq.FetchAllContext(ctx, sqldb, query.SetDialect(sq.DialectMySQL), mapper)
	if err != nil {
		return nil, fmt.Errorf("failed to select multiple: %w", err)
	}
	return res, nil
}
