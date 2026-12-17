package scheduler

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nekogravitycat/gravity-vpn/internal/store"
)

func TestDeadlineWithoutBrowser(t *testing.T) {
	var clock atomic.Int64
	clock.Store(100)
	db, err := store.Open(":memory:", func() time.Time { return time.Unix(clock.Load(), 0) }, store.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	expires := int64(130)
	for _, id := range []string{"ready", "running", "queued", "permanent"} {
		input := store.Result{ID: id, ExpiresAt: &expires}
		if id == "permanent" {
			input.ExpiresAt = nil
		}
		if _, err = db.Mutate(ctx, store.Request{Key: id, Fingerprint: id}, input, "nrt", "small"); err != nil {
			t.Fatal(err)
		}
	}
	first, err := db.Claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Finish(ctx, first, store.Update{Status: "ready"}); err != nil {
		t.Fatal(err)
	}
	active, err := db.Claim(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ticks := make(chan time.Time)
	done := make(chan error, 1)
	go func() { done <- scan(ctx, db, ticks) }()
	clock.Store(130)
	if _, err = db.Profile(ctx, "ready", func() ([]byte, error) { t.Fatal("expired profile read"); return nil, nil }); !errors.Is(err, store.ErrConflict) {
		t.Fatal(err)
	}
	for range 3 {
		select {
		case ticks <- time.Now():
		case err = <-done:
			t.Fatal(err)
		}
	}
	close(ticks)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	ctx = t.Context()
	rows, err := db.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == "permanent" {
			if row.CleanupRisk || row.Overdue {
				t.Fatal(row)
			}
		} else if !row.Overdue || !row.CleanupRisk || row.Status != "destroying" {
			t.Fatal(row)
		}
	}
	if err = db.Finish(ctx, active, store.Update{Status: "ready"}); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for range 3 {
		job, err := db.Claim(ctx)
		if err != nil || job.Kind != "destroy" || seen[job.ServerID] {
			t.Fatal(job, err)
		}
		seen[job.ServerID] = true
		if err = db.Finish(ctx, job, store.Update{Status: "destroyed"}); err != nil {
			t.Fatal(err)
		}
	}
	next, err := db.Claim(ctx)
	if err != nil || next.ServerID != "permanent" || next.Kind != "provision" {
		t.Fatal(next, err)
	}
}
