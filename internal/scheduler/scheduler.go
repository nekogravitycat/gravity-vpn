// Package scheduler persists due cleanup independently of HTTP and the worker.
package scheduler

import (
	"context"
	"time"

	"github.com/nekogravitycat/gravity-vpn/internal/store"
)

func Run(ctx context.Context, db *store.Store) error {
	timer := time.NewTicker(30 * time.Second)
	defer timer.Stop()
	return scan(ctx, db, timer.C)
}

func scan(ctx context.Context, db *store.Store, ticks <-chan time.Time) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case _, ok := <-ticks:
			if !ok {
				return nil
			}
			if err := db.Expire(ctx); err != nil {
				return err
			}
		}
	}
}
