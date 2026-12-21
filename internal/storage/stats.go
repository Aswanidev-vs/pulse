package storage

import (
	"context"
	"database/sql"
	"fmt"
)

// Stats computes global dashboard figures in a single read transaction so
// monitor counts and check aggregates come from the same snapshot.
func (s *Store) Stats(ctx context.Context) (Stats, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Stats{}, fmt.Errorf("storage: stats: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // read-only

	var st Stats

	// State of each monitor derived from its latest check:
	// 1 = up, 0 = down, -1 = pending (no checks yet).
	rows, err := tx.QueryContext(ctx, `
		SELECT COALESCE(lc.up, -1) AS state, COUNT(*)
		FROM monitors m
		LEFT JOIN checks lc ON lc.id = (
			SELECT c.id
			FROM checks c
			WHERE c.monitor_id = m.id
			ORDER BY c.checked_at DESC, c.id DESC
			LIMIT 1
		)
		GROUP BY COALESCE(lc.up, -1)`)
	if err != nil {
		return Stats{}, fmt.Errorf("storage: stats: %w", err)
	}
	for rows.Next() {
		var state, count int
		if err := rows.Scan(&state, &count); err != nil {
			rows.Close()
			return Stats{}, fmt.Errorf("storage: stats: %w", err)
		}
		switch state {
		case 1:
			st.Up = count
		case 0:
			st.Down = count
		default:
			st.Pending = count
		}
		st.TotalMonitors += count
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return Stats{}, fmt.Errorf("storage: stats: %w", err)
	}
	rows.Close()

	var (
		avg  sql.NullFloat64
		last sql.NullString
	)
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(up), 0), AVG(latency_ms), MAX(checked_at) FROM checks`,
	).Scan(&st.TotalChecks, &st.UpChecks, &avg, &last); err != nil {
		return Stats{}, fmt.Errorf("storage: stats: %w", err)
	}
	st.DownChecks = st.TotalChecks - st.UpChecks
	if avg.Valid {
		v := RoundLatency(avg.Float64)
		st.AvgLatencyMS = &v
	}
	if last.Valid && last.String != "" {
		t, err := parseTime(last.String)
		if err != nil {
			return Stats{}, fmt.Errorf("storage: stats: parse last_check_at: %w", err)
		}
		st.LastCheckAt = &t
	}
	return st, nil
}
