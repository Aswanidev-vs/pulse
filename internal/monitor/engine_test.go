package monitor

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"pulse/internal/metrics"
	"pulse/internal/storage"
)

const longIntervalSeconds = 3600 // keeps cron from re-firing during most tests

// tempDir creates a temporary directory whose cleanup retries briefly to
// tolerate Windows delete-pending semantics after SQLite closes its files.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "pulse-engine-test-")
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

func newEngineTestStore(t *testing.T) *storage.Store {
	t.Helper()
	s, err := storage.Open(context.Background(), filepath.Join(tempDir(t), "pulse.db"))
	if err != nil {
		t.Fatalf("storage.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func newTestEngine(t *testing.T, store *storage.Store, m *metrics.Metrics) *Engine {
	t.Helper()
	eng, err := New(EngineConfig{
		Store:               store,
		Metrics:             m,
		Timeout:             3 * time.Second,
		AllowPrivateTargets: true, // tests probe httptest servers on loopback
		Logger:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("monitor.New() error = %v", err)
	}
	return eng
}

func scrapeMetrics(m *metrics.Metrics) string {
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	return rec.Body.String()
}

func hasSample(body, sample string) bool {
	for _, line := range strings.Split(body, "\n") {
		if line == sample {
			return true
		}
	}
	return false
}

func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, what)
}

func checkCount(t *testing.T, store *storage.Store, monitorID string) int {
	t.Helper()
	checks, err := store.ListChecks(context.Background(), monitorID, 200)
	if err != nil {
		t.Fatalf("ListChecks(%s) error = %v", monitorID, err)
	}
	return len(checks)
}

func (e *Engine) isChecking(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.running[id]
	return ok
}

func (e *Engine) entryCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.entries)
}

func stopEngine(t *testing.T, eng *Engine) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := eng.Stop(ctx); err != nil {
		t.Fatalf("Engine.Stop() error = %v", err)
	}
}

func TestEngineStartRecordsChecksAndMetrics(t *testing.T) {
	ctx := context.Background()
	store := newEngineTestStore(t)
	m := metrics.New()

	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer upSrv.Close()
	downSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer downSrv.Close()

	upMon, err := store.CreateMonitor(ctx, "up", upSrv.URL+"/health", longIntervalSeconds)
	if err != nil {
		t.Fatalf("CreateMonitor(up) error = %v", err)
	}
	downMon, err := store.CreateMonitor(ctx, "down", downSrv.URL+"/health", longIntervalSeconds)
	if err != nil {
		t.Fatalf("CreateMonitor(down) error = %v", err)
	}

	eng := newTestEngine(t, store, m)
	if err := eng.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })

	waitFor(t, 3*time.Second, "both monitors to be checked", func() bool {
		return checkCount(t, store, upMon.ID) == 1 && checkCount(t, store, downMon.ID) == 1 && !eng.isChecking(upMon.ID) && !eng.isChecking(downMon.ID)
	})

	upChecks, _ := store.ListChecks(ctx, upMon.ID, 10)
	up := upChecks[0]
	if !up.Up || up.StatusCode == nil || *up.StatusCode != 200 || up.Error != "" || up.LatencyMS <= 0 || up.MonitorID != upMon.ID {
		t.Errorf("up check = %+v, want up 200 with latency > 0 and no error", up)
	}

	downChecks, _ := store.ListChecks(ctx, downMon.ID, 10)
	down := downChecks[0]
	if down.Up || down.StatusCode == nil || *down.StatusCode != 503 || down.Error != "" || down.LatencyMS <= 0 || down.MonitorID != downMon.ID {
		t.Errorf("down check = %+v, want down 503 with latency > 0 and no error", down)
	}

	// After recording, check metrics and aggregate gauges must be refreshed.
	waitFor(t, 2*time.Second, "metrics to reflect both checks", func() bool {
		body := scrapeMetrics(m)
		return hasSample(body, `pulse_uptime_checks_total{result="up"} 1`) &&
			hasSample(body, `pulse_uptime_checks_total{result="down"} 1`) &&
			hasSample(body, `pulse_uptime_check_failures_total 1`) &&
			hasSample(body, `pulse_uptime_check_duration_seconds_count 2`) &&
			hasSample(body, `pulse_monitor_up 1`) &&
			hasSample(body, `pulse_monitors_total 2`)
	})

	stopEngine(t, eng)
}

