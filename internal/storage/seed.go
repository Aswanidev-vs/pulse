package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// demoSeededKey marks that the demo monitors have been inserted once. It is
// never removed, so deleting a demo monitor does not bring it back.
const demoSeededKey = "demo_seeded"

type demoMonitor struct {
	name            string
	url             string
	intervalSeconds int
}

var demoMonitors = []demoMonitor{
	{name: "HTTPBin status 200", url: "https://httpbin.org/status/200", intervalSeconds: 15},
	{name: "HTTPBin status 503", url: "https://httpbin.org/status/503", intervalSeconds: 20},
	{name: "HTTPBin delay 1s", url: "https://httpbin.org/delay/1", intervalSeconds: 20},
}

// SeedDemo inserts the three real httpbin.org demo monitors on a fresh
// database. It is idempotent via the meta key "demo_seeded": once the marker
// exists the call is a no-op, so monitors deleted by the user are never
// recreated. No check history is ever seeded.
func (s *Store) SeedDemo(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("storage: seed demo: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	var marker string
	err = tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, demoSeededKey).Scan(&marker)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sql.ErrNoRows):
		// First run on this database.
	default:
		return fmt.Errorf("storage: seed demo: %w", err)
	}

	// Give the three rows strictly increasing timestamps (ending at "now") so
	// the created_at ASC, id ASC listing shows them in a stable order rather
	// than random UUID order.
	now := time.Now().UTC().Truncate(time.Millisecond)
	base := now.Add(-time.Duration(len(demoMonitors)-1) * time.Millisecond)
	for i, d := range demoMonitors {
		ts := formatTime(base.Add(time.Duration(i) * time.Millisecond))
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO monitors (`+monitorColumns+`) VALUES (?, ?, ?, ?, ?, ?)`,
			uuid.NewString(), d.name, d.url, d.intervalSeconds, ts, ts,
		); err != nil {
			return fmt.Errorf("storage: seed demo: %w", err)
		}
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO meta (key, value) VALUES (?, ?)`,
		demoSeededKey, formatTime(now),
	); err != nil {
		return fmt.Errorf("storage: seed demo: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("storage: seed demo: %w", err)
	}
	return nil
}
