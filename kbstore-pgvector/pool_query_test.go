package main

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestOpenStoreSharesOnePoolForConcurrentCalls(t *testing.T) {
	const dsn = "postgres://fixture@127.0.0.1:1/fixture?pool_min_conns=0"
	t.Cleanup(func() {
		poolMu.Lock()
		defer poolMu.Unlock()
		if pool, ok := pools[dsn]; ok {
			pool.Close()
			delete(pools, dsn)
		}
	})

	type result struct {
		store *store
		err   error
	}
	const calls = 32
	start := make(chan struct{})
	results := make(chan result, calls)
	for range calls {
		go func() {
			<-start
			st, err := openStore(dsn, "fixture")
			results <- result{st, err}
		}()
	}
	close(start)

	first := <-results
	if first.err != nil {
		t.Fatal(first.err)
	}
	for range calls - 1 {
		next := <-results
		if next.err != nil {
			t.Fatal(next.err)
		}
		if next.store.pool != first.store.pool || next.store.ns != "fixture" {
			t.Fatal("concurrent call did not reuse the connection pool")
		}
	}
	other, err := openStore(dsn, "other_namespace")
	if err != nil || other.pool != first.store.pool || other.ns != "other_namespace" {
		t.Fatalf("the namespace must remain specific to each request: %v, %v", other, err)
	}
}

type fixtureRows struct {
	pgx.Rows
	remaining        int
	scanErr, readErr error
	closed           bool
}

func (r *fixtureRows) Next() bool {
	if r.remaining == 0 {
		return false
	}
	r.remaining--
	return true
}

func (r *fixtureRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	*dest[0].(*string) = "chunk"
	*dest[17].(*float64) = 0.75
	return nil
}

func (r *fixtureRows) Err() error { return r.readErr }
func (r *fixtureRows) Close()     { r.closed = true }

func TestScanHitsReturnsQueryAndRowErrors(t *testing.T) {
	interrupted := errors.New("fixture interruption")
	for _, tc := range []struct {
		name     string
		rows     *fixtureRows
		queryErr error
	}{
		{name: "query", queryErr: interrupted},
		{name: "scan", rows: &fixtureRows{remaining: 1, scanErr: interrupted}},
		{name: "iteration", rows: &fixtureRows{remaining: 1, readErr: interrupted}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			hits, err := scanHits(ctx, func(got context.Context, sql string, args ...any) (pgx.Rows, error) {
				if got != ctx || sql != "fixture query" || len(args) != 1 || args[0] != "kb" {
					t.Errorf("query context, SQL or arguments changed")
				}
				return tc.rows, tc.queryErr
			}, "fixture query", []any{"kb"})
			if !errors.Is(err, interrupted) || len(hits) > 0 {
				t.Errorf("expected the original error and no partial hits, got %v, %v", hits, err)
			}
			if tc.rows != nil && !tc.rows.closed {
				t.Error("rows were not closed")
			}
		})
	}
}

func TestScanHitsKeepsValidResults(t *testing.T) {
	rows := &fixtureRows{remaining: 1}
	hits, err := scanHits(t.Context(), func(context.Context, string, ...any) (pgx.Rows, error) {
		return rows, nil
	}, "fixture query", nil)
	if err != nil || len(hits) != 1 || hits[0].ID != "chunk" || hits[0].Score != 0.75 || !rows.closed {
		t.Fatalf("expected one completed hit and closed rows, got %v, %v", hits, err)
	}
}
