package store

import (
	"context"
	"database/sql"
)

// Expire competes with TTL edits in the same transaction. Never wake a
// backed-off destroy or release the slot of a running provisioner.
func (s *Store) Expire(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) error { return expire(tx, s.Now()) })
}

func expire(tx *sql.Tx, now int64) error {
	_, err := tx.Exec(`UPDATE servers SET status='destroying', progress='Expired. Cleanup queued', cleanup=1
 WHERE expires_at IS NOT NULL AND expires_at<=? AND status!='destroyed' AND cleanup=0`, now)
	if err != nil {
		return err
	}
	return syncCleanup(tx)
}

func syncCleanup(tx *sql.Tx) error {
	_, err := tx.Exec(`DELETE FROM jobs WHERE kind='provision' AND status='queued'
 AND server_id IN (SELECT id FROM servers WHERE cleanup=1)`)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO jobs(server_id,kind)
 SELECT id,'destroy' FROM servers WHERE cleanup=1 AND status!='destroyed'
 AND NOT EXISTS (SELECT 1 FROM jobs WHERE server_id=servers.id AND kind='destroy')`)
	return err
}

// Checkpoint returns ErrConflict as soon as a deployment is no longer valid.
// An empty message performs a read-only check during long-running SSH work.
func (s *Store) Checkpoint(ctx context.Context, j Job, message string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		var active bool
		err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM servers s JOIN jobs j ON j.server_id=s.id
 WHERE s.id=? AND s.status='provisioning' AND s.cleanup=0
 AND (s.expires_at IS NULL OR s.expires_at>?)
 AND j.id=? AND j.kind='provision' AND j.status='running' AND j.attempts=?)`,
			j.ServerID, s.Now(), j.ID, j.Attempts).Scan(&active)
		if err != nil {
			return err
		}
		if !active {
			return ErrConflict
		}
		if message != "" {
			_, err = tx.Exec("UPDATE servers SET progress=? WHERE id=?", message, j.ServerID)
		}
		return err
	})
}

// Upgrade once, before accepting requests. Version zero was a queue-only
// build. Replaying its old demo requests would start billing unexpectedly.
func (s *Store) upgrade() error {
	return s.write(context.Background(), func(tx *sql.Tx) error {
		var v int
		if err := tx.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
			return err
		}
		if v != 0 {
			return nil
		}
		_, err := tx.Exec(`UPDATE servers SET status='destroyed',progress='Canceled on upgrade before deployment'
 WHERE status='provisioning' AND cleanup=0 AND id IN (
 SELECT server_id FROM jobs WHERE kind='provision' AND status='queued' AND attempts=0);
 DELETE FROM jobs WHERE kind='provision' AND status='queued' AND attempts=0
 AND server_id IN (SELECT id FROM servers WHERE status='destroyed');
 PRAGMA user_version=1;`)
		return err
	})
}

// Recover is called exclusively on startup. A claimed creation may already
// have incurred charges. Only the ownership-checking destroy path can run next.
func (s *Store) Recover(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE servers SET cleanup=1,status='destroying',progress='Checking interrupted deployment',
 error='Deployment interrupted before completion'
 WHERE status='provisioning' AND id IN (SELECT server_id FROM jobs WHERE kind='provision' AND status='running');
 DELETE FROM jobs WHERE kind='provision' AND status='running';
 UPDATE jobs SET status='queued',retry_at=0 WHERE kind='destroy' AND status='running';`)
		if err != nil {
			return err
		}
		return expire(tx, s.Now())
	})
}
