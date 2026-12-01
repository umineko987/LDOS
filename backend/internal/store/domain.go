package store

import (
	"context"
	"database/sql"
)

// QueryRows reads through the query-only pool shared by the native repositories.
func (s *Store) QueryRows(ctx context.Context, query string, args ...any) ([]map[string]any, error) {
	return queryMaps(ctx, s.reader, query, args...)
}

func (s *Store) QueryRow(ctx context.Context, query string, args ...any) (map[string]any, error) {
	return queryMap(ctx, s.reader, query, args...)
}

// WriteTransaction serializes domain mutations with tasks, migrations and logs.
// Callers must query through tx inside fn to observe their uncommitted changes.
func (s *Store) WriteTransaction(ctx context.Context, fn func(*sql.Tx) error) error {
	return s.withWrite(ctx, fn)
}

type datasetLock struct {
	gate chan struct{}
	refs int
}

// WithDatasetDeletionLock serializes deletion with individual journaled caption
// writes for the same dataset. It does not hold a database transaction.
func (s *Store) WithDatasetDeletionLock(ctx context.Context, id string, fn func() error) error {
	s.datasetMu.Lock()
	lock := s.datasetLocks[id]
	if lock == nil {
		lock = &datasetLock{gate: make(chan struct{}, 1)}
		if s.datasetLocks == nil {
			s.datasetLocks = make(map[string]*datasetLock)
		}
		s.datasetLocks[id] = lock
	}
	lock.refs++
	s.datasetMu.Unlock()
	defer func() {
		s.datasetMu.Lock()
		lock.refs--
		if lock.refs == 0 {
			delete(s.datasetLocks, id)
		}
		s.datasetMu.Unlock()
	}()

	select {
	case lock.gate <- struct{}{}:
		defer func() { <-lock.gate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}

func QueryRowsTx(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]map[string]any, error) {
	return queryMaps(ctx, tx, query, args...)
}

func QueryRowTx(ctx context.Context, tx *sql.Tx, query string, args ...any) (map[string]any, error) {
	return queryMap(ctx, tx, query, args...)
}
