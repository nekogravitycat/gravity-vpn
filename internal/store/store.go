// Package store keeps lifecycle changes and their work queue in one SQLite database.
package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrConflict = errors.New("conflicting operation")
	ErrLimit    = errors.New("server limit reached")
	ErrExpiry   = errors.New("invalid expiry")
	ErrNotFound = errors.New("server not found")
)

type Server struct {
	ID            string `json:"id"`
	Region        string `json:"region"`
	Plan          string `json:"plan"`
	PublicIP      string `json:"public_ip"`
	Status        string `json:"status"`
	Progress      string `json:"progress"`
	Error         string `json:"error"`
	CreatedAt     int64  `json:"created_at"`
	ExpiresAt     *int64 `json:"expires_at"`
	Overdue       bool   `json:"overdue"`
	CleanupFailed bool   `json:"cleanup_failed"`
	RetryAt       *int64 `json:"retry_at"`
	CleanupRisk   bool   `json:"cleanup_risk"`
}

type Job struct {
	ID                     int64
	ServerID, Kind, Status string
	Attempts               int
	RetryAt                int64
}

type Store struct {
	db     *sql.DB
	now    func() time.Time
	limits Limits
}

// Limits bound what one request can cost. Zero disables a limit.
type Limits struct {
	// MaxTTL is the longest lifetime in seconds a request may set.
	MaxTTL int64
	// MaxServers caps servers that may still incur charges: every server
	// not yet confirmed destroyed, including those awaiting cleanup.
	MaxServers int
}

func Open(path string, now func() time.Time, limits Limits) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// Serialize transactions, including reads that precede conditional writes.
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
 PRAGMA foreign_keys=ON;
 CREATE TABLE IF NOT EXISTS servers(
 id TEXT PRIMARY KEY, region TEXT NOT NULL, plan TEXT NOT NULL,
 public_ip TEXT NOT NULL DEFAULT '', status TEXT NOT NULL CHECK(status IN ('provisioning','ready','error','destroying','destroyed')),
 progress TEXT NOT NULL, error TEXT NOT NULL DEFAULT '',
 created_at INTEGER NOT NULL, expires_at INTEGER,
 cleanup INTEGER NOT NULL DEFAULT 0
 );
 CREATE INDEX IF NOT EXISTS expiring_servers ON servers(expires_at)
 WHERE expires_at IS NOT NULL AND status!='destroyed' AND cleanup=0;
 CREATE TABLE IF NOT EXISTS jobs(
 id INTEGER PRIMARY KEY AUTOINCREMENT, server_id TEXT NOT NULL REFERENCES servers(id),
 kind TEXT NOT NULL CHECK(kind IN ('provision','destroy')),
 status TEXT NOT NULL DEFAULT 'queued' CHECK(status IN ('queued','running')),
 attempts INTEGER NOT NULL DEFAULT 0, retry_at INTEGER NOT NULL DEFAULT 0,
 UNIQUE(server_id,kind)
 );
 CREATE TABLE IF NOT EXISTS requests(
 key TEXT PRIMARY KEY, fingerprint TEXT NOT NULL,
 server_id TEXT NOT NULL REFERENCES servers(id), expires_at INTEGER
 );`)
	if err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db, now, limits}
	if err = s.upgrade(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Now() int64 { return s.now().Unix() }

func (s *Store) write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) List(ctx context.Context, id string) ([]Server, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,region,plan,public_ip,status,progress,error,created_at,expires_at,cleanup,
 (SELECT NULLIF(retry_at,0) FROM jobs WHERE server_id=servers.id AND kind='destroy' AND status='queued')
 FROM servers WHERE ?='' OR id=? ORDER BY created_at DESC,id`, id, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := s.Now()
	out := []Server{}
	for rows.Next() {
		var r Server
		var cleanup bool
		if err = rows.Scan(&r.ID, &r.Region, &r.Plan, &r.PublicIP, &r.Status, &r.Progress, &r.Error, &r.CreatedAt, &r.ExpiresAt, &cleanup, &r.RetryAt); err != nil {
			return nil, err
		}
		r.Overdue = r.Status != "destroyed" && r.ExpiresAt != nil && *r.ExpiresAt <= now
		r.CleanupFailed = cleanup && r.Status == "error"
		r.CleanupRisk = cleanup || r.Overdue
		out = append(out, r)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if id != "" && len(out) == 0 {
		return nil, ErrNotFound
	}
	return out, nil
}

