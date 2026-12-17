package store

import (
	"context"
	"database/sql"
	"errors"
)

// Claim selects only due work. A running job blocks concurrent claims until
// completion or startup reconciliation.
func (s *Store) Claim(ctx context.Context) (Job, error) {
	var j Job
	err := s.write(ctx, func(tx *sql.Tx) error {
		// Let the 30-second scheduler scan idle databases. Before taking
		// queued work, also catch deadlines crossed since its last tick.
		now := s.Now()
		var due bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM jobs WHERE status='queued' AND retry_at<=?)", now).Scan(&due); err != nil {
			return err
		}
		if !due {
			return sql.ErrNoRows
		}
		if err := expire(tx, now); err != nil {
			return err
		}
		err := tx.QueryRow(`UPDATE jobs SET status='running',attempts=attempts+1
 WHERE id=(SELECT id FROM jobs WHERE status='queued' AND retry_at<=?
 AND NOT EXISTS(SELECT 1 FROM jobs WHERE status='running')
 ORDER BY kind='destroy' DESC,id LIMIT 1)
 RETURNING id,server_id,kind,status,attempts,retry_at`, now).Scan(&j.ID, &j.ServerID, &j.Kind, &j.Status, &j.Attempts, &j.RetryAt)
		if err != nil || j.Kind != "destroy" {
			return err
		}
		_, err = tx.Exec("UPDATE servers SET status='destroying',progress='Cleaning up' WHERE id=?", j.ServerID)
		return err
	})
	return j, err
}

func (s *Store) Destroy(ctx context.Context, id string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		var status string
		err := tx.QueryRow("SELECT status FROM servers WHERE id=?", id).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if status == "destroyed" {
			return ErrConflict
		}
		if status == "destroying" {
			return nil
		}
		_, err = tx.Exec("UPDATE servers SET status='destroying',progress='Cleanup queued',cleanup=1 WHERE id=?", id)
		if err != nil {
			return err
		}
		// Keep an active provisioner visible until it acknowledges cancellation.
		if _, err = tx.Exec("DELETE FROM jobs WHERE server_id=? AND kind='provision' AND status='queued'", id); err != nil {
			return err
		}
		_, err = tx.Exec(`INSERT INTO jobs(server_id,kind) VALUES(?,'destroy')
 ON CONFLICT(server_id,kind) DO UPDATE SET retry_at=0 WHERE status='queued'`, id)
		return err
	})
}

const CleanupFailure = "Cleanup unconfirmed. Charges may continue."

type Update struct {
	Status, Progress, PublicIP, Error string
	RetryAt                           int64
}

// Finish rejects stale completions. Error and progress must be public messages.
func (s *Store) Finish(ctx context.Context, j Job, u Update) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		var status string
		var expiry *int64
		var previous string
		err := tx.QueryRow(`SELECT s.status,s.expires_at,s.error FROM servers s JOIN jobs j ON s.id=j.server_id
 WHERE j.id=? AND j.server_id=? AND j.kind=? AND j.attempts=? AND j.status='running'`, j.ID, j.ServerID, j.Kind, j.Attempts).Scan(&status, &expiry, &previous)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if j.Kind == "provision" && status == "destroying" {
			_, err = tx.Exec("DELETE FROM jobs WHERE id=?", j.ID)
			return err
		}
		if j.Kind == "provision" {
			if status != "provisioning" || (u.Status != "ready" && u.Status != "error") {
				return ErrConflict
			}
			// Recheck the deadline in the very transaction that would publish ready.
			if u.Status == "error" || (expiry != nil && *expiry <= s.Now()) {
				if _, err = tx.Exec("DELETE FROM jobs WHERE id=?", j.ID); err != nil {
					return err
				}
				if _, err = tx.Exec("UPDATE servers SET status='destroying',progress='Cleanup queued',error=?,cleanup=1 WHERE id=?", u.Error, j.ServerID); err != nil {
					return err
				}
				return syncCleanup(tx)
			}
		} else if status != "destroying" || (u.Status != "destroyed" && u.Status != "error") {
			return ErrConflict
		}
		if j.Kind == "destroy" && previous != "" && previous != CleanupFailure {
			// Keep the original deployment error visible after rollback.
			u.Error = previous
		}
		if j.Kind == "destroy" && u.Status == "error" {
			_, err = tx.Exec("UPDATE jobs SET status='queued',retry_at=? WHERE id=?", u.RetryAt, j.ID)
		} else {
			_, err = tx.Exec("DELETE FROM jobs WHERE id=?", j.ID)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE servers SET status=?,progress=?,public_ip=COALESCE(NULLIF(?,''),public_ip),
 error=?,cleanup=? WHERE id=?`, u.Status, u.Progress, u.PublicIP, u.Error, j.Kind == "destroy" && u.Status == "error", j.ServerID)
		return err
	})
}