func TestEngineOverlappingChecksPrevented(t *testing.T) {
	ctx := context.Background()
	store := newEngineTestStore(t)
	m := metrics.New()

	var current, maxConcurrent atomic.Int32
	entered := make(chan struct{}, 16)
	release := make(chan struct{}, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := current.Add(1)
		for {
			prev := maxConcurrent.Load()
			if n <= prev || maxConcurrent.CompareAndSwap(prev, n) {
				break
			}
		}
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
		current.Add(-1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	mon, err := store.CreateMonitor(ctx, "blocking", srv.URL, longIntervalSeconds)
	if err != nil {
		t.Fatalf("CreateMonitor() error = %v", err)
	}

	eng := newTestEngine(t, store, m)
	if err := eng.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })

	// Schedule triggers an immediate check that blocks in the handler.
	if err := eng.Schedule(ctx, mon); err != nil {
		t.Fatalf("Schedule() error = %v", err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("immediate check never reached the server")
	}

	// Overlapping triggers: direct cron-style ticks and a reschedule (which
	// also triggers immediately) must all be skipped while the check runs.
	for i := 0; i < 3; i++ {
		eng.trigger(mon.ID)
	}
	if err := eng.Schedule(ctx, mon); err != nil {
		t.Fatalf("reschedule error = %v", err)
	}
	time.Sleep(100 * time.Millisecond)

	if got := maxConcurrent.Load(); got != 1 {
		t.Fatalf("max concurrent checks = %d, want 1", got)
	}
	if cc := checkCount(t, store, mon.ID); cc != 0 {
		t.Fatalf("checks recorded while handler still blocking = %d, want 0", cc)
	}
	select {
	case <-entered:
		t.Fatal("an overlapping check reached the server")
	default:
	}

	// Release the first check; it records one result.
	release <- struct{}{}
	waitFor(t, 2*time.Second, "first check to be recorded", func() bool {
		return checkCount(t, store, mon.ID) == 1 && !eng.isChecking(mon.ID)
	})

	// A new trigger after completion runs normally.
	eng.trigger(mon.ID)
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("second check never reached the server")
	}
	release <- struct{}{}
	waitFor(t, 2*time.Second, "second check to be recorded", func() bool {
		return checkCount(t, store, mon.ID) == 2 && !eng.isChecking(mon.ID)
	})

	if got := maxConcurrent.Load(); got != 1 {
		t.Errorf("max concurrent checks = %d, want 1", got)
	}
	stopEngine(t, eng)
}

