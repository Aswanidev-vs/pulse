package monitor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"pulse/internal/metrics"
	"pulse/internal/storage"
)

const (
	// dbOpTimeout bounds the short-lived database operations the engine
	// performs around a check (loading the monitor, recording the result,
	// refreshing aggregate gauges).
	dbOpTimeout = 3 * time.Second
	// defaultEngineTimeout applies when EngineConfig.Timeout is not set.
	defaultEngineTimeout = 5 * time.Second
)

var (
	// ErrEngineStopped is returned when Schedule or Start is called after Stop.
	ErrEngineStopped = errors.New("monitor: engine is stopped")
	// ErrEngineStarted is returned when Start is called more than once.
	ErrEngineStarted = errors.New("monitor: engine already started")
)

// EngineConfig configures the monitoring Engine.
type EngineConfig struct {
	// Store is the persistence layer the engine reads monitors from and
	// records checks into. Required.
	Store *storage.Store
	// Metrics receives check observations and aggregate gauge updates.
	// Optional; nil disables metric updates.
	Metrics *metrics.Metrics
	// Logger receives structured engine logs. nil uses slog.Default().
	Logger *slog.Logger
	// Timeout bounds each HTTP check. Zero defaults to 5s.
	Timeout time.Duration
	// AllowPrivateTargets disables destination restrictions so tests can
	// monitor httptest servers on loopback. Production wiring must leave it
	// false; there is deliberately no environment variable for it.
	AllowPrivateTargets bool
	// LookupIP overrides DNS resolution for validation and dialing (tests only).
	LookupIP LookupIPFunc
}

// Engine schedules one cron entry per monitor and runs immediate plus
// periodic HTTP checks. At most one check per monitor runs at any time.
type Engine struct {
	store   *storage.Store
	checker *Checker
	metrics *metrics.Metrics
	logger  *slog.Logger
	cron    *cron.Cron
	timeout time.Duration

	mu      sync.Mutex
	entries map[string]cron.EntryID
	running map[string]struct{}
	started bool
	stopped bool

	// inflight tracks check goroutines. Add is only called while holding mu
	// with stopped == false; Stop sets stopped under mu before Wait, so no
	// Add can race with Wait.
	inflight sync.WaitGroup

	// gaugeMu serializes Stats reads with gauge writes so a slower refresh
	// can never overwrite a newer snapshot.
	gaugeMu sync.Mutex
}

// New builds an Engine. Call Start to load and schedule persisted monitors.
func New(cfg EngineConfig) (*Engine, error) {
	if cfg.Store == nil {
		return nil, errors.New("monitor: engine requires a store")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultEngineTimeout
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	validator := &Validator{
		AllowPrivate: cfg.AllowPrivateTargets,
		LookupIP:     cfg.LookupIP,
	}
	checker := NewChecker(timeout, validator)

	e := &Engine{
		store:   cfg.Store,
		checker: checker,
		metrics: cfg.Metrics,
		logger:  logger,
		timeout: timeout,
		entries: make(map[string]cron.EntryID),
		running: make(map[string]struct{}),
	}
	cronLog := cronLogger{logger: logger}
	e.cron = cron.New(
		cron.WithLocation(time.UTC),
		cron.WithLogger(cronLog),
		cron.WithChain(cron.Recover(cronLog)),
	)
	return e, nil
}

// Start loads every persisted monitor, schedules it and triggers an immediate
// check for each one. It returns an error if monitors cannot be loaded or
// scheduled; the engine is left untouched in that case.
func (e *Engine) Start(ctx context.Context) error {
	monitors, err := e.store.ListMonitors(ctx)
	if err != nil {
		return fmt.Errorf("monitor: load monitors: %w", err)
	}

	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		return ErrEngineStopped
	}
	if e.started {
		e.mu.Unlock()
		return ErrEngineStarted
	}
	ids := make([]string, 0, len(monitors))
	for _, m := range monitors {
		if err := e.scheduleLocked(m); err != nil {
			for _, id := range ids {
				if entryID, ok := e.entries[id]; ok {
					e.cron.Remove(entryID)
					delete(e.entries, id)
				}
			}
			e.mu.Unlock()
			return err
		}
		ids = append(ids, m.ID)
	}
	e.started = true
	e.cron.Start()
	e.mu.Unlock()

	e.logger.Info("monitoring engine started", "monitors", len(ids))
	for _, id := range ids {
		e.trigger(id)
	}
	e.refreshGauges(ctx)
	return nil
}

// Schedule adds or replaces the cron entry for m and immediately triggers a
// check (skipped if a check for the same monitor is already running). It is
// safe to call before or after Start.
func (e *Engine) Schedule(ctx context.Context, m storage.Monitor) error {
	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		return ErrEngineStopped
	}
	err := e.scheduleLocked(m)
	e.mu.Unlock()
	if err != nil {
		return err
	}
	e.trigger(m.ID)
	e.refreshGauges(ctx)
	return nil
}

// scheduleLocked replaces any existing cron entry for m. Caller holds e.mu.
func (e *Engine) scheduleLocked(m storage.Monitor) error {
	if m.IntervalSeconds < 1 {
		return fmt.Errorf("monitor: invalid interval %ds for monitor %s", m.IntervalSeconds, m.ID)
	}
	if m.ID == "" {
		return errors.New("monitor: monitor id is required")
	}
	if entryID, ok := e.entries[m.ID]; ok {
		e.cron.Remove(entryID)
		delete(e.entries, m.ID)
	}
	id := m.ID
	entryID, err := e.cron.AddFunc(fmt.Sprintf("@every %ds", m.IntervalSeconds), func() {
		e.trigger(id)
	})
	if err != nil {
		return fmt.Errorf("monitor: schedule monitor %s: %w", m.ID, err)
	}
	e.entries[id] = entryID
	return nil
}

