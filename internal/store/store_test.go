package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func openTest(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path, func() time.Time { return time.Unix(100, 0) }, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func create(t *testing.T, s *Store, id string) {
	t.Helper()
	_, err := s.Mutate(t.Context(), Request{id, id}, Result{ID: id}, "nrt", "small")
	check(t, err)
}

func claim(t *testing.T, s *Store) Job {
	t.Helper()
	j, err := s.Claim(t.Context())
	check(t, err)
	return j
}

func TestLifecycleAndRecovery(t *testing.T) {
	ctx := t.Context()
	file := filepath.Join(t.TempDir(), "manager.db")
	s := openTest(t, file)
	create(t, s, "a")
	j := claim(t, s)
	if err := s.Finish(ctx, j, Update{Status: "destroyed"}); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	check(t, s.Finish(ctx, j, Update{Status: "ready", PublicIP: "192.0.2.1", Progress: "Ready"}))
	expiry := int64(200)
	key := Request{"edit", "a:200"}
	_, err := s.Mutate(ctx, key, Result{"a", &expiry}, "", "")
	check(t, err)
	create(t, s, "b")
	check(t, s.Destroy(ctx, "a"))
	check(t, s.Destroy(ctx, "a"))
	j = claim(t, s)
	if j.Kind != "destroy" || j.ServerID != "a" {
		t.Fatal(j)
	}
	if _, err = s.Claim(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	check(t, s.Finish(ctx, j, Update{Status: "error", Progress: "Retry scheduled", Error: "Cleanup failed", RetryAt: 150}))
	check(t, s.Close())
	s = openTest(t, file)
	rows, err := s.List(ctx, "")
	check(t, err)
	a := rows[0]
	if len(rows) != 2 || a.ID != "a" || a.Region != "nrt" || a.Plan != "small" || a.PublicIP != "192.0.2.1" || a.CreatedAt != 100 || *a.ExpiresAt != 200 || a.Status != "error" || a.Progress != "Retry scheduled" || a.Error != "Cleanup failed" || !a.CleanupRisk || rows[1].ExpiresAt != nil {
		t.Fatal(rows)
	}
	for _, k := range []Request{{"a", "a"}, key} {
		r, ok, err := s.Replay(ctx, k)
		if err != nil || !ok || r.ID != "a" || (k == key && *r.ExpiresAt != expiry) {
			t.Fatal(r, ok, err)
		}
	}
	if _, err = s.Mutate(ctx, Request{"late", "late"}, Result{ID: "a"}, "", ""); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	j = claim(t, s)
	if j.ServerID != "b" {
		t.Fatal(j)
	}
	check(t, s.Finish(ctx, j, Update{Status: "error", Error: "Provisioning failed"}))
	check(t, s.Destroy(ctx, "b"))
	check(t, s.Destroy(ctx, "a"))
	j = claim(t, s)
	if j.Attempts != 2 || j.ServerID != "a" {
		t.Fatal(j)
	}
	check(t, s.Finish(ctx, j, Update{Status: "destroyed"}))
	if !errors.Is(s.Destroy(ctx, "a"), ErrConflict) || !errors.Is(s.Finish(ctx, j, Update{Status: "ready"}), ErrConflict) {
		t.Fatal("revived destroyed server")
	}
}

func TestRollbackAndConcurrentReplay(t *testing.T) {
	s := openTest(t, ":memory:")
	ctx := t.Context()
	_, err := s.db.Exec("CREATE TRIGGER reject BEFORE INSERT ON jobs BEGIN SELECT RAISE(ABORT,'fail'); END")
	check(t, err)
	key := Request{"key", "same"}
	if _, err = s.Mutate(ctx, key, Result{ID: "a"}, "nrt", "small"); err == nil {
		t.Fatal("expected failure")
	}
	rows, err := s.List(ctx, "")
	check(t, err)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
	_, err = s.db.Exec("DROP TRIGGER reject")
	check(t, err)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			_, err := s.Mutate(ctx, key, Result{ID: string(rune('a' + i))}, "nrt", "small")
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	rows, err = s.List(ctx, "")
	check(t, err)
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	j := claim(t, s)
	check(t, s.Destroy(ctx, j.ServerID))
	check(t, s.Finish(ctx, j, Update{Status: "ready"}))
	if claim(t, s).Kind != "destroy" {
		t.Fatal("lost cancellation")
	}
}

func TestAutomaticRetryClaim(t *testing.T) {
	ctx := t.Context()
	s := openTest(t, ":memory:")
	create(t, s, "a")
	check(t, s.Destroy(ctx, "a"))
	first := claim(t, s)
	check(t, s.Finish(ctx, first, Update{Status: "error", Error: "Cleanup failed", RetryAt: 120}))
	if _, err := s.Claim(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("retried early", err)
	}
	s.now = func() time.Time { return time.Unix(120, 0) }
	retry := claim(t, s)
	check(t, s.Destroy(ctx, "a"))
	rows, err := s.List(ctx, "a")
	check(t, err)
	if rows[0].Status != "destroying" || !rows[0].CleanupRisk || retry.Attempts != 2 {
		t.Fatal(rows, retry)
	}
	if err := s.Finish(ctx, first, Update{Status: "destroyed"}); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted stale result", err)
	}
	check(t, s.Finish(ctx, retry, Update{Status: "destroyed"}))
	if _, err := s.Claim(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("duplicate cleanup", err)
	}
}
