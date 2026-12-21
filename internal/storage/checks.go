package storage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mattn/go-sqlite3"
)

const (
	checkColumns = `id, monitor_id, checked_at, status_code, latency_ms, up, "error"`
	selectCheck  = `SELECT ` + checkColumns + ` FROM checks`
)

// RecordCheck stores one check result. The check's CheckedAt is defaulted to
// now when zero and always truncated to milliseconds; LatencyMS is rounded to
// one decimal. If the parent monitor no longer exists the insert fails on the
// foreign key and ErrNotFound is returned.
func (s *Store) RecordCheck(ctx context.Context, c Check) (Check, error) {
	if c.CheckedAt.IsZero() {
		c.CheckedAt = time.Now().UTC()
	}
	c.CheckedAt = c.CheckedAt.UTC().Truncate(time.Millisecond)
	c.LatencyMS = RoundLatency(c.LatencyMS)

	var statusCode any
	if c.StatusCode != nil {
		statusCode = *c.StatusCode
	}
	up := 0
	if c.Up {
		up = 1
	}

	res, err := s.db.ExecContext(ctx,
		`INSERT INTO checks (monitor_id, checked_at, status_code, latency_ms, up, "error") VALUES (?, ?, ?, ?, ?, ?)`,
		c.MonitorID, formatTime(c.CheckedAt), statusCode, c.LatencyMS, up, c.Error,
	)
	if err != nil {
		if isForeignKeyViolation(err) {
			return Check{}, ErrNotFound
		}
		return Check{}, fmt.Errorf("storage: record check: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Check{}, fmt.Errorf("storage: record check: %w", err)
	}
	c.ID = id
	return c, nil
}

// ListChecks returns up to limit checks for a monitor ordered newest first
// (checked_at DESC, id DESC). It returns ErrNotFound when the monitor does
// not exist, even if no checks would be returned.
func (s *Store) ListChecks(ctx context.Context, monitorID string, limit int) ([]Check, error) {
	if limit < 1 {
		limit = 50
	}

	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM monitors WHERE id = ?`, monitorID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("storage: list checks: %w", err)
	}

	rows, err := s.db.QueryContext(ctx,
		selectCheck+` WHERE monitor_id = ? ORDER BY checked_at DESC, id DESC LIMIT ?`,
		monitorID, limit,
	)
	if err != nil {
		return nil, fmt.Errorf("storage: list checks: %w", err)
	}
	defer rows.Close()

	out := make([]Check, 0, min(limit, 16))
	for rows.Next() {
		c, err := scanCheck(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: list checks: %w", err)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list checks: %w", err)
	}
	return out, nil
}

func scanCheck(sc rowScanner) (Check, error) {
	var (
		c         Check
		checkedAt string
		status    sql.NullInt64
		up        int
	)
	if err := sc.Scan(&c.ID, &c.MonitorID, &checkedAt, &status, &c.LatencyMS, &up, &c.Error); err != nil {
		return Check{}, err
	}
	t, err := parseTime(checkedAt)
	if err != nil {
		return Check{}, fmt.Errorf("parse checked_at: %w", err)
	}
	c.CheckedAt = t
	if status.Valid {
		v := int(status.Int64)
		c.StatusCode = &v
	}
	c.Up = up != 0
	return c, nil
}

// isForeignKeyViolation reports whether err is a SQLite foreign key
// constraint failure.
func isForeignKeyViolation(err error) bool {
	var sqliteErr sqlite3.Error
	if errors.As(err, &sqliteErr) {
		return sqliteErr.Code == sqlite3.ErrConstraint && sqliteErr.ExtendedCode == sqlite3.ErrConstraintForeignKey
	}
	return false
}