// Unschedule removes the cron entry for a monitor, if any, and refreshes the
// aggregate gauges. An already-running check is not canceled; if its monitor
// was deleted, its result is dropped when recording.
func (e *Engine) Unschedule(ctx context.Context, id string) error {
	e.mu.Lock()
	if entryID, ok := e.entries[id]; ok {
		e.cron.Remove(entryID)
		delete(e.entries, id)
	}
	e.mu.Unlock()
	e.refreshGauges(ctx)
	return nil
}

// Stop stops the cron scheduler, then waits for every in-flight check to
// finish or for ctx to expire. Checks in flight are never canceled: their
// results are still recorded so a deploy or restart does not fabricate DOWN
// results. Shutdown latency is bounded by the per-check timeout.
func (e *Engine) Stop(ctx context.Context) error {
	e.mu.Lock()
	alreadyStopped := e.stopped
	started := e.started
	e.stopped = true
	e.mu.Unlock()

	if !alreadyStopped {
		cronCtx := e.cron.Stop()
		if started {
			select {
			case <-cronCtx.Done():
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}

	done := make(chan struct{})
	go func() {
		e.inflight.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	default:
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// trigger starts a check goroutine for the monitor unless the engine is
// stopped or a check for the same monitor is already running.
func (e *Engine) trigger(id string) {
	e.mu.Lock()
	if e.stopped {
		e.mu.Unlock()
		return
	}
	if _, busy := e.running[id]; busy {
		e.mu.Unlock()
		e.logger.Debug("skipping overlapping check", "monitor_id", id)
		return
	}
	e.running[id] = struct{}{}
	e.inflight.Add(1)
	e.mu.Unlock()

	go func() {
		defer e.inflight.Done()
		defer func() {
			if r := recover(); r != nil {
				e.logger.Error("panic during monitor check",
					"monitor_id", id,
					"panic", fmt.Sprint(r),
					"stack", string(debug.Stack()),
				)
			}
		}()
		defer e.finishCheck(id)
		e.executeCheck(id)
	}()
}

func (e *Engine) finishCheck(id string) {
	e.mu.Lock()
	delete(e.running, id)
	e.mu.Unlock()
}

// executeCheck loads the monitor, probes it and records the result.
func (e *Engine) executeCheck(id string) {
	loadCtx, cancelLoad := context.WithTimeout(context.Background(), dbOpTimeout)
	m, err := e.store.GetMonitor(loadCtx, id)
	cancelLoad()
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return // deleted before the check started
		}
		e.logger.Error("failed to load monitor for check", "monitor_id", id, "error", err)
		return
	}

	// The check uses its own timeout context rooted at Background: Stop never
	// cancels in-flight checks, so a completed probe is always recorded.
	checkCtx, cancelCheck := context.WithTimeout(context.Background(), e.timeout)
	result := e.checker.Check(checkCtx, m.URL)
	cancelCheck()

	// Record with a separate short-lived context so the check context's
	// deadline can never discard a result that was already measured.
	recordCtx, cancelRecord := context.WithTimeout(context.Background(), dbOpTimeout)
	_, err = e.store.RecordCheck(recordCtx, storage.Check{
		MonitorID:  m.ID,
		CheckedAt:  result.CheckedAt,
		StatusCode: result.StatusCode,
		LatencyMS:  result.LatencyMS,
		Up:         result.Up,
		Error:      result.Error,
	})
	cancelRecord()

	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			return // monitor deleted mid-flight: drop silently
		}
		e.logger.Error("failed to record check", "monitor_id", id, "error", err)
		e.observeCheck(result)
		return
	}

	e.observeCheck(result)
	e.refreshGauges(context.Background())
}

// observeCheck updates the check counters and histograms.
func (e *Engine) observeCheck(result CheckResult) {
	if e.metrics == nil {
		return
	}
	e.metrics.ObserveCheck(result.Up, time.Duration(result.LatencyMS*float64(time.Millisecond)))
}

// refreshGauges recomputes pulse_monitor_up and pulse_monitors_total from
// storage. Gauge writes are serialized with their Stats reads.
func (e *Engine) refreshGauges(ctx context.Context) {
	if e.metrics == nil {
		return
	}
	base := context.Background()
	if ctx != nil {
		base = context.WithoutCancel(ctx)
	}
	statsCtx, cancel := context.WithTimeout(base, dbOpTimeout)
	defer cancel()

	e.gaugeMu.Lock()
	defer e.gaugeMu.Unlock()

	stats, err := e.store.Stats(statsCtx)
	if err != nil {
		e.logger.Warn("failed to refresh monitor gauges", "error", err)
		return
	}
	e.metrics.SetMonitorGauges(stats.Up, stats.TotalMonitors)
}

// cronLogger adapts slog to robfig/cron's Logger interface. Routine cron
// chatter (start, schedule, wake, run) is logged at debug level; errors are
// logged at error level.
type cronLogger struct {
	logger *slog.Logger
}

func (l cronLogger) Info(msg string, kv ...any) {
	l.logger.Debug("cron: "+msg, kv...)
}

func (l cronLogger) Error(err error, msg string, kv ...any) {
	l.logger.Error("cron: "+msg, append([]any{"error", err}, kv...)...)
}
