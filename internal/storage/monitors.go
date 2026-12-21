package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

const (
	monitorColumns = `id, name, url, interval_seconds, created_at, updated_at`
	selectMonitor  = `SELECT ` + monitorColumns + ` FROM monitors`
)

// CreateMonitor inserts a new monitor with a generated UUID and returns the
// persisted record (timestamps truncated to milliseconds).
func (s *Store) CreateMonitor(ctx context.Context, name, rawURL string, intervalSeconds int) (Monitor, error) {
	now := time.Now().UTC().Truncate(time.Millisecond)
	m := Monitor{
		ID:              uuid.NewString(),
		Name:            name,
		URL:             rawURL,
		IntervalSeconds: intervalSeconds,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO monitors (`+monitorColumns+`) VALUES (?, ?, ?, ?, ?, ?)`,
		m.ID, m.Name, m.URL, m.IntervalSeconds, formatTime(m.CreatedAt), formatTime(m.UpdatedAt),
	)
	if err != nil {
		return Monitor{}, fmt.Errorf("storage: create monitor: %w", err)
	}
	return m, nil
}

// GetMonitor returns one monitor or ErrNotFound.
func (s *Store) GetMonitor(ctx context.Context, id string) (Monitor, error) {
	return getMonitor(ctx, s.db, id)
}

func getMonitor(ctx context.Context, q queryer, id string) (Monitor, error) {
	m, err := scanMonitor(q.QueryRowContext(ctx, selectMonitor+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Monitor{}, ErrNotFound
	}
	if err != nil {
		return Monitor{}, fmt.Errorf("storage: get monitor: %w", err)
	}
	return m, nil
}

// ListMonitors returns all monitors ordered by created_at ASC, id ASC.
func (s *Store) ListMonitors(ctx context.Context) ([]Monitor, error) {
	return listMonitors(ctx, s.db)
}

func listMonitors(ctx context.Context, q queryer) ([]Monitor, error) {
	rows, err := q.QueryContext(ctx, selectMonitor+` ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("storage: list monitors: %w", err)
	}
	defer rows.Close()

	out := make([]Monitor, 0)
	for rows.Next() {
		m, err := scanMonitor(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: list monitors: %w", err)
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list monitors: %w", err)
	}
	return out, nil
}

// UpdateMonitor changes a monitor's editable fields, preserving created_at
// and refreshing updated_at. It returns ErrNotFound when the monitor does not
// exist. The update and read-back run in one transaction.
func (s *Store) UpdateMonitor(ctx context.Context, id, name, rawURL string, intervalSeconds int) (Monitor, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Monitor{}, fmt.Errorf("storage: update monitor: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after Commit

	now := formatTime(time.Now())
	res, err := tx.ExecContext(ctx,
		`UPDATE monitors SET name = ?, url = ?, interval_seconds = ?, updated_at = ? WHERE id = ?`,
		name, rawURL, intervalSeconds, now, id,
	)
	if err != nil {
		return Monitor{}, fmt.Errorf("storage: update monitor: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Monitor{}, fmt.Errorf("storage: update monitor: %w", err)
	}
	if n == 0 {
		return Monitor{}, ErrNotFound
	}

	m, err := getMonitor(ctx, tx, id)
	if err != nil {
		return Monitor{}, err
	}
	if err := tx.Commit(); err != nil {
		return Monitor{}, fmt.Errorf("storage: commit update monitor: %w", err)
	}
	return m, nil
}

// DeleteMonitor removes a monitor and (via ON DELETE CASCADE) its checks. It
// returns ErrNotFound when the monitor does not exist.
func (s *Store) DeleteMonitor(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM monitors WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("storage: delete monitor: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("storage: delete monitor: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// GetMonitorSummary returns a monitor with its latest check, aggregate counts
// and recent checks.
func (s *Store) GetMonitorSummary(ctx context.Context, id string) (MonitorSummary, error) {
	m, err := s.GetMonitor(ctx, id)
	if err != nil {
		return MonitorSummary{}, err
	}
	return buildMonitorSummary(ctx, s.db, m)
}

// ListMonitorSummaries returns every monitor in created_at ASC, id ASC order
// with its latest check, aggregate counts and recent checks. All reads share
// one read transaction so the figures are a consistent snapshot.
func (s *Store) ListMonitorSummaries(ctx context.Context) ([]MonitorSummary, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("storage: list monitor summaries: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // read-only

	monitors, err := listMonitors(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := make([]MonitorSummary, 0, len(monitors))
	for _, m := range monitors {
		sum, err := buildMonitorSummary(ctx, tx, m)
		if err != nil {
			return nil, err
		}
		out = append(out, sum)
	}
	return out, nil
}

func buildMonitorSummary(ctx context.Context, q queryer, m Monitor) (MonitorSummary, error) {
	sum := MonitorSummary{Monitor: m, RecentChecks: make([]Check, 0)}

	if err := q.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(up), 0) FROM checks WHERE monitor_id = ?`, m.ID,
	).Scan(&sum.ChecksTotal, &sum.ChecksUp); err != nil {
		return MonitorSummary{}, fmt.Errorf("storage: monitor summary: %w", err)
	}

	// Newest-first window, reversed below into oldest -> newest.
	rows, err := q.QueryContext(ctx,
		selectCheck+` WHERE monitor_id = ? ORDER BY checked_at DESC, id DESC LIMIT ?`,
		m.ID, RecentChecksLimit,
	)
	if err != nil {
		return MonitorSummary{}, fmt.Errorf("storage: monitor summary: %w", err)
	}
	defer rows.Close()

	recent := make([]Check, 0, 16)
	for rows.Next() {
		c, err := scanCheck(rows)
		if err != nil {
			return MonitorSummary{}, fmt.Errorf("storage: monitor summary: %w", err)
		}
		recent = append(recent, c)
	}
	if err := rows.Err(); err != nil {
		return MonitorSummary{}, fmt.Errorf("storage: monitor summary: %w", err)
	}

	if len(recent) > 0 {
		latest := recent[0]
		sum.LastCheck = &latest
		for i, j := 0, len(recent)-1; i < j; i, j = i+1, j-1 {
			recent[i], recent[j] = recent[j], recent[i]
		}
	}
	sum.RecentChecks = recent
	return sum, nil
}

func scanMonitor(sc rowScanner) (Monitor, error) {
	var m Monitor
	var createdAt, updatedAt string
	if err := sc.Scan(&m.ID, &m.Name, &m.URL, &m.IntervalSeconds, &createdAt, &updatedAt); err != nil {
		return Monitor{}, err
	}
	var err error
	if m.CreatedAt, err = parseTime(createdAt); err != nil {
		return Monitor{}, fmt.Errorf("parse created_at: %w", err)
	}
	if m.UpdatedAt, err = parseTime(updatedAt); err != nil {
		return Monitor{}, fmt.Errorf("parse updated_at: %w", err)
	}
	return m, nil
}
