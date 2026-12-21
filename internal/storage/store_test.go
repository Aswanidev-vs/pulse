package storage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/google/uuid"
)

// tempDir creates a temporary directory whose cleanup tolerates Windows
// delete-pending semantics: after SQLite closes its last handle a file can
// stay in the directory briefly, so RemoveAll is retried for a short while.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "pulse-storage-test-")
	if err != nil {
		t.Fatalf("MkdirTemp() error = %v", err)
	}
	t.Cleanup(func() {
		var removeErr error
		for i := 0; i < 100; i++ {
			if removeErr = os.RemoveAll(dir); removeErr == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Errorf("remove temp dir %q: %v", dir, removeErr)
	})
	return dir
}

func newTestStore(t *testing.T) *Store {
	t.Helper()
	return openTestStoreAt(t, filepath.Join(tempDir(t), "pulse.db"))
}

func openTestStoreAt(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open(%q) error = %v", path, err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func mustCreateMonitor(t *testing.T, s *Store, name, url string, interval int) Monitor {
	t.Helper()
	m, err := s.CreateMonitor(context.Background(), name, url, interval)
	if err != nil {
		t.Fatalf("CreateMonitor(%q) error = %v", name, err)
	}
	return m
}

func mustRecordCheck(t *testing.T, s *Store, c Check) Check {
	t.Helper()
	got, err := s.RecordCheck(context.Background(), c)
	if err != nil {
		t.Fatalf("RecordCheck() error = %v", err)
	}
	return got
}

func intPtr(v int) *int { return &v }

func TestOpenCreatesParentDirectoryAndAppliesPragmas(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "nested", "deeper", "pulse.db")
	s := openTestStoreAt(t, path)

	if err := s.Ping(context.Background()); err != nil {
		t.Fatalf("Ping() error = %v", err)
	}

	var journalMode string
	if err := s.db.QueryRow(`PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Errorf("journal_mode = %q, want wal", journalMode)
	}

	var foreignKeys int
	if err := s.db.QueryRow(`PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}
	if foreignKeys != 1 {
		t.Errorf("foreign_keys = %d, want 1", foreignKeys)
	}

	var busyTimeout int
	if err := s.db.QueryRow(`PRAGMA busy_timeout`).Scan(&busyTimeout); err != nil {
		t.Fatalf("PRAGMA busy_timeout: %v", err)
	}
	if busyTimeout != 5000 {
		t.Errorf("busy_timeout = %d, want 5000", busyTimeout)
	}

	var synchronous int
	if err := s.db.QueryRow(`PRAGMA synchronous`).Scan(&synchronous); err != nil {
		t.Fatalf("PRAGMA synchronous: %v", err)
	}
	if synchronous != 1 { // NORMAL
		t.Errorf("synchronous = %d, want 1 (NORMAL)", synchronous)
	}

	var migrations int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&migrations); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if migrations != 1 {
		t.Errorf("schema_migrations rows = %d, want 1", migrations)
	}

	var version int
	var name string
	if err := s.db.QueryRow(`SELECT version, name FROM schema_migrations`).Scan(&version, &name); err != nil {
		t.Fatalf("read schema_migrations: %v", err)
	}
	if version != 1 || name != "init" {
		t.Errorf("migration row = (%d, %q), want (1, \"init\")", version, name)
	}

	// Verify expected tables exist.
	for _, table := range []string{"monitors", "checks", "meta", "schema_migrations"} {
		var found string
		err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&found)
		if err != nil {
			t.Errorf("table %q missing: %v", table, err)
		}
	}
}

func TestMigrationsIdempotentAndTwoConnections(t *testing.T) {
	path := filepath.Join(tempDir(t), "pulse.db")

	s1 := openTestStoreAt(t, path)
	// Opening a second store on the same file must succeed (migrations are
	// already applied and the WAL/busy-timeout settings let them coexist).
	s2 := openTestStoreAt(t, path)

	if err := Migrate(context.Background(), s2.db); err != nil {
		t.Fatalf("second Migrate() error = %v", err)
	}

	var count int
	if err := s1.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatalf("count schema_migrations: %v", err)
	}
	if count != 1 {
		t.Errorf("schema_migrations rows = %d, want 1", count)
	}

	// Write through one handle and read through the other.
	m := mustCreateMonitor(t, s1, "shared", "http://1.1.1.1/", 30)
	if _, err := s2.GetMonitor(context.Background(), m.ID); err != nil {
		t.Fatalf("GetMonitor through second handle: %v", err)
	}

	_ = s1.Close()
	_ = s2.Close()

	// Reopen after close: still idempotent and data persisted.
	s3 := openTestStoreAt(t, path)
	if _, err := s3.GetMonitor(context.Background(), m.ID); err != nil {
		t.Fatalf("GetMonitor after reopen: %v", err)
	}
}

