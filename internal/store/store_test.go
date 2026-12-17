package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func openTest(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path, func() time.Time { return time.Unix(100, 0) }, Limits{})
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

func TestExpiryVersusEdit(t *testing.T) {
	ctx := t.Context()
	for _, permanent := range []bool{true, false} {
		for _, editFirst := range []bool{false, true} {
			s := openTest(t, ":memory:")
			end := int64(101)
			_, err := s.Mutate(ctx, Request{"a", "a"}, Result{"a", &end}, "nrt", "small")
			check(t, err)
			next := int64(200)
			edit := Result{ID: "a"}
			if !permanent {
				edit.ExpiresAt = &next
			}
			// The single SQLite connection serializes the two possible outcomes.
			if editFirst {
				_, err = s.Mutate(ctx, Request{"edit", "edit"}, edit, "", "")
				check(t, err)
			}
			s.now = func() time.Time { return time.Unix(end, 0) }
			check(t, s.Expire(ctx))
			if !editFirst {
				_, err = s.Mutate(ctx, Request{"edit", "edit"}, edit, "", "")
				if !errors.Is(err, ErrConflict) {
					t.Fatal("revived expired server", err)
				}
			}
			job := claim(t, s)
			if (job.Kind == "provision") != editFirst {
				t.Fatal(job)
			}
		}
	}
}
func TestDeadlineAtPublication(t *testing.T) {
	ctx := t.Context()
	s := openTest(t, ":memory:")
	end := int64(101)
	_, err := s.Mutate(ctx, Request{"a", "a"}, Result{"a", &end}, "nrt", "small")
	check(t, err)
	job := claim(t, s)
	check(t, s.Checkpoint(ctx, job, "Configuring"))
	s.now = func() time.Time { return time.Unix(101, 0) }
	if !errors.Is(s.Checkpoint(ctx, job, ""), ErrConflict) {
		t.Fatal("expired deployment accepted")
	}
	check(t, s.Finish(ctx, job, Update{Status: "ready"}))
	if j := claim(t, s); j.Kind != "destroy" {
		t.Fatal(j)
	}
}

func TestUpgradeOnlyCancelsLegacyQueue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manager.db")
	ctx := t.Context()
	s := openTest(t, path)
	create(t, s, "legacy")
	_, err := s.db.Exec("PRAGMA user_version=0")
	check(t, err)
	check(t, s.Close())
	s = openTest(t, path)
	check(t, s.Recover(ctx))
	rows, err := s.List(ctx, "legacy")
	check(t, err)
	if rows[0].Status != "destroyed" || rows[0].CleanupRisk {
		t.Fatal(rows)
	}
	if _, err = s.Claim(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("legacy work escaped migration")
	}
	if _, ok, err := s.Replay(ctx, Request{"legacy", "legacy"}); !ok || err != nil {
		t.Fatal("lost legacy idempotency record")
	}
	create(t, s, "fresh")
	check(t, s.Close())
	s = openTest(t, path)
	check(t, s.Recover(ctx))
	if j := claim(t, s); j.ServerID != "fresh" || j.Kind != "provision" {
		t.Fatal(j)
	}
}

func TestConcurrentDeadlineScanAndEdit(t *testing.T) {
	for i := range 12 {
		s := openTest(t, ":memory:")
		ctx := t.Context()
		end := int64(101)
		_, err := s.Mutate(ctx, Request{"a", "a"}, Result{"a", &end}, "nrt", "small")
		check(t, err)
		var clock atomic.Int64
		clock.Store(100)
		s.now = func() time.Time { return time.Unix(clock.Load(), 0) }
		next := int64(200)
		input := Result{ID: "a"}
		if i%2 == 0 {
			input.ExpiresAt = &next
		}
		var wg sync.WaitGroup
		var edit, scan error
		wg.Go(func() { _, edit = s.Mutate(ctx, Request{"patch", "patch"}, input, "", "") })
		wg.Go(func() { clock.Store(101); scan = s.Expire(ctx) })
		wg.Wait()
		check(t, scan)
		j := claim(t, s)
		if edit == nil && j.Kind != "provision" {
			t.Fatal("lost committed extension")
		}
		if edit != nil && (!errors.Is(edit, ErrConflict) || j.Kind != "destroy") {
			t.Fatal(edit, j)
		}
	}
}

// Servers awaiting or failing cleanup may still bill, so they count toward
// the limit until cleanup is confirmed. A refused request reserves no key.
func TestServerLimit(t *testing.T) {
	ctx := t.Context()
	s, err := Open(filepath.Join(t.TempDir(), "manager.db"), func() time.Time { return time.Unix(100, 0) }, Limits{MaxServers: 2})
	check(t, err)
	t.Cleanup(func() { s.Close() })
	create(t, s, "a")
	create(t, s, "b")
	if _, err = s.Mutate(ctx, Request{"c", "c"}, Result{ID: "c"}, "nrt", "small"); !errors.Is(err, ErrLimit) {
		t.Fatal("limit not enforced", err)
	}
	expiry := int64(500)
	_, err = s.Mutate(ctx, Request{"ttl", "ttl"}, Result{"a", &expiry}, "", "")
	check(t, err)
	check(t, s.Destroy(ctx, "a"))
	if _, err = s.Mutate(ctx, Request{"c", "c"}, Result{ID: "c"}, "nrt", "small"); !errors.Is(err, ErrLimit) {
		t.Fatal("server awaiting cleanup was not counted", err)
	}
	j := claim(t, s)
	if j.ServerID != "a" || j.Kind != "destroy" {
		t.Fatal("unexpected job", j)
	}
	check(t, s.Finish(ctx, j, Update{Status: "error", Error: CleanupFailure, RetryAt: 100}))
	if _, err = s.Mutate(ctx, Request{"c", "c"}, Result{ID: "c"}, "nrt", "small"); !errors.Is(err, ErrLimit) {
		t.Fatal("server with failed cleanup was not counted", err)
	}
	j = claim(t, s)
	check(t, s.Finish(ctx, j, Update{Status: "destroyed", Progress: "Cleanup confirmed"}))
	create(t, s, "c")
}
