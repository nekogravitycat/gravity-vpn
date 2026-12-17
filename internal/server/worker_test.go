package server

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nekogravitycat/gravity-vpn/internal/store"
)

type fakeInfra struct {
	calls   []string
	apply   func(context.Context, string, func(string) error) error
	destroy func(context.Context, string) error
}

func (f *fakeInfra) Deploy(ctx context.Context, id, region, plan string, check func(string) error) (string, error) {
	f.calls = append(f.calls, "create "+id)
	if f.apply != nil {
		return "192.0.2.1", f.apply(ctx, id, check)
	}
	return "192.0.2.1", check("Saving profile")
}
func (f *fakeInfra) Destroy(ctx context.Context, id string) error {
	f.calls = append(f.calls, "destroy "+id)
	if f.destroy != nil {
		return f.destroy(ctx, id)
	}
	return nil
}

type queue struct {
	Worker
	now  int64
	path string
	ops  *fakeInfra
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func (q *queue) restart(t *testing.T) {
	t.Helper()
	if q.Store != nil {
		must(t, q.Store.Close())
	}
	db, err := store.Open(q.path, func() time.Time { return time.Unix(q.now, 0) }, store.Limits{})
	must(t, err)
	q.Store = db
	must(t, db.Recover(t.Context()))
}
func setupQueue(t *testing.T) *queue {
	q := &queue{now: 100, path: filepath.Join(t.TempDir(), "manager.db"), ops: &fakeInfra{}}
	q.Infra = q.ops
	q.restart(t)
	t.Cleanup(func() { q.Store.Close() })
	return q
}
func (q *queue) add(t *testing.T, id string, end int64) {
	t.Helper()
	r := store.Result{ID: id}
	if end != 0 {
		r.ExpiresAt = &end
	}
	_, err := q.Store.Mutate(t.Context(), store.Request{Key: id, Fingerprint: id}, r, "nrt", "small")
	must(t, err)
}
func (q *queue) get(t *testing.T, id string) store.Server {
	t.Helper()
	rows, err := q.Store.List(t.Context(), id)
	must(t, err)
	return rows[0]
}
func (q *queue) step(t *testing.T) {
	t.Helper()
	must(t, q.Step(t.Context()))
}

func TestSerialWorkerAndCancellation(t *testing.T) {
	for _, action := range []string{"cancel", "expire", "failed", "success"} {
		t.Run(action, func(t *testing.T) {
			q := setupQueue(t)
			q.add(t, "a", 120)
			q.add(t, "b", 0)
			ctx := t.Context()
			q.ops.apply = func(deploy context.Context, id string, check func(string) error) error {
				if deadline, ok := deploy.Deadline(); !ok || time.Until(deadline) > 15*time.Minute {
					t.Fatal("unbounded deployment")
				}
				must(t, check("Applying"))
				if q.get(t, id).Progress != "Applying" {
					t.Fatal("progress not visible")
				}
				if err := q.Step(ctx); !errors.Is(err, sql.ErrNoRows) {
					t.Fatal("concurrent claim", err)
				}
				switch action {
				case "cancel":
					must(t, q.Store.Destroy(ctx, id))
				case "expire":
					q.now = 120
					return check("Checking resource ownership")
				case "failed":
					return errors.New("secret provider data")
				default:
					return nil
				}
				if err := check("Saving profile"); !errors.Is(err, store.ErrConflict) {
					t.Fatal("late checkpoint", err)
				}
				return nil // Even a provider reporting success cannot publish ready.
			}
			q.step(t)
			q.ops.apply = nil
			want := []string{"create a"}
			if action != "success" {
				if q.get(t, "a").Status != "destroying" {
					t.Fatal("cleanup not scheduled")
				}
				q.step(t)
				want = append(want, "destroy a")
				final := q.get(t, "a")
				if final.Status != "destroyed" || final.CleanupRisk || (action == "failed" && final.Error != "Deployment failed") ||
					(action == "expire" && final.Error != "Expired during deployment") {
					t.Fatal(final)
				}
			} else if q.get(t, "a").Status != "ready" {
				t.Fatal("not ready")
			}
			q.step(t)
			if !slices.Equal(q.ops.calls, append(want, "create b")) || q.get(t, "b").PublicIP != "192.0.2.1" {
				t.Fatal(q.ops.calls)
			}
		})
	}
}

func TestInterruptedWorkAndBackoff(t *testing.T) {
	for _, phase := range []string{"Applying", "Configuring SSH", "Destroying"} {
		t.Run(phase, func(t *testing.T) {
			q := setupQueue(t)
			ctx := t.Context()
			q.add(t, "a", 110)
			if phase == "Destroying" {
				q.step(t)
				must(t, q.Store.Destroy(ctx, "a"))
			}
			running, err := q.Store.Claim(ctx)
			must(t, err)
			if running.Kind == "provision" {
				must(t, q.Store.Checkpoint(ctx, running, phase))
			}
			q.add(t, "new", 0)
			q.now = 110
			q.restart(t)
			q.ops.calls = nil
			q.ops.destroy = func(ctx context.Context, id string) error {
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 5*time.Minute {
					t.Fatal("unbounded cleanup")
				}
				return errors.New("provider unavailable")
			}
			q.step(t)
			if !slices.Equal(q.ops.calls, []string{"destroy a"}) {
				t.Fatal(q.ops.calls)
			}
			a := q.get(t, "a")
			if !a.CleanupFailed || !a.Overdue || !a.CleanupRisk || a.RetryAt == nil {
				t.Fatal(a)
			}
			q.restart(t)
			q.step(t)
			if q.get(t, "new").Status != "ready" {
				t.Fatal("blocked by backoff")
			}
			if err = q.Step(ctx); !errors.Is(err, sql.ErrNoRows) {
				t.Fatal("early retry", err)
			}
			q.now = *a.RetryAt
			q.ops.destroy = nil
			q.step(t)
			if q.get(t, "a").Status != "destroyed" {
				t.Fatal("missing retry")
			}
			if !slices.Equal(q.ops.calls, []string{"destroy a", "create new", "destroy a"}) {
				t.Fatal(q.ops.calls)
			}
		})
	}
}

func TestRetryCapAndManualRace(t *testing.T) {
	q := setupQueue(t)
	ctx := t.Context()
	q.add(t, "a", 0)
	must(t, q.Store.Destroy(ctx, "a"))
	q.ops.destroy = func(context.Context, string) error { return errors.New("ambiguous ownership") }
	for _, delay := range []int64{30, 60, 120, 240, 480, 900, 900} {
		q.step(t)
		s := q.get(t, "a")
		if !s.CleanupFailed || s.RetryAt == nil || *s.RetryAt != q.now+delay {
			t.Fatal(s)
		}
		q.now += delay
	}
	q.ops.destroy = func(ctx context.Context, id string) error {
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				if err := q.Store.Destroy(ctx, id); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if err := q.Step(ctx); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("duplicated active retry")
		}
		return nil
	}
	q.step(t)
	if err := q.Step(ctx); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("duplicate cleanup")
	}
}

func TestStartupOverdueAndQueuedExpiry(t *testing.T) {
	q := setupQueue(t)
	q.add(t, "old", 120)
	q.step(t)
	q.add(t, "new", 0)
	q.add(t, "expired", 120)
	q.now = 120
	q.restart(t)
	q.ops.calls = nil
	for range 3 {
		q.step(t)
	}
	if q.ops.calls[2] != "create new" || slices.Contains(q.ops.calls, "create expired") {
		t.Fatal(q.ops.calls)
	}
	if q.get(t, "expired").Status != "destroyed" || q.get(t, "old").Status != "destroyed" {
		t.Fatal("missed cleanup")
	}
}