func TestMonitorCRUDAndCascade(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	created := mustCreateMonitor(t, s, "Example", "https://example.com/health", 15)
	if _, err := uuid.Parse(created.ID); err != nil {
		t.Fatalf("created.ID %q is not a UUID: %v", created.ID, err)
	}
	if created.CreatedAt.IsZero() || created.CreatedAt.Location() != time.UTC {
		t.Errorf("CreatedAt = %v, want non-zero UTC", created.CreatedAt)
	}
	if !created.CreatedAt.Equal(created.UpdatedAt) {
		t.Errorf("CreatedAt %v != UpdatedAt %v on create", created.CreatedAt, created.UpdatedAt)
	}

	got, err := s.GetMonitor(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetMonitor() error = %v", err)
	}
	if got != created {
		t.Errorf("GetMonitor() = %+v, want %+v", got, created)
	}

	if _, err := s.GetMonitor(ctx, uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetMonitor(missing) error = %v, want ErrNotFound", err)
	}

	time.Sleep(5 * time.Millisecond)
	updated, err := s.UpdateMonitor(ctx, created.ID, "Renamed", "https://example.org/ready", 45)
	if err != nil {
		t.Fatalf("UpdateMonitor() error = %v", err)
	}
	if updated.Name != "Renamed" || updated.URL != "https://example.org/ready" || updated.IntervalSeconds != 45 {
		t.Errorf("updated fields = %+v", updated)
	}
	if !updated.CreatedAt.Equal(created.CreatedAt) {
		t.Errorf("CreatedAt changed: %v -> %v", created.CreatedAt, updated.CreatedAt)
	}
	if !updated.UpdatedAt.After(created.UpdatedAt) {
		t.Errorf("UpdatedAt did not advance: %v -> %v", created.UpdatedAt, updated.UpdatedAt)
	}
	if _, err := s.UpdateMonitor(ctx, uuid.NewString(), "x", "https://example.net", 10); !errors.Is(err, ErrNotFound) {
		t.Errorf("UpdateMonitor(missing) error = %v, want ErrNotFound", err)
	}

	// Checks with and without status code.
	c1 := mustRecordCheck(t, s, Check{MonitorID: created.ID, CheckedAt: time.Now(), StatusCode: intPtr(200), LatencyMS: 12.345, Up: true})
	if c1.ID <= 0 {
		t.Errorf("recorded check ID = %d, want > 0", c1.ID)
	}
	if c1.LatencyMS != 12.3 {
		t.Errorf("rounded latency = %v, want 12.3", c1.LatencyMS)
	}
	c2 := mustRecordCheck(t, s, Check{MonitorID: created.ID, StatusCode: nil, LatencyMS: 0.04, Up: false, Error: "boom"})

	listed, err := s.ListChecks(ctx, created.ID, 10)
	if err != nil {
		t.Fatalf("ListChecks() error = %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("ListChecks() len = %d, want 2", len(listed))
	}
	// Newest first: c2 then c1 (c2 has the later CheckedAt).
	if listed[0].ID != c2.ID || listed[1].ID != c1.ID {
		t.Errorf("ListChecks order = [%d, %d], want [%d, %d]", listed[0].ID, listed[1].ID, c2.ID, c1.ID)
	}
	if listed[1].StatusCode == nil || *listed[1].StatusCode != 200 {
		t.Errorf("listed[1].StatusCode = %v, want 200", listed[1].StatusCode)
	}
	if listed[0].StatusCode != nil {
		t.Errorf("listed[0].StatusCode = %v, want nil", *listed[0].StatusCode)
	}
	if listed[0].Error != "boom" || listed[0].Up || listed[1].Error != "" || !listed[1].Up {
		t.Errorf("listed check fields mismatch: %+v %+v", listed[0], listed[1])
	}
	if listed[0].CheckedAt.Location() != time.UTC {
		t.Errorf("CheckedAt location = %v, want UTC", listed[0].CheckedAt.Location())
	}

	// Delete cascades checks and makes further check recording fail cleanly.
	if err := s.DeleteMonitor(ctx, created.ID); err != nil {
		t.Fatalf("DeleteMonitor() error = %v", err)
	}
	if err := s.DeleteMonitor(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second DeleteMonitor() error = %v, want ErrNotFound", err)
	}
	var remaining int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM checks WHERE monitor_id = ?`, created.ID).Scan(&remaining); err != nil {
		t.Fatalf("count checks: %v", err)
	}
	if remaining != 0 {
		t.Errorf("checks remaining after delete = %d, want 0 (cascade)", remaining)
	}
	if _, err := s.RecordCheck(ctx, Check{MonitorID: created.ID, Up: true, LatencyMS: 1}); !errors.Is(err, ErrNotFound) {
		t.Errorf("RecordCheck(deleted monitor) error = %v, want ErrNotFound", err)
	}
	if _, err := s.ListChecks(ctx, created.ID, 10); !errors.Is(err, ErrNotFound) {
		t.Errorf("ListChecks(deleted monitor) error = %v, want ErrNotFound", err)
	}
}

func TestListMonitorsOrder(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	var ids []string
	for _, name := range []string{"first", "second", "third"} {
		m := mustCreateMonitor(t, s, name, "http://1.1.1.1/"+name, 30)
		ids = append(ids, m.ID)
		time.Sleep(3 * time.Millisecond)
	}

	list, err := s.ListMonitors(ctx)
	if err != nil {
		t.Fatalf("ListMonitors() error = %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("ListMonitors() len = %d, want 3", len(list))
	}
	for i, want := range ids {
		if list[i].ID != want {
			t.Errorf("ListMonitors()[%d].ID = %s, want %s (created_at ASC)", i, list[i].ID, want)
		}
	}
}

func TestListChecksOrderLimitAndScope(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	m1 := mustCreateMonitor(t, s, "m1", "http://1.1.1.1/", 30)
	m2 := mustCreateMonitor(t, s, "m2", "http://1.1.1.1/", 30)

	// Monitor with no checks: empty, non-nil result.
	empty, err := s.ListChecks(ctx, m2.ID, 10)
	if err != nil {
		t.Fatalf("ListChecks(empty) error = %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Errorf("ListChecks(empty) = %#v, want empty non-nil slice", empty)
	}

	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	// Deliberately insert out of chronological order. Two checks share a
	// timestamp to verify the id DESC tie-breaker.
	type spec struct {
		at time.Time
		up bool
	}
	specs := []spec{
		{base.Add(3 * time.Second), true},
		{base.Add(1 * time.Second), false},
		{base.Add(4 * time.Second), true},
		{base.Add(2 * time.Second), true},
		{base.Add(4 * time.Second), false}, // same timestamp as the 4s check, higher id
	}
	var recorded []Check
	for i, sp := range specs {
		code := 200
		if !sp.up {
			code = 500
		}
		c := mustRecordCheck(t, s, Check{MonitorID: m1.ID, CheckedAt: sp.at, StatusCode: &code, LatencyMS: float64(10 + i), Up: sp.up})
		recorded = append(recorded, c)
	}
	// A check for another monitor must never leak into m1's list.
	mustRecordCheck(t, s, Check{MonitorID: m2.ID, CheckedAt: base.Add(99 * time.Second), StatusCode: intPtr(200), LatencyMS: 1, Up: true})

	all, err := s.ListChecks(ctx, m1.ID, 50)
	if err != nil {
		t.Fatalf("ListChecks() error = %v", err)
	}
	wantOrder := []int64{recorded[4].ID, recorded[2].ID, recorded[0].ID, recorded[3].ID, recorded[1].ID}
	if len(all) != len(wantOrder) {
		t.Fatalf("ListChecks() len = %d, want %d", len(all), len(wantOrder))
	}
	for i, wantID := range wantOrder {
		if all[i].ID != wantID {
			t.Errorf("ListChecks()[%d].ID = %d, want %d", i, all[i].ID, wantID)
		}
		if all[i].MonitorID != m1.ID {
			t.Errorf("ListChecks()[%d].MonitorID = %s, want %s", i, all[i].MonitorID, m1.ID)
		}
	}

	limited, err := s.ListChecks(ctx, m1.ID, 2)
	if err != nil {
		t.Fatalf("ListChecks(limit 2) error = %v", err)
	}
	if len(limited) != 2 || limited[0].ID != recorded[4].ID || limited[1].ID != recorded[2].ID {
		t.Errorf("ListChecks(limit 2) = %+v, want newest two checks", limited)
	}

	if _, err := s.ListChecks(ctx, uuid.NewString(), 10); !errors.Is(err, ErrNotFound) {
		t.Errorf("ListChecks(missing monitor) error = %v, want ErrNotFound", err)
	}
}

func TestMonitorSummaries(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	pending := mustCreateMonitor(t, s, "pending", "http://1.1.1.1/pending", 30)
	time.Sleep(3 * time.Millisecond)
	active := mustCreateMonitor(t, s, "active", "http://1.1.1.1/active", 30)

	pendingSum, err := s.GetMonitorSummary(ctx, pending.ID)
	if err != nil {
		t.Fatalf("GetMonitorSummary(pending) error = %v", err)
	}
	if pendingSum.LastCheck != nil {
		t.Errorf("pending LastCheck = %+v, want nil", pendingSum.LastCheck)
	}
	if pendingSum.RecentChecks == nil || len(pendingSum.RecentChecks) != 0 {
		t.Errorf("pending RecentChecks = %#v, want empty non-nil", pendingSum.RecentChecks)
	}
	if pendingSum.ChecksTotal != 0 || pendingSum.ChecksUp != 0 {
		t.Errorf("pending counts = %d/%d, want 0/0", pendingSum.ChecksUp, pendingSum.ChecksTotal)
	}

	// 130 checks: every third one down; latencies 1.0 .. 130.0 ms.
	base := time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	var wantUp int64
	var last Check
	for i := 0; i < 130; i++ {
		up := i%3 != 0
		if up {
			wantUp++
		}
		code := 200
		status := &code
		errText := ""
		if !up {
			code = 503
			errText = "service unavailable"
		}
		last = mustRecordCheck(t, s, Check{
			MonitorID:  active.ID,
			CheckedAt:  base.Add(time.Duration(i) * time.Second),
			StatusCode: status,
			LatencyMS:  float64(i + 1),
			Up:         up,
			Error:      errText,
		})
	}

	sum, err := s.GetMonitorSummary(ctx, active.ID)
	if err != nil {
		t.Fatalf("GetMonitorSummary(active) error = %v", err)
	}
	if sum.ChecksTotal != 130 || sum.ChecksUp != wantUp {
		t.Errorf("counts = %d/%d, want %d/130", sum.ChecksUp, sum.ChecksTotal, wantUp)
	}
	if sum.LastCheck == nil {
		t.Fatal("LastCheck = nil, want latest check")
	}
	if sum.LastCheck.ID != last.ID || !sum.LastCheck.CheckedAt.Equal(last.CheckedAt) || sum.LastCheck.Up != last.Up {
		t.Errorf("LastCheck = %+v, want %+v", *sum.LastCheck, last)
	}
	if len(sum.RecentChecks) != RecentChecksLimit {
		t.Fatalf("RecentChecks len = %d, want %d", len(sum.RecentChecks), RecentChecksLimit)
	}
	// Window is checks 10..129, oldest -> newest.
	for i, c := range sum.RecentChecks {
		wantTime := base.Add(time.Duration(10+i) * time.Second)
		if !c.CheckedAt.Equal(wantTime) {
			t.Fatalf("RecentChecks[%d].CheckedAt = %v, want %v", i, c.CheckedAt, wantTime)
		}
		if i > 0 && c.CheckedAt.Before(sum.RecentChecks[i-1].CheckedAt) {
			t.Fatalf("RecentChecks not oldest -> newest at index %d", i)
		}
	}
	if sum.RecentChecks[len(sum.RecentChecks)-1].ID != last.ID {
		t.Errorf("last recent check ID = %d, want %d", sum.RecentChecks[len(sum.RecentChecks)-1].ID, last.ID)
	}

	list, err := s.ListMonitorSummaries(ctx)
	if err != nil {
		t.Fatalf("ListMonitorSummaries() error = %v", err)
	}
	if len(list) != 2 || list[0].ID != pending.ID || list[1].ID != active.ID {
		t.Fatalf("ListMonitorSummaries order/len wrong: %d entries", len(list))
	}
	if list[0].LastCheck != nil || len(list[0].RecentChecks) != 0 {
		t.Errorf("list[0] should be pending with empty recent checks")
	}
	if list[1].LastCheck == nil || len(list[1].RecentChecks) != RecentChecksLimit {
		t.Errorf("list[1] summary incomplete")
	}

	if _, err := s.GetMonitorSummary(ctx, uuid.NewString()); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetMonitorSummary(missing) error = %v, want ErrNotFound", err)
	}
}

func TestStats(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)

	empty, err := s.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats(empty) error = %v", err)
	}
	if empty.TotalMonitors != 0 || empty.TotalChecks != 0 || empty.Up != 0 || empty.Down != 0 || empty.Pending != 0 {
		t.Errorf("Stats(empty) = %+v, want zero counts", empty)
	}
	if empty.AvgLatencyMS != nil || empty.LastCheckAt != nil {
		t.Errorf("Stats(empty) avg/last = %v/%v, want nil/nil", empty.AvgLatencyMS, empty.LastCheckAt)
	}

	t0 := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	upOnly := mustCreateMonitor(t, s, "up", "http://1.1.1.1/up", 30)
	downOnly := mustCreateMonitor(t, s, "down", "http://1.1.1.1/down", 30)
	pending := mustCreateMonitor(t, s, "pending", "http://1.1.1.1/pending", 30)
	flipped := mustCreateMonitor(t, s, "flipped", "http://1.1.1.1/flipped", 30)
	_ = pending

	mustRecordCheck(t, s, Check{MonitorID: upOnly.ID, CheckedAt: t0.Add(1 * time.Second), StatusCode: intPtr(200), LatencyMS: 10.0, Up: true})
	mustRecordCheck(t, s, Check{MonitorID: upOnly.ID, CheckedAt: t0.Add(5 * time.Second), StatusCode: intPtr(204), LatencyMS: 20.0, Up: true})

	mustRecordCheck(t, s, Check{MonitorID: downOnly.ID, CheckedAt: t0.Add(2 * time.Second), StatusCode: intPtr(503), LatencyMS: 30.0, Up: false})

	// flipped was up first and down last: latest state is down, totals include both.
	mustRecordCheck(t, s, Check{MonitorID: flipped.ID, CheckedAt: t0.Add(3 * time.Second), StatusCode: intPtr(200), LatencyMS: 40.0, Up: true})
	mustRecordCheck(t, s, Check{MonitorID: flipped.ID, CheckedAt: t0.Add(6 * time.Second), StatusCode: nil, LatencyMS: 10.0, Up: false, Error: "timeout"})

	st, err := s.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats() error = %v", err)
	}
	if st.TotalMonitors != 4 || st.Up != 1 || st.Down != 2 || st.Pending != 1 {
		t.Errorf("monitor counts = total %d up %d down %d pending %d, want 4/1/2/1", st.TotalMonitors, st.Up, st.Down, st.Pending)
	}
	if st.TotalChecks != 5 || st.UpChecks != 3 || st.DownChecks != 2 {
		t.Errorf("check counts = total %d up %d down %d, want 5/3/2", st.TotalChecks, st.UpChecks, st.DownChecks)
	}
	// Average of 10, 20, 30, 40, 10 = 110/5 = 22.0
	if st.AvgLatencyMS == nil || *st.AvgLatencyMS != 22.0 {
		t.Errorf("AvgLatencyMS = %v, want 22.0", st.AvgLatencyMS)
	}
	wantLast := t0.Add(6 * time.Second)
	if st.LastCheckAt == nil || !st.LastCheckAt.Equal(wantLast) {
		t.Errorf("LastCheckAt = %v, want %v", st.LastCheckAt, wantLast)
	}

	// Rounding check: add a single-latency scenario after deleting the others.
	for _, m := range []Monitor{upOnly, downOnly, flipped} {
		if err := s.DeleteMonitor(ctx, m.ID); err != nil {
			t.Fatalf("DeleteMonitor() error = %v", err)
		}
	}
	mustRecordCheck(t, s, Check{MonitorID: pending.ID, CheckedAt: t0.Add(7 * time.Second), LatencyMS: 1, Up: true})
	mustRecordCheck(t, s, Check{MonitorID: pending.ID, CheckedAt: t0.Add(8 * time.Second), LatencyMS: 2, Up: true})
	mustRecordCheck(t, s, Check{MonitorID: pending.ID, CheckedAt: t0.Add(9 * time.Second), LatencyMS: 2, Up: true}) // avg 1.666.. -> 1.7

	st2, err := s.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats() after delete error = %v", err)
	}
	if st2.TotalMonitors != 1 || st2.Up != 1 || st2.Down != 0 || st2.Pending != 0 {
		t.Errorf("stats after delete = %+v", st2)
	}
	if st2.TotalChecks != 3 || st2.UpChecks != 3 || st2.DownChecks != 0 {
		t.Errorf("check counts after delete = %d/%d/%d, want 3/3/0", st2.TotalChecks, st2.UpChecks, st2.DownChecks)
	}
	if st2.AvgLatencyMS == nil || *st2.AvgLatencyMS != 1.7 {
		t.Errorf("AvgLatencyMS = %v, want 1.7", st2.AvgLatencyMS)
	}
}

func TestSeedDemoIdempotentViaMeta(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(tempDir(t), "pulse.db")
	s := openTestStoreAt(t, path)

	if err := s.SeedDemo(ctx); err != nil {
		t.Fatalf("SeedDemo() error = %v", err)
	}
	want := []struct {
		name, url string
		interval  int
	}{
		{"HTTPBin status 200", "https://httpbin.org/status/200", 15},
		{"HTTPBin status 503", "https://httpbin.org/status/503", 20},
		{"HTTPBin delay 1s", "https://httpbin.org/delay/1", 20},
	}
	monitors, err := s.ListMonitors(ctx)
	if err != nil {
		t.Fatalf("ListMonitors() error = %v", err)
	}
	if len(monitors) != len(want) {
		t.Fatalf("seeded %d monitors, want %d", len(monitors), len(want))
	}
	for i, w := range want {
		m := monitors[i]
		if m.Name != w.name || m.URL != w.url || m.IntervalSeconds != w.interval {
			t.Errorf("monitor[%d] = %q %q %d, want %q %q %d", i, m.Name, m.URL, m.IntervalSeconds, w.name, w.url, w.interval)
		}
	}

	// No fake check history is seeded.
	var checks int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM checks`).Scan(&checks); err != nil {
		t.Fatalf("count checks: %v", err)
	}
	if checks != 0 {
		t.Errorf("seeded checks = %d, want 0", checks)
	}

	var marker string
	if err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'demo_seeded'`).Scan(&marker); err != nil {
		t.Fatalf("demo_seeded meta key missing: %v", err)
	}
	if marker == "" {
		t.Errorf("demo_seeded marker is empty")
	}

	// Second call is a no-op.
	if err := s.SeedDemo(ctx); err != nil {
		t.Fatalf("second SeedDemo() error = %v", err)
	}
	if list, _ := s.ListMonitors(ctx); len(list) != 3 {
		t.Errorf("after second SeedDemo len = %d, want 3", len(list))
	}

	// User deletes a demo monitor: it must never come back.
	if err := s.DeleteMonitor(ctx, monitors[1].ID); err != nil {
		t.Fatalf("DeleteMonitor() error = %v", err)
	}
	if err := s.SeedDemo(ctx); err != nil {
		t.Fatalf("SeedDemo() after delete error = %v", err)
	}
	if list, _ := s.ListMonitors(ctx); len(list) != 2 {
		t.Errorf("after delete + SeedDemo len = %d, want 2 (no reseed)", len(list))
	}
	if list, _ := s.ListMonitors(ctx); list[0].Name != "HTTPBin status 200" || list[1].Name != "HTTPBin delay 1s" {
		t.Errorf("unexpected remaining demo monitors: %q, %q", list[0].Name, list[1].Name)
	}

	// Restart: still no reseed.
	_ = s.Close()
	s2 := openTestStoreAt(t, path)
	if err := s2.SeedDemo(ctx); err != nil {
		t.Fatalf("SeedDemo() after reopen error = %v", err)
	}
	if list, _ := s2.ListMonitors(ctx); len(list) != 2 {
		t.Errorf("after reopen + SeedDemo len = %d, want 2", len(list))
	}
}

func TestPersistenceAndTimestampFormat(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(tempDir(t), "pulse.db")
	s := openTestStoreAt(t, path)

	m := mustCreateMonitor(t, s, "persisted", "https://example.com/", 60)
	checkedAt := time.Date(2026, 7, 8, 9, 10, 11, 987654321, time.FixedZone("x", 3600))
	rec := mustRecordCheck(t, s, Check{MonitorID: m.ID, CheckedAt: checkedAt, StatusCode: intPtr(301), LatencyMS: 99.96, Up: true})

	if got, want := rec.LatencyMS, 100.0; got != want {
		t.Errorf("latency rounding = %v, want %v", got, want)
	}
	if !rec.CheckedAt.Equal(checkedAt.Truncate(time.Millisecond)) {
		t.Errorf("CheckedAt = %v, want %v", rec.CheckedAt, checkedAt.Truncate(time.Millisecond))
	}
	if rec.CheckedAt.Location() != time.UTC {
		t.Errorf("CheckedAt location = %v, want UTC", rec.CheckedAt.Location())
	}

	// Raw storage format is fixed-width UTC text with millisecond precision.
	layout := regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)
	var rawMonitorTS, rawCheckTS string
	if err := s.db.QueryRow(`SELECT created_at, updated_at FROM monitors WHERE id = ?`, m.ID).Scan(&rawMonitorTS, &rawCheckTS); err != nil {
		t.Fatalf("read raw monitor timestamps: %v", err)
	}
	for _, raw := range []string{rawMonitorTS, rawCheckTS} {
		if !layout.MatchString(raw) {
			t.Errorf("raw timestamp %q does not match fixed-width layout", raw)
		}
	}
	if err := s.db.QueryRow(`SELECT checked_at FROM checks WHERE id = ?`, rec.ID).Scan(&rawCheckTS); err != nil {
		t.Fatalf("read raw checked_at: %v", err)
	}
	if rawCheckTS != "2026-07-08T08:10:11.987Z" {
		t.Errorf("raw checked_at = %q, want 2026-07-08T08:10:11.987Z", rawCheckTS)
	}

	before, err := s.GetMonitorSummary(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMonitorSummary() error = %v", err)
	}

	if err := s.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	s2, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("reopen Open() error = %v", err)
	}
	t.Cleanup(func() { _ = s2.Close() })

	after, err := s2.GetMonitorSummary(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMonitorSummary() after reopen error = %v", err)
	}
	if after.Name != before.Name || !after.CreatedAt.Equal(before.CreatedAt) || after.ChecksTotal != 1 || after.ChecksUp != 1 {
		t.Errorf("summary changed across reopen: before %+v after %+v", before, after)
	}
	if after.LastCheck == nil || after.LastCheck.ID != rec.ID || !after.LastCheck.CheckedAt.Equal(rec.CheckedAt) || *after.LastCheck.StatusCode != 301 {
		t.Errorf("last check after reopen = %+v", after.LastCheck)
	}

	// New checks still record cleanly after reopen.
	if _, err := s2.RecordCheck(ctx, Check{MonitorID: m.ID, Up: false, LatencyMS: 1}); err != nil {
		t.Fatalf("RecordCheck() after reopen error = %v", err)
	}
}

func TestOpenInvalidPath(t *testing.T) {
	if _, err := Open(context.Background(), "   "); err == nil {
		t.Error("Open(blank path) error = nil, want error")
	}

	// A directory path cannot be opened as a SQLite database.
	dir := tempDir(t)
	if s, err := Open(context.Background(), dir); err == nil {
		_ = s.Close()
		t.Errorf("Open(directory %q) error = nil, want error", dir)
	}
}