func TestEngineStopWaitsForInFlightCheck(t *testing.T) {
	ctx := context.Background()
	store := newEngineTestStore(t)
	m := metrics.New()

	var current atomic.Int32
	entered := make(chan struct{}, 1)
	release := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
			return
		}
		current.Add(-1)
	}))
	defer srv.Close()

	mon, err := store.CreateMonitor(ctx, "slow", srv.URL, longIntervalSeconds)
	if err != nil {
		t.Fatalf("CreateMonitor() error = %v", err)
	}

	eng := newTestEngine(t, store, m)
	if err := eng.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("immediate check never reached the server")
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stopDone := make(chan error, 1)
	go func() { stopDone <- eng.Stop(stopCtx) }()

	// Stop must still be waiting while the check is blocked.
	select {
	case err := <-stopDone:
		t.Fatalf("Stop() returned %v while a check was still in flight", err)
	case <-time.After(150 * time.Millisecond):
	}
	if !eng.isChecking(mon.ID) {
		t.Fatal("in-flight check disappeared while Stop was waiting")
	}

	// After Stop was requested, new triggers are refused.
	eng.trigger(mon.ID)

	// Let the in-flight check finish; its context must not have been canceled
	// by Stop, so it completes with 200 and is recorded.
	release <- struct{}{}
	select {
	case err := <-stopDone:
		if err != nil {
			t.Fatalf("Stop() error = %v, want nil", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Stop() did not return after the in-flight check finished")
	}

	if got := current.Load(); got != 0 {
		t.Errorf("handler still active after Stop returned (current = %d)", got)
	}
	checks, err := store.ListChecks(ctx, mon.ID, 10)
	if err != nil {
		t.Fatalf("ListChecks() error = %v", err)
	}
	if len(checks) != 1 {
		t.Fatalf("recorded checks after Stop = %d, want 1", len(checks))
	}
	if !checks[0].Up || checks[0].StatusCode == nil || *checks[0].StatusCode != 200 {
		t.Errorf("in-flight check recorded as %+v, want up 200 (must not be canceled by Stop)", checks[0])
	}

	// Gauge refresh after the recorded check completed before Stop returned.
	body := scrapeMetrics(m)
	if !hasSample(body, `pulse_uptime_checks_total{result="up"} 1`) || !hasSample(body, `pulse_monitor_up 1`) || !hasSample(body, `pulse_monitors_total 1`) {
		t.Errorf("metrics missing expected samples after Stop:\n%s", body)
	}

	// Calling Stop again is harmless.
	stopEngine(t, eng)
}

func TestEngineScheduleImmediateAndUnschedule(t *testing.T) {
	ctx := context.Background()
	store := newEngineTestStore(t)
	m := metrics.New()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	eng := newTestEngine(t, store, m)
	if err := eng.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	t.Cleanup(func() { _ = eng.Stop(context.Background()) })

	if body := scrapeMetrics(m); !hasSample(body, "pulse_monitors_total 0") || !hasSample(body, "pulse_monitor_up 0") {
		t.Errorf("gauges after starting with no monitors should be zero:\n%s", body)
	}

	mon, err := store.CreateMonitor(ctx, "fast", srv.URL, 1) // 1s cron schedule
	if err != nil {
		t.Fatalf("CreateMonitor() error = %v", err)
	}

	// Schedule triggers an immediate check, well before the first 1s tick.
	if err := eng.Schedule(ctx, mon); err != nil {
		t.Fatalf("Schedule() error = %v", err)
	}
	waitFor(t, 700*time.Millisecond, "immediate check after Schedule", func() bool {
		return checkCount(t, store, mon.ID) == 1 && !eng.isChecking(mon.ID)
	})
	if got := eng.entryCount(); got != 1 {
		t.Fatalf("cron entries after Schedule = %d, want 1", got)
	}
	waitFor(t, 2*time.Second, "gauges after Schedule + check", func() bool {
		body := scrapeMetrics(m)
		return hasSample(body, "pulse_monitors_total 1") && hasSample(body, "pulse_monitor_up 1")
	})

	// Unschedule before the first tick: no further checks may be recorded.
	if err := eng.Unschedule(ctx, mon.ID); err != nil {
		t.Fatalf("Unschedule() error = %v", err)
	}
	if got := eng.entryCount(); got != 0 {
		t.Errorf("cron entries after Unschedule = %d, want 0", got)
	}
	before := checkCount(t, store, mon.ID)
	if before != 1 {
		t.Fatalf("checks before waiting = %d, want 1", before)
	}
	time.Sleep(1600 * time.Millisecond) // longer than the 1s interval
	if after := checkCount(t, store, mon.ID); after != before {
		t.Errorf("checks after Unschedule = %d, want %d (unscheduled monitor kept running)", after, before)
	}
	stopEngine(t, eng)
}

func TestEngineDropsCheckForMonitorDeletedMidFlight(t *testing.T) {
	ctx := context.Background()
	store := newEngineTestStore(t)
	m := metrics.New()

	entered := make(chan struct{}, 1)
	release := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-release:
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	mon, err := store.CreateMonitor(ctx, "doomed", srv.URL, longIntervalSeconds)
	if err != nil {
		t.Fatalf("CreateMonitor() error = %v", err)
	}

	eng := newTestEngine(t, store, m)
	if err := eng.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}

	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("check never reached the server")
	}

	// Delete the monitor while its check is in flight, mirroring DELETE /api/monitors/{id}.
	if err := store.DeleteMonitor(ctx, mon.ID); err != nil {
		t.Fatalf("DeleteMonitor() error = %v", err)
	}
	if err := eng.Unschedule(ctx, mon.ID); err != nil {
		t.Fatalf("Unschedule() error = %v", err)
	}
	release <- struct{}{}

	waitFor(t, 2*time.Second, "in-flight check to finish", func() bool { return !eng.isChecking(mon.ID) })
	stopEngine(t, eng)

	// The result was silently dropped: no rows, no check counters advanced, gauges reflect the deletion.
	body := scrapeMetrics(m)
	for _, sample := range []string{
		`pulse_uptime_checks_total{result="up"} 0`,
		`pulse_uptime_checks_total{result="down"} 0`,
		`pulse_uptime_check_failures_total 0`,
		`pulse_uptime_check_duration_seconds_count 0`,
		`pulse_monitors_total 0`,
		`pulse_monitor_up 0`,
	} {
		if !hasSample(body, sample) {
			t.Errorf("dropped check affected metrics: missing %q in:\n%s", sample, body)
		}
	}
}

