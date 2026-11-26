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

// ReadRowsAsOf runs a read against one materialized checkpoint commit. The
// query keeps its legacy `AS OF ?` marker as the first bind parameter; the
// marker is removed and the read is pinned through Swarmion's QueryAt, as
// Swarmion SQL has no AS OF clause.
func (db *DB) ReadRowsAsOf(ctx context.Context, checkpointCommitID string, query string, args []any, consume func(*sql.Rows) error) error {
	checkpointCommitID = strings.TrimSpace(checkpointCommitID)
	if checkpointCommitID == "" {
		return fmt.Errorf("checkpoint commit ID is empty")
	}
	normalized := strings.ToLower(query)
	asOfIndex := strings.Index(normalized, " as of ?")
	if asOfIndex < 0 {
		return fmt.Errorf("as-of query must contain AS OF ?")
	}
	if firstBind := strings.Index(query, "?"); firstBind != asOfIndex+len(" as of ") {
		return fmt.Errorf("AS OF ? must be the first query bind parameter")
	}
	query = query[:asOfIndex] + query[asOfIndex+len(" as of ?"):]
	store, err := db.currentStore()
	if err != nil {
		return err
	}
	pinned, err := sqlread.OpenAt(store, swarmion.Checkpoint{Commit: checkpointCommitID})
	if err != nil {
		return fmt.Errorf("open checkpoint %s: %w", checkpointCommitID, err)
	}
	defer pinned.Close()
	if ctx == nil {
		ctx = context.Background()
	}
	return readRows(ctx, pinned, query, args, consume)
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