type Request struct {
	Key, Fingerprint string
}

type Result struct {
	ID        string `json:"id"`
	ExpiresAt *int64 `json:"expires_at"`
}

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func lookup(ctx context.Context, q reader, key Request) (Result, bool, error) {
	var r Result
	var fingerprint string
	err := q.QueryRowContext(ctx, "SELECT fingerprint,server_id,expires_at FROM requests WHERE key=?", key.Key).Scan(&fingerprint, &r.ID, &r.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Result{}, false, nil
	}
	if err != nil {
		return Result{}, false, err
	}
	if fingerprint != key.Fingerprint {
		return Result{}, false, ErrConflict
	}
	return r, true, nil
}

func (s *Store) Replay(ctx context.Context, key Request) (Result, bool, error) {
	return lookup(ctx, s.db, key)
}

func (s *Store) ValidateExpiry(exp *int64, now int64) error {
	// Limit timestamps to the four-digit calendar year range.
	if exp != nil && (*exp <= now || *exp > 253402300799 || (s.limits.MaxTTL > 0 && *exp-now > s.limits.MaxTTL)) {
		return ErrExpiry
	}
	return nil
}

// Mutate rechecks the key and expiry after any external catalog calls.
// An empty region denotes a TTL update.
func (s *Store) Mutate(ctx context.Context, key Request, input Result, region, plan string) (Result, error) {
	var result Result
	err := s.write(ctx, func(tx *sql.Tx) error {
		prior, ok, err := lookup(ctx, tx, key)
		if err != nil {
			return err
		}
		if ok {
			result = prior
			return nil
		}
		now := s.Now()
		if err = s.ValidateExpiry(input.ExpiresAt, now); err != nil {
			return err
		}
		if region != "" {
			if s.limits.MaxServers > 0 {
				var active int
				if err = tx.QueryRow("SELECT COUNT(*) FROM servers WHERE status!='destroyed'").Scan(&active); err != nil {
					return err
				}
				if active >= s.limits.MaxServers {
					return ErrLimit
				}
			}
			_, err = tx.Exec(`INSERT INTO servers(id,region,plan,status,progress,created_at,expires_at)
 VALUES(?,?,?,'provisioning','Queued',?,?)`, input.ID, region, plan, now, input.ExpiresAt)
			if err != nil {
				return err
			}
			if _, err = tx.Exec("INSERT INTO jobs(server_id,kind) VALUES(?,'provision')", input.ID); err != nil {
				return err
			}
		} else {
			res, err := tx.Exec(`UPDATE servers SET expires_at=? WHERE id=? AND cleanup=0 AND status!='destroyed'
 AND (expires_at IS NULL OR expires_at>?)`, input.ExpiresAt, input.ID, now)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				var exists bool
				if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM servers WHERE id=?)", input.ID).Scan(&exists); err != nil {
					return err
				}
				if !exists {
					return ErrNotFound
				}
				return ErrConflict
			}
		}
		result = input
		_, err = tx.Exec("INSERT INTO requests VALUES(?,?,?,?)", key.Key, key.Fingerprint, input.ID, input.ExpiresAt)
		return err
	})
	return result, err
}

// Profile serializes eligibility checks and the short local file read with
// deletion and TTL changes. Never hold a transaction across network writes.
func (s *Store) Profile(ctx context.Context, id string, load func() ([]byte, error)) ([]byte, error) {
	var data []byte
	err := s.write(ctx, func(tx *sql.Tx) error {
		var ready bool
		var expiry *int64
		err := tx.QueryRow(`SELECT status='ready' AND cleanup=0 AND
 NOT EXISTS(SELECT 1 FROM jobs WHERE server_id=servers.id AND kind='destroy'),expires_at
 FROM servers WHERE id=?`, id).Scan(&ready, &expiry)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !ready || (expiry != nil && *expiry <= s.Now()) {
			return ErrConflict
		}
		data, err = load()
		if err != nil {
			return err
		}
		if expiry != nil && *expiry <= s.Now() {
			return ErrConflict
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return data, nil
}
