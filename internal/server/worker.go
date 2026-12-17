package server

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nekogravitycat/gravity-vpn/internal/store"
)

// Operations is the boundary between the durable queue and external effects.
type Operations interface {
	Deploy(ctx context.Context, id, region, plan string, checkpoint func(string) error) (string, error)
	Destroy(ctx context.Context, id string) error
}

type Worker struct {
	Store *store.Store
	Infra Operations
}

func (w Worker) Run(ctx context.Context) error {
	for {
		err := w.Step(ctx)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// Step executes one claim. A store failure leaves the running claim for
// startup recovery. A provider failure is recorded as a durable job outcome.
func (w Worker) Step(ctx context.Context) error {
	job, err := w.Store.Claim(ctx)
	if err != nil {
		return err
	}
	if job.Kind == "destroy" {
		cleanup, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		result := store.Update{Status: "destroyed", Progress: "Cleanup confirmed"}
		if err = w.Infra.Destroy(cleanup, job.ServerID); err != nil {
			delay := min(30<<min(job.Attempts-1, 5), 900)
			result = store.Update{Status: "error", Progress: "Cleanup failed. Retry scheduled", Error: store.CleanupFailure, RetryAt: w.Store.Now() + int64(delay)}
		}
		return w.Store.Finish(ctx, job, result)
	}

	deploy, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	check := func(message string) error { return w.Store.Checkpoint(deploy, job, message) }
	rows, err := w.Store.List(ctx, job.ServerID)
	if err != nil {
		return err
	}
	s := rows[0]
	var ip string
	if err = check("Preparing deployment"); err == nil {
		ip, err = w.Infra.Deploy(deploy, s.ID, s.Region, s.Plan, check)
	}
	result := store.Update{Status: "ready", Progress: "Ready", PublicIP: ip}
	if err != nil || deploy.Err() != nil {
		result = store.Update{Status: "error", Error: "Deployment failed"}
		if errors.Is(deploy.Err(), context.DeadlineExceeded) {
			result.Error = "Deployment timed out"
		} else if errors.Is(err, store.ErrConflict) {
			// A checkpoint stopped the deployment. Name the reason so that an
			// expiry or cancellation does not read as a provider failure.
			result.Error = "Canceled during deployment"
			if rows, e := w.Store.List(ctx, s.ID); e == nil && rows[0].Overdue {
				result.Error = "Expired during deployment"
			}
		}
	}
	return w.Store.Finish(ctx, job, result)
}