func TestEngineConstructionAndLifecycleErrors(t *testing.T) {
	ctx := context.Background()
	store := newEngineTestStore(t)

	if _, err := New(EngineConfig{}); err == nil {
		t.Error("New() without a store error = nil, want error")
	}

	eng := newTestEngine(t, store, nil) // nil metrics disables metric updates
	if err := eng.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if err := eng.Start(ctx); !errors.Is(err, ErrEngineStarted) {
		t.Errorf("second Start() error = %v, want ErrEngineStarted", err)
	}
	if err := eng.Schedule(ctx, storage.Monitor{ID: "x", IntervalSeconds: 0}); err == nil {
		t.Error("Schedule() with interval 0 error = nil, want error")
	}
	stopEngine(t, eng)

	if err := eng.Schedule(ctx, storage.Monitor{ID: "x", IntervalSeconds: 30}); !errors.Is(err, ErrEngineStopped) {
		t.Errorf("Schedule() after Stop error = %v, want ErrEngineStopped", err)
	}
	if err := eng.Start(ctx); !errors.Is(err, ErrEngineStopped) {
		t.Errorf("Start() after Stop error = %v, want ErrEngineStopped", err)
	}
	// Unschedule is harmless for unknown IDs and after Stop.
	if err := eng.Unschedule(ctx, "unknown"); err != nil {
		t.Errorf("Unschedule(unknown) error = %v, want nil", err)
	}
}

func TestEngineStopHonorsCanceledContext(t *testing.T) {
	ctx := context.Background()
	store := newEngineTestStore(t)
	entered := make(chan struct{}, 1)
	release := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-release:
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	mon, err := store.CreateMonitor(ctx, "stuck", srv.URL, longIntervalSeconds)
	if err != nil {
		t.Fatalf("CreateMonitor() error = %v", err)
	}
	eng := newTestEngine(t, store, nil)
	if err := eng.Start(ctx); err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("check never reached the server")
	}

	// A Stop context that expires before the in-flight check finishes returns
	// the context error instead of blocking forever.
	stopCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := eng.Stop(stopCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Stop(short ctx) error = %v, want context.DeadlineExceeded", err)
	}

	// The check was not canceled by Stop; once the handler answers, its result
	// is recorded and a second Stop completes cleanly.
	release <- struct{}{}
	longCtx, cancelLong := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelLong()
	if err := eng.Stop(longCtx); err != nil {
		t.Errorf("second Stop() error = %v, wait nil", err)
	}
	checks, err := store.ListChecks(ctx, mon.ID, 10)
	if err != nil {
		t.Fatalf("ListChecks() error = %v", err)
	}
	if len(checks) != 1 || !checks[0].Up {
		t.Errorf("checks after delayed Stop = %+v, want one UP check", checks)
	}
}
