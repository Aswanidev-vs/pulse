package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"pulse/internal/config"
	"pulse/internal/metrics"
	"pulse/internal/storage"
)

// syncBuffer is a goroutine-safe log sink for assertions on slog output.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// schedulerStub records Schedule/Unschedule calls and can be configured to fail.
type schedulerStub struct {
	mu          sync.Mutex
	scheduled   []storage.Monitor
	unscheduled []string
	err         error
}

func (s *schedulerStub) Schedule(_ context.Context, m storage.Monitor) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.scheduled = append(s.scheduled, m)
	return s.err
}

func (s *schedulerStub) Unschedule(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unscheduled = append(s.unscheduled, id)
	return s.err
}

func (s *schedulerStub) Scheduled() []storage.Monitor {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]storage.Monitor(nil), s.scheduled...)
}

func (s *schedulerStub) Unscheduled() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.unscheduled...)
}

type envOptions struct {
	nilScheduler bool
	schedulerErr error
	config       config.Config
	version      string
}

type testEnv struct {
	t         *testing.T
	handler   http.Handler
	store     *storage.Store
	scheduler *schedulerStub
	metrics   *metrics.Metrics
	logs      *syncBuffer
}

// tempDir creates a temporary directory whose cleanup retries briefly to
// tolerate Windows delete-pending semantics after SQLite closes its files.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "pulse-api-test-")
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

func newTestEnv(t *testing.T) *testEnv {
	return newTestEnvWith(t, envOptions{})
}

func newTestEnvWith(t *testing.T, opts envOptions) *testEnv {
	t.Helper()
	store, err := storage.Open(context.Background(), filepath.Join(tempDir(t), "pulse.db"))
	if err != nil {
		t.Fatalf("storage.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	m := metrics.New()
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	var sched Scheduler
	var stub *schedulerStub
	if !opts.nilScheduler {
		stub = &schedulerStub{err: opts.schedulerErr}
		sched = stub
	}

	cfg := opts.config
	if cfg == (config.Config{}) {
		cfg = config.Config{DefaultIntervalSeconds: 30, MinIntervalSeconds: 5, MaxIntervalSeconds: 86400}
	}
	version := opts.version
	if version == "" {
		version = "dev"
	}

	h := New(Deps{
		Store:     store,
		Scheduler: sched,
		Metrics:   m,
		Logger:    logger,
		Version:   version,
		Config:    cfg,
	})
	return &testEnv{t: t, handler: h, store: store, scheduler: stub, metrics: m, logs: logs}
}

func (e *testEnv) do(method, path, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	return e.doWithType(method, path, body, "application/json")
}

func (e *testEnv) doWithType(method, path, body, contentType string) *httptest.ResponseRecorder {
	e.t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func decodeJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response body %q: %v", rec.Body.String(), err)
	}
	return out
}

func decodeObject(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response object %q: %v", rec.Body.String(), err)
	}
	return out
}

type apiErrorBody struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields"`
}

func requireAPIError(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) apiErrorBody {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d (body: %s)", rec.Code, wantStatus, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	var env struct {
		Error apiErrorBody `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode error envelope %q: %v", rec.Body.String(), err)
	}
	if env.Error.Code != wantCode {
		t.Errorf("error.code = %q, want %q (body: %s)", env.Error.Code, wantCode, rec.Body.String())
	}
	if env.Error.Message == "" {
		t.Errorf("error.message is empty")
	}
	return env.Error
}

func validPayload(name, url string, interval any) string {
	payload := map[string]any{"name": name, "url": url}
	if interval != nil {
		payload["interval_seconds"] = interval
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

func (e *testEnv) createMonitor(name, url string, interval any) MonitorView {
	e.t.Helper()
	rec := e.do(http.MethodPost, "/api/monitors", validPayload(name, url, interval))
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("POST /api/monitors status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
	return decodeJSON[MonitorView](e.t, rec)
}

func (e *testEnv) recordCheck(monitorID string, checkedAt time.Time, statusCode *int, latency float64, up bool, errText string) storage.Check {
	e.t.Helper()
	c, err := e.store.RecordCheck(context.Background(), storage.Check{
		MonitorID:  monitorID,
		CheckedAt:  checkedAt,
		StatusCode: statusCode,
		LatencyMS:  latency,
		Up:         up,
		Error:      errText,
	})
	if err != nil {
		e.t.Fatalf("RecordCheck() error = %v", err)
	}
	return c
}

func intp(v int) *int { return &v }

var timestampPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

// parseRFC3339 asserts that s is a UTC RFC3339 timestamp with millisecond
// precision (the format every Pulse API timestamp uses).
func parseRFC3339(t *testing.T, s string) time.Time {
	t.Helper()
	if !timestampPattern.MatchString(s) {
		t.Errorf("timestamp %q is not fixed-width UTC RFC3339 with milliseconds", s)
	}
	parsed, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatalf("timestamp %q is not valid RFC3339: %v", s, err)
	}
	if parsed.Location() != time.UTC {
		t.Errorf("timestamp %q is not UTC", s)
	}
	return parsed
}

const wantCSP = "default-src 'self'; style-src 'self' https://fonts.googleapis.com; font-src https://fonts.gstatic.com; img-src 'self' data:; script-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

func assertSecurityHeaders(t *testing.T, h http.Header) {
	t.Helper()
	if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if got := h.Get("X-Frame-Options"); got != "DENY" {
		t.Errorf("X-Frame-Options = %q, want DENY", got)
	}
	if got := h.Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", got)
	}
	if got := h.Get("Content-Security-Policy"); got != wantCSP {
		t.Errorf("Content-Security-Policy = %q, want %q", got, wantCSP)
	}
}

func TestStaticAssetsAndSecurityHeaders(t *testing.T) {
	env := newTestEnv(t)

	// "/" serves index.html from the embedded web.Files.
	rec := env.do(http.MethodGet, "/", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("GET / Content-Type = %q, want text/html", ct)
	}
	if rec.Body.Len() == 0 {
		t.Errorf("GET / returned an empty body")
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("GET / Cache-Control = %q, want no-cache", cc)
	}
	assertSecurityHeaders(t, rec.Header())

	for _, asset := range []struct {
		path        string
		contentType string
	}{
		{"/index.html", ""}, // FileServer redirects /index.html to ./
		{"/favicon.svg", "image/svg+xml"},
		{"/css/styles.css", "text/css"},
		{"/js/app.js", "javascript"},
	} {
		rec := env.do(http.MethodGet, asset.path, "")
		if asset.path == "/index.html" {
			// net/http's FileServer canonicalizes /index.html -> ./ (301).
			if rec.Code != http.StatusMovedPermanently && rec.Code != http.StatusOK {
				t.Errorf("GET %s status = %d, want 301 or 200", asset.path, rec.Code)
			}
			continue
		}
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200", asset.path, rec.Code)
			continue
		}
		if rec.Body.Len() == 0 {
			t.Errorf("GET %s returned an empty body", asset.path)
		}
		if ct := rec.Header().Get("Content-Type"); asset.contentType != "" && !strings.Contains(ct, asset.contentType) {
			t.Errorf("GET %s Content-Type = %q, want it to contain %q", asset.path, ct, asset.contentType)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("GET %s Cache-Control = %q, want no-cache", asset.path, cc)
		}
		assertSecurityHeaders(t, rec.Header())
	}

	// Directory listings are disabled; unknown assets 404.
	for _, path := range []string{"/css/", "/css", "/js/", "/js", "/nope.js", "/missing/"} {
		rec := env.do(http.MethodGet, path, "")
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", path, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "styles.css") || strings.Contains(rec.Body.String(), "app.js") {
			t.Errorf("GET %s leaked a directory listing", path)
		}
		assertSecurityHeaders(t, rec.Header())
	}

	// Static paths only answer GET/HEAD.
	if rec := env.do(http.MethodPost, "/", "x"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST / status = %d, want 405", rec.Code)
	}

	// API responses are JSON, no-store and carry the same security headers.
	rec = env.do(http.MethodGet, "/api/stats", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/stats status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("API Content-Type = %q, want application/json; charset=utf-8", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("API Cache-Control = %q, want no-store", cc)
	}
	assertSecurityHeaders(t, rec.Header())
	if rid := rec.Header().Get("X-Request-Id"); rid == "" {
		t.Errorf("X-Request-Id header missing")
	}
}

func TestMonitorsCRUDAndViews(t *testing.T) {
	env := newTestEnv(t)

	// Empty list shape: [] rather than null, generated_at present.
	rec := env.do(http.MethodGet, "/api/monitors", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/monitors status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"monitors":[]`) {
		t.Errorf("empty list must marshal monitors as []: %s", rec.Body.String())
	}
	empty := decodeObject(t, rec)
	genAt, _ := empty["generated_at"].(string)
	parseRFC3339(t, genAt)
	if len(empty) != 2 {
		t.Errorf("list response keys = %v, want monitors and generated_at", empty)
	}

	// Create with padded strings; they must be trimmed.
	rec = env.do(http.MethodPost, "/api/monitors", validPayload("  Cloudflare DNS  ", "  http://1.1.1.1/health  ", 15))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/monitors status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("POST Cache-Control = %q, want no-store", cc)
	}
	created := decodeJSON[MonitorView](t, rec)
	loc := rec.Header().Get("Location")
	if loc != "/api/monitors/"+created.ID {
		t.Errorf("Location = %q, want /api/monitors/%s", loc, created.ID)
	}
	if _, err := uuid.Parse(created.ID); err != nil {
		t.Errorf("id %q is not a UUID: %v", created.ID, err)
	}
	if created.Name != "Cloudflare DNS" || created.URL != "http://1.1.1.1/health" || created.IntervalSeconds != 15 {
		t.Errorf("created fields = %+v", created)
	}
	createdAt := parseRFC3339(t, created.CreatedAt)
	updatedAt := parseRFC3339(t, created.UpdatedAt)
	if !createdAt.Equal(updatedAt) {
		t.Errorf("created_at %v != updated_at %v on create", createdAt, updatedAt)
	}
	if createdAt.Location() != time.UTC {
		t.Errorf("created_at is not UTC")
	}
	if created.Status != "pending" || created.LastCheckedAt != nil || created.LastStatusCode != nil ||
		created.LastLatencyMS != nil || created.LastError != "" || created.UptimePercent != nil ||
		created.ChecksTotal != 0 || created.ChecksUp != 0 || created.RecentChecks == nil || len(created.RecentChecks) != 0 {
		t.Errorf("new monitor must be pending with empty recent_checks: %+v", created)
	}
	// Raw JSON nulls and [] for the pending view.
	raw := decodeObject(t, rec)
	for _, key := range []string{"last_checked_at", "last_status_code", "last_latency_ms", "uptime_percent"} {
		v, ok := raw[key]
		if !ok || v != nil {
			t.Errorf("pending %s = %v (present=%v), want null", key, v, ok)
		}
	}
	if recent, ok := raw["recent_checks"].([]any); !ok || len(recent) != 0 {
		t.Errorf("pending recent_checks = %#v, want []", raw["recent_checks"])
	}
	if lastErr, ok := raw["last_error"].(string); !ok || lastErr != "" {
		t.Errorf("pending last_error = %#v, want \"\"", raw["last_error"])
	}

	// The create called Schedule with the persisted monitor.
	scheduled := env.scheduler.Scheduled()
	if len(scheduled) != 1 {
		t.Fatalf("scheduler Schedule calls = %d, want 1", len(scheduled))
	}
	if scheduled[0].ID != created.ID || scheduled[0].Name != "Cloudflare DNS" || scheduled[0].URL != "http://1.1.1.1/health" || scheduled[0].IntervalSeconds != 15 {
		t.Errorf("scheduled monitor = %+v", scheduled[0])
	}

	// Omitted interval_seconds and explicit 0 both use the configured default (30).
	// Small sleeps keep created_at strictly increasing so the created_at ASC
	// listing order is deterministic (ties fall back to random UUID order).
	time.Sleep(3 * time.Millisecond)
	omitted := env.createMonitor("Omitted interval", "https://8.8.8.8/", nil)
	if omitted.IntervalSeconds != 30 {
		t.Errorf("omitted interval = %d, want default 30", omitted.IntervalSeconds)
	}
	time.Sleep(3 * time.Millisecond)
	zero := env.createMonitor("Zero interval", "https://8.8.4.4/", 0)
	if zero.IntervalSeconds != 30 {
		t.Errorf("zero interval = %d, want default 30", zero.IntervalSeconds)
	}

	// GET single monitor.
	rec = env.do(http.MethodGet, "/api/monitors/"+created.ID, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET monitor status = %d, want 200", rec.Code)
	}
	got := decodeJSON[MonitorView](t, rec)
	if got.ID != created.ID || got.Name != created.Name || got.Status != "pending" || len(got.RecentChecks) != 0 {
		t.Errorf("GET monitor = %+v", got)
	}

	// List: created_at ASC order (created, omitted, zero).
	rec = env.do(http.MethodGet, "/api/monitors", "")
	list := decodeJSON[monitorListResponse](t, rec)
	if len(list.Monitors) != 3 || list.Monitors[0].ID != created.ID || list.Monitors[1].ID != omitted.ID || list.Monitors[2].ID != zero.ID {
		t.Fatalf("list order/len wrong: %d monitors", len(list.Monitors))
	}
	parseRFC3339(t, list.GeneratedAt)

	// Record checks on the first monitor: two ups, one 503, then a network failure.
	t0 := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	env.recordCheck(created.ID, t0, intp(200), 123.44, true, "")
	env.recordCheck(created.ID, t0.Add(time.Second), intp(503), 250.06, false, "")
	env.recordCheck(created.ID, t0.Add(2*time.Second), intp(204), 50.05, true, "")

	rec = env.do(http.MethodGet, "/api/monitors/"+created.ID, "")
	got = decodeJSON[MonitorView](t, rec)
	if got.Status != "up" || got.LastStatusCode == nil || *got.LastStatusCode != 204 {
		t.Errorf("latest state = status %q code %v, want up 204", got.Status, got.LastStatusCode)
	}
	if got.LastLatencyMS == nil || *got.LastLatencyMS != 50.1 {
		t.Errorf("last_latency_ms = %v, want 50.1", got.LastLatencyMS)
	}
	if got.LastCheckedAt == nil || !parseRFC3339(t, *got.LastCheckedAt).Equal(t0.Add(2*time.Second)) {
		t.Errorf("last_checked_at = %v, want %v", got.LastCheckedAt, t0.Add(2*time.Second))
	}
	if got.LastError != "" {
		t.Errorf("last_error = %q, want empty", got.LastError)
	}
	if got.UptimePercent == nil || *got.UptimePercent != 66.7 {
		t.Errorf("uptime_percent = %v, want 66.7", got.UptimePercent)
	}
	if got.ChecksTotal != 3 || got.ChecksUp != 2 {
		t.Errorf("checks_total/up = %d/%d, want 3/2", got.ChecksTotal, got.ChecksUp)
	}
	if len(got.RecentChecks) != 3 {
		t.Fatalf("recent_checks len = %d, want 3", len(got.RecentChecks))
	}
	// oldest -> newest
	for i, wantUp := range []bool{true, false, true} {
		c := got.RecentChecks[i]
		if c.Status != checkStatus(wantUp) {
			t.Errorf("recent_checks[%d].status = %q, want up=%v", i, c.Status, wantUp)
		}
		if !parseRFC3339(t, c.CheckedAt).Equal(t0.Add(time.Duration(i) * time.Second)) {
			t.Errorf("recent_checks[%d].checked_at = %s out of order", i, c.CheckedAt)
		}
		if c.MonitorID != created.ID || c.ID <= 0 || c.Error != "" {
			t.Errorf("recent_checks[%d] = %+v", i, c)
		}
	}
	if got.RecentChecks[0].StatusCode == nil || *got.RecentChecks[0].StatusCode != 200 || got.RecentChecks[0].LatencyMS != 123.4 {
		t.Errorf("recent_checks[0] = %+v, want 200 and latency 123.4", got.RecentChecks[0])
	}
	if got.RecentChecks[1].StatusCode == nil || *got.RecentChecks[1].StatusCode != 503 || got.RecentChecks[1].LatencyMS != 250.1 {
		t.Errorf("recent_checks[1] = %+v, want 503 and latency 250.1", got.RecentChecks[1])
	}

	// Latest check is a network failure: down, null status_code, error text kept.
	env.recordCheck(created.ID, t0.Add(3*time.Second), nil, 5000.04, false, "request timed out after 5s")
	rec = env.do(http.MethodGet, "/api/monitors/"+created.ID, "")
	got = decodeJSON[MonitorView](t, rec)
	if got.Status != "down" || got.LastStatusCode != nil || got.LastError != "request timed out after 5s" || got.LastLatencyMS == nil || *got.LastLatencyMS != 5000.0 {
		t.Errorf("network-failure view = status %q code %v err %q lat %v", got.Status, got.LastStatusCode, got.LastError, got.LastLatencyMS)
	}
	if got.UptimePercent == nil || *got.UptimePercent != 50.0 {
		t.Errorf("uptime_percent = %v, want 50.0", got.UptimePercent)
	}
	if got.ChecksTotal != 4 || got.ChecksUp != 2 || len(got.RecentChecks) != 4 {
		t.Errorf("counts = %d/%d recent %d, want 4/2/4", got.ChecksTotal, got.ChecksUp, len(got.RecentChecks))
	}
	last := got.RecentChecks[3]
	if last.Status != "down" || last.StatusCode != nil || last.Error != "request timed out after 5s" {
		t.Errorf("latest recent check = %+v", last)
	}
	// Explicit null status_code on the wire.
	raw = decodeObject(t, rec)
	if v, ok := raw["last_status_code"]; !ok || v != nil {
		t.Errorf("last_status_code = %v (present=%v), want null", v, ok)
	}

	// PUT: update fields, keep created_at, advance updated_at, reschedule.
	time.Sleep(5 * time.Millisecond)
	rec = env.do(http.MethodPut, "/api/monitors/"+created.ID, validPayload("Renamed", "https://9.9.9.9/ready", 45))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	updated := decodeJSON[MonitorView](t, rec)
	if updated.ID != created.ID || updated.Name != "Renamed" || updated.URL != "https://9.9.9.9/ready" || updated.IntervalSeconds != 45 {
		t.Errorf("updated view = %+v", updated)
	}
	if !parseRFC3339(t, updated.CreatedAt).Equal(createdAt) {
		t.Errorf("created_at changed on update: %s -> %s", created.CreatedAt, updated.CreatedAt)
	}
	if !parseRFC3339(t, updated.UpdatedAt).After(updatedAt) {
		t.Errorf("updated_at did not advance: %s -> %s", created.UpdatedAt, updated.UpdatedAt)
	}
	if updated.ChecksTotal != 4 || len(updated.RecentChecks) != 4 || updated.Status != "down" {
		t.Errorf("PUT response should include full view data: %+v", updated)
	}
	scheduled = env.scheduler.Scheduled()
	if len(scheduled) != 4 { // 3 creates + 1 update
		t.Fatalf("scheduler Schedule calls after update = %d, want 4", len(scheduled))
	}
	lastScheduled := scheduled[3]
	if lastScheduled.ID != created.ID || lastScheduled.Name != "Renamed" || lastScheduled.URL != "https://9.9.9.9/ready" || lastScheduled.IntervalSeconds != 45 {
		t.Errorf("rescheduled monitor = %+v", lastScheduled)
	}

	// List after update: checks/totals reflected, order stable.
	rec = env.do(http.MethodGet, "/api/monitors", "")
	list = decodeJSON[monitorListResponse](t, rec)
	if len(list.Monitors) != 3 || list.Monitors[0].Name != "Renamed" || len(list.Monitors[0].RecentChecks) != 4 {
		t.Fatalf("list after update wrong: %+v", list.Monitors)
	}
	if list.Monitors[1].RecentChecks == nil || len(list.Monitors[1].RecentChecks) != 0 {
		t.Errorf("pending monitor recent_checks should be empty non-nil")
	}

	// DELETE: 204 with empty body, unschedules, cascades checks.
	rec = env.do(http.MethodDelete, "/api/monitors/"+created.ID, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204 (body: %s)", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 0 {
		t.Errorf("DELETE body = %q, want empty", rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("DELETE Cache-Control = %q, want no-store", cc)
	}
	unscheduled := env.scheduler.Unscheduled()
	if len(unscheduled) != 1 || unscheduled[0] != created.ID {
		t.Errorf("Unscheduled = %v, want [%s]", unscheduled, created.ID)
	}
	requireAPIError(t, env.do(http.MethodGet, "/api/monitors/"+created.ID, ""), http.StatusNotFound, codeNotFound)
	requireAPIError(t, env.do(http.MethodGet, "/api/monitors/"+created.ID+"/checks", ""), http.StatusNotFound, codeNotFound)
	// Second delete of the same ID is a 404 and must not unschedule again.
	requireAPIError(t, env.do(http.MethodDelete, "/api/monitors/"+created.ID, ""), http.StatusNotFound, codeNotFound)
	if got := env.scheduler.Unscheduled(); len(got) != 1 {
		t.Errorf("Unschedule calls after deleting missing monitor = %v, want 1 total", got)
	}
	// Cascade removed the deleted monitor's checks: another monitor's (empty)
	// check list still works and the deleted ID no longer exists.
	if checks, err := env.store.ListChecks(context.Background(), omitted.ID, 10); err != nil || len(checks) != 0 {
		t.Errorf("unrelated checks lookup: %v %v", checks, err)
	}

	rec = env.do(http.MethodGet, "/api/monitors", "")
	list = decodeJSON[monitorListResponse](t, rec)
	if len(list.Monitors) != 2 {
		t.Errorf("list after delete len = %d, want 2", len(list.Monitors))
	}
}

func TestNameLengthUsesRunes(t *testing.T) {
	env := newTestEnv(t)

	// 80 multibyte runes (160 bytes) is accepted.
	name80 := strings.Repeat("é", 80)
	if v := env.createMonitor(name80, "http://1.1.1.1/", 30); v.Name != name80 {
		t.Errorf("80-rune name not preserved")
	}
	// 81 runes is rejected.
	name81 := strings.Repeat("é", 81)
	rec := env.do(http.MethodPost, "/api/monitors", validPayload(name81, "http://1.1.1.1/", 30))
	errBody := requireAPIError(t, rec, http.StatusUnprocessableEntity, codeValidation)
	if _, ok := errBody.Fields["name"]; !ok {
		t.Errorf("fields.name missing for 81-rune name: %v", errBody.Fields)
	}
}

func TestCreateValidationErrors(t *testing.T) {
	env := newTestEnv(t)

	cases := []struct {
		name       string
		body       string
		wantFields []string
	}{
		{"empty object", `{}`, []string{"name", "url"}},
		{"blank name", validPayload("   ", "http://1.1.1.1/", 30), []string{"name"}},
		{"name too long", validPayload(strings.Repeat("a", 81), "http://1.1.1.1/", 30), []string{"name"}},
		{"ftp scheme", validPayload("x", "ftp://1.1.1.1/", 30), []string{"url"}},
		{"missing scheme", validPayload("x", "1.1.1.1/health", 30), []string{"url"}},
		{"credentials", validPayload("x", "http://user:pass@1.1.1.1/", 30), []string{"url"}},
		{"loopback literal", validPayload("x", "http://127.0.0.1:8080/health", 30), []string{"url"}},
		{"private literal", validPayload("x", "http://10.0.0.5/", 30), []string{"url"}},
		{"metadata ip", validPayload("x", "http://169.254.169.254/latest/meta-data/", 30), []string{"url"}},
		{"localhost hostname", validPayload("x", "http://localhost:8080/", 30), []string{"url"}},
		{"localhost subdomain", validPayload("x", "http://api.localhost/", 30), []string{"url"}},
		{"metadata hostname", validPayload("x", "http://metadata.google.internal/computeMetadata/v1/", 30), []string{"url"}},
		{"ipv6 loopback", validPayload("x", "http://[::1]:8080/", 30), []string{"url"}},
		{"mapped ipv6 loopback", validPayload("x", "http://[::ffff:127.0.0.1]/", 30), []string{"url"}},
		{"url too long", validPayload("x", "http://1.1.1.1/"+strings.Repeat("a", 2048), 30), []string{"url"}},
		{"interval below min", validPayload("x", "http://1.1.1.1/", 4), []string{"interval_seconds"}},
		{"interval above max", validPayload("x", "http://1.1.1.1/", 86401), []string{"interval_seconds"}},
		{"interval negative", validPayload("x", "http://1.1.1.1/", -5), []string{"interval_seconds"}},
		{"everything wrong", validPayload("", "http://127.0.0.1/", 1), []string{"name", "url", "interval_seconds"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.do(http.MethodPost, "/api/monitors", tc.body)
			errBody := requireAPIError(t, rec, http.StatusUnprocessableEntity, codeValidation)
			if len(errBody.Fields) != len(tc.wantFields) {
				t.Errorf("fields = %v, want exactly keys %v", errBody.Fields, tc.wantFields)
			}
			for _, key := range tc.wantFields {
				if msg, ok := errBody.Fields[key]; !ok || msg == "" {
					t.Errorf("fields[%q] missing or empty: %v", key, errBody.Fields)
				}
			}
		})
	}

	if got := len(env.scheduler.Scheduled()); got != 0 {
		t.Errorf("Schedule called %d times for invalid requests, want 0", got)
	}
	if list, err := env.store.ListMonitors(context.Background()); err != nil || len(list) != 0 {
		t.Errorf("invalid requests created %d monitors (err=%v), want 0", len(list), err)
	}

	// Boundary intervals are accepted.
	if v := env.createMonitor("min", "http://1.1.1.1/", 5); v.IntervalSeconds != 5 {
		t.Errorf("min interval = %d, want 5", v.IntervalSeconds)
	}
	if v := env.createMonitor("max", "http://1.1.1.1/", 86400); v.IntervalSeconds != 86400 {
		t.Errorf("max interval = %d, want 86400", v.IntervalSeconds)
	}
}

func TestRequestBodyErrors(t *testing.T) {
	env := newTestEnv(t)
	validBody := validPayload("Name", "http://1.1.1.1/", 15)

	t.Run("wrong content type", func(t *testing.T) {
		for _, ct := range []string{"text/plain", "application/x-www-form-urlencoded", "application/xml", ""} {
			rec := env.doWithType(http.MethodPost, "/api/monitors", validBody, ct)
			requireAPIError(t, rec, http.StatusUnsupportedMediaType, codeUnsupportedMedia)
		}
		// PUT validates the id first, then the content type.
		id := env.createMonitor("ct", "http://1.1.1.1/", 30).ID
		rec := env.doWithType(http.MethodPut, "/api/monitors/"+id, validBody, "text/plain")
		requireAPIError(t, rec, http.StatusUnsupportedMediaType, codeUnsupportedMedia)
		rec = env.doWithType(http.MethodPut, "/api/monitors/not-a-uuid", validBody, "text/plain")
		requireAPIError(t, rec, http.StatusBadRequest, codeInvalidID)
	})

	t.Run("json content type with parameters is accepted", func(t *testing.T) {
		rec := env.doWithType(http.MethodPost, "/api/monitors", validPayload("Param", "http://1.1.1.1/", 30), "application/json; charset=utf-8")
		if rec.Code != http.StatusCreated {
			t.Errorf("status = %d, want 201 (body: %s)", rec.Code, rec.Body.String())
		}
	})

	badJSON := []struct {
		name string
		body string
	}{
		{"truncated object", `{"name":`},
		{"not json", `this is not json`},
		{"empty body", ``},
		{"json array", `[]`},
		{"json null", `null`},
		{"json string", `"hello"`},
		{"unknown field", `{"name":"x","url":"http://1.1.1.1/","interval_seconds":15,"enabled":true}`},
		{"type mismatch", `{"name":"x","url":"http://1.1.1.1/","interval_seconds":"15"}`},
		{"trailing value", `{"name":"x","url":"http://1.1.1.1/"} {"name":"y"}`},
		{"trailing garbage", `{"name":"x","url":"http://1.1.1.1/"} oops`},
		{"oversized body", `{"name":"` + strings.Repeat("a", 70*1024) + `","url":"http://1.1.1.1/"}`},
	}
	for _, tc := range badJSON {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.do(http.MethodPost, "/api/monitors", tc.body)
			requireAPIError(t, rec, http.StatusBadRequest, codeInvalidJSON)
		})
	}

	// The oversized-body message should mention the limit.
	rec := env.do(http.MethodPost, "/api/monitors", `{"name":"`+strings.Repeat("a", 70*1024)+`","url":"http://1.1.1.1/"}`)
	if errBody := requireAPIError(t, rec, http.StatusBadRequest, codeInvalidJSON); !strings.Contains(errBody.Message, "64 KiB") {
		t.Errorf("oversized body message = %q, want mention of 64 KiB", errBody.Message)
	}

	// Bad bodies on PUT follow the same rules (id validated first, monitor exists).
	id := env.createMonitor("put-me", "http://1.1.1.1/", 30).ID
	for _, tc := range badJSON[:6] {
		t.Run("put "+tc.name, func(t *testing.T) {
			rec := env.do(http.MethodPut, "/api/monitors/"+id, tc.body)
			requireAPIError(t, rec, http.StatusBadRequest, codeInvalidJSON)
		})
	}

	// None of the malformed requests created a monitor beyond the three valid
	// ones (ct, Param, put-me).
	list, err := env.store.ListMonitors(context.Background())
	if err != nil {
		t.Fatalf("ListMonitors() error = %v", err)
	}
	if len(list) != 3 {
		names := make([]string, 0, len(list))
		for _, m := range list {
			names = append(names, m.Name)
		}
		t.Errorf("monitors persisted = %d (%v), want 3", len(list), names)
	}
}

func TestNotFoundBadIDAndMethodNotAllowed(t *testing.T) {
	env := newTestEnv(t)
	missingID := uuid.NewString()
	validBody := validPayload("Name", "http://1.1.1.1/", 15)

	// Invalid UUID path -> 400 invalid_id on every {id} route.
	for _, path := range []string{
		"/api/monitors/not-a-uuid",
		"/api/monitors/not-a-uuid/checks",
	} {
		requireAPIError(t, env.do(http.MethodGet, path, ""), http.StatusBadRequest, codeInvalidID)
	}
	requireAPIError(t, env.do(http.MethodPut, "/api/monitors/not-a-uuid", validBody), http.StatusBadRequest, codeInvalidID)
	requireAPIError(t, env.do(http.MethodDelete, "/api/monitors/not-a-uuid", ""), http.StatusBadRequest, codeInvalidID)
	requireAPIError(t, env.do(http.MethodGet, "/api/monitors/12345/checks?limit=10", ""), http.StatusBadRequest, codeInvalidID)
	// "fields" is omitted when there are no field errors.
	if raw := env.do(http.MethodGet, "/api/monitors/nope", ""); strings.Contains(raw.Body.String(), `"fields"`) {
		t.Errorf("invalid_id response must omit fields: %s", raw.Body.String())
	}

	// Unknown UUID -> 404 not_found on every {id} route.
	requireAPIError(t, env.do(http.MethodGet, "/api/monitors/"+missingID, ""), http.StatusNotFound, codeNotFound)
	requireAPIError(t, env.do(http.MethodPut, "/api/monitors/"+missingID, validBody), http.StatusNotFound, codeNotFound)
	requireAPIError(t, env.do(http.MethodDelete, "/api/monitors/"+missingID, ""), http.StatusNotFound, codeNotFound)
	requireAPIError(t, env.do(http.MethodGet, "/api/monitors/"+missingID+"/checks", ""), http.StatusNotFound, codeNotFound)
	if len(env.scheduler.Scheduled()) != 0 || len(env.scheduler.Unscheduled()) != 0 {
		t.Errorf("scheduler must not be called for missing/invalid monitors")
	}

	// Unknown API routes -> 404 not_found.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/unknown"},
		{http.MethodPost, "/api/unknown"},
		{http.MethodGet, "/api"},
		{http.MethodGet, "/api/monitors/" + missingID + "/extra"},
		{http.MethodGet, "/api/v1/monitors"},
	} {
		rec := env.do(tc.method, tc.path, "")
		requireAPIError(t, rec, http.StatusNotFound, codeNotFound)
	}

	// Wrong method on known API routes -> 405 method_not_allowed.
	for _, tc := range []struct{ method, path string }{
		{http.MethodPatch, "/api/monitors"},
		{http.MethodPut, "/api/monitors"},
		{http.MethodDelete, "/api/monitors"},
		{http.MethodPost, "/api/stats"},
		{http.MethodPost, "/api/monitors/" + missingID},
		{http.MethodPatch, "/api/monitors/" + missingID},
		{http.MethodPost, "/api/monitors/" + missingID + "/checks"},
		{http.MethodDelete, "/api/monitors/" + missingID + "/checks"},
	} {
		rec := env.do(tc.method, tc.path, "")
		requireAPIError(t, rec, http.StatusMethodNotAllowed, codeMethodNotAllowed)
	}
}

func TestChecksEndpoint(t *testing.T) {
	env := newTestEnv(t)
	mon := env.createMonitor("checks", "http://1.1.1.1/", 30)

	// No checks yet: empty array, not null.
	rec := env.do(http.MethodGet, "/api/monitors/"+mon.ID+"/checks", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET checks status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"checks":[]`) {
		t.Errorf("empty checks must marshal as []: %s", rec.Body.String())
	}

	t0 := time.Now().UTC().Add(-time.Hour).Truncate(time.Millisecond)
	var ids []int64
	for i := 0; i < 5; i++ {
		code := 200
		up := true
		errText := ""
		if i%2 == 1 {
			code = 500
			up = false
		}
		c := env.recordCheck(mon.ID, t0.Add(time.Duration(i)*time.Second), &code, float64(10+i)+0.04, up, errText)
		ids = append(ids, c.ID)
	}
	// Newest first by default (limit 50).
	rec = env.do(http.MethodGet, "/api/monitors/"+mon.ID+"/checks", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET checks status = %d, want 200", rec.Code)
	}
	got := decodeJSON[checkListResponse](t, rec)
	if len(got.Checks) != 5 {
		t.Fatalf("checks len = %d, want 5", len(got.Checks))
	}
	for i, c := range got.Checks {
		wantIdx := 4 - i
		if c.ID != ids[wantIdx] {
			t.Errorf("checks[%d].ID = %d, want %d (newest first)", i, c.ID, ids[wantIdx])
		}
		if c.MonitorID != mon.ID {
			t.Errorf("checks[%d].monitor_id = %q, want %q", i, c.MonitorID, mon.ID)
		}
		if !parseRFC3339(t, c.CheckedAt).Equal(t0.Add(time.Duration(wantIdx) * time.Second)) {
			t.Errorf("checks[%d].checked_at = %s", i, c.CheckedAt)
		}
		wantStatus := "up"
		wantCode := 200
		if wantIdx%2 == 1 {
			wantStatus = "down"
			wantCode = 500
		}
		if c.Status != wantStatus || c.StatusCode == nil || *c.StatusCode != wantCode {
			t.Errorf("checks[%d] = %+v, want %s %d", i, c, wantStatus, wantCode)
		}
		if c.LatencyMS != float64(10+wantIdx)+0.0 {
			t.Errorf("checks[%d].latency_ms = %v, want %v", i, c.LatencyMS, float64(10+wantIdx))
		}
		if c.Error != "" {
			t.Errorf("checks[%d].error = %q, want empty", i, c.Error)
		}
	}

	// Explicit limits.
	rec = env.do(http.MethodGet, "/api/monitors/"+mon.ID+"/checks?limit=2", "")
	got = decodeJSON[checkListResponse](t, rec)
	if len(got.Checks) != 2 || got.Checks[0].ID != ids[4] || got.Checks[1].ID != ids[3] {
		t.Errorf("limit=2 returned %+v, want newest two", got.Checks)
	}
	for _, limit := range []string{"1", "5", "200"} {
		rec = env.do(http.MethodGet, "/api/monitors/"+mon.ID+"/checks?limit="+limit, "")
		if rec.Code != http.StatusOK {
			t.Errorf("limit=%s status = %d, want 200", limit, rec.Code)
		}
	}
	rec = env.do(http.MethodGet, "/api/monitors/"+mon.ID+"/checks?limit=1", "")
	if got = decodeJSON[checkListResponse](t, rec); len(got.Checks) != 1 || got.Checks[0].ID != ids[4] {
		t.Errorf("limit=1 returned %+v, want only newest", got.Checks)
	}

	// Invalid limits -> 422 validation_error with fields.limit.
	for _, bad := range []string{"0", "201", "-1", "abc", "1.5", "9999999999999999999999"} {
		rec := env.do(http.MethodGet, "/api/monitors/"+mon.ID+"/checks?limit="+bad, "")
		errBody := requireAPIError(t, rec, http.StatusUnprocessableEntity, codeValidation)
		if _, ok := errBody.Fields["limit"]; !ok || len(errBody.Fields) != 1 {
			t.Errorf("limit=%s fields = %v, want only limit", bad, errBody.Fields)
		}
	}

	// Missing monitor: limit still validated first, otherwise 404.
	missing := uuid.NewString()
	requireAPIError(t, env.do(http.MethodGet, "/api/monitors/"+missing+"/checks?limit=abc", ""), http.StatusUnprocessableEntity, codeValidation)
	requireAPIError(t, env.do(http.MethodGet, "/api/monitors/"+missing+"/checks?limit=50", ""), http.StatusNotFound, codeNotFound)
}

func TestStatsEndpoint(t *testing.T) {
	t.Run("empty database", func(t *testing.T) {
		env := newTestEnv(t)
		rec := env.do(http.MethodGet, "/api/stats", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/stats status = %d, want 200", rec.Code)
		}
		raw := decodeObject(t, rec)
		wantKeys := []string{
			"total_monitors", "up", "down", "pending", "overall_uptime_percent",
			"total_checks", "up_checks", "down_checks", "avg_latency_ms", "last_check_at",
		}
		if len(raw) != len(wantKeys) {
			t.Errorf("stats keys = %d, want %d: %v", len(raw), len(wantKeys), raw)
		}
		for _, key := range wantKeys {
			if _, ok := raw[key]; !ok {
				t.Errorf("stats response missing key %q", key)
			}
		}
		for _, key := range []string{"overall_uptime_percent", "avg_latency_ms", "last_check_at"} {
			if raw[key] != nil {
				t.Errorf("empty stats %s = %v, want null", key, raw[key])
			}
		}
		for _, key := range []string{"total_monitors", "up", "down", "pending", "total_checks", "up_checks", "down_checks"} {
			if v, ok := raw[key].(float64); !ok || v != 0 {
				t.Errorf("empty stats %s = %v, want 0", key, raw[key])
			}
		}
	})

	t.Run("populated", func(t *testing.T) {
		env := newTestEnv(t)
		m1 := env.createMonitor("m1", "http://1.1.1.1/", 30)
		m2 := env.createMonitor("m2", "http://1.1.1.1/", 30)
		_ = env.createMonitor("m3 pending", "http://1.1.1.1/", 30)
		m4 := env.createMonitor("m4", "http://1.1.1.1/", 30)

		t0 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
		env.recordCheck(m1.ID, t0.Add(1*time.Second), intp(200), 10.0, true, "")
		env.recordCheck(m1.ID, t0.Add(5*time.Second), intp(204), 20.0, true, "")
		env.recordCheck(m2.ID, t0.Add(2*time.Second), intp(503), 30.04, false, "")
		env.recordCheck(m4.ID, t0.Add(3*time.Second), intp(200), 40.0, true, "")
		env.recordCheck(m4.ID, t0.Add(6*time.Second), nil, 10.0, false, "request timed out after 5s")

		rec := env.do(http.MethodGet, "/api/stats", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/stats status = %d, want 200", rec.Code)
		}
		st := decodeJSON[statsResponse](t, rec)
		if st.TotalMonitors != 4 || st.Up != 1 || st.Down != 2 || st.Pending != 1 {
			t.Errorf("monitor counts = %+v, want total 4 up 1 down 2 pending 1", st)
		}
		if st.TotalChecks != 5 || st.UpChecks != 3 || st.DownChecks != 2 {
			t.Errorf("check counts = total %d up %d down %d, want 5/3/2", st.TotalChecks, st.UpChecks, st.DownChecks)
		}
		// 3/5 = 60.0 ; avg = (10+20+30.04+40+10)/5 = 22.008 -> 22.0
		if st.OverallUptimePercent == nil || *st.OverallUptimePercent != 60.0 {
			t.Errorf("overall_uptime_percent = %v, want 60.0", st.OverallUptimePercent)
		}
		if st.AvgLatencyMS == nil || *st.AvgLatencyMS != 22.0 {
			t.Errorf("avg_latency_ms = %v, want 22.0", st.AvgLatencyMS)
		}
		if st.LastCheckAt == nil || !parseRFC3339(t, *st.LastCheckAt).Equal(t0.Add(6*time.Second)) {
			t.Errorf("last_check_at = %v, want %v", st.LastCheckAt, t0.Add(6*time.Second))
		}
	})

	t.Run("rounding to one decimal", func(t *testing.T) {
		env := newTestEnv(t)
		m := env.createMonitor("m", "http://1.1.1.1/", 30)
		t0 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
		env.recordCheck(m.ID, t0.Add(1*time.Second), intp(200), 1.0, true, "")
		env.recordCheck(m.ID, t0.Add(2*time.Second), intp(200), 2.0, true, "")
		env.recordCheck(m.ID, t0.Add(3*time.Second), intp(500), 2.0, false, "")

		st := decodeJSON[statsResponse](t, env.do(http.MethodGet, "/api/stats", ""))
		if st.TotalChecks != 3 || st.UpChecks != 2 || st.DownChecks != 1 {
			t.Errorf("counts = %+v", st)
		}
		if st.OverallUptimePercent == nil || *st.OverallUptimePercent != 66.7 {
			t.Errorf("overall_uptime_percent = %v, want 66.7", st.OverallUptimePercent)
		}
		if st.AvgLatencyMS == nil || *st.AvgLatencyMS != 1.7 { // 5/3 = 1.666... -> 1.7
			t.Errorf("avg_latency_ms = %v, want 1.7", st.AvgLatencyMS)
		}
	})
}

func TestHealthz(t *testing.T) {
	env := newTestEnvWith(t, envOptions{version: "1.2.3-test"})

	before := time.Now().UTC().Add(-time.Second)
	rec := env.do(http.MethodGet, "/healthz", "")
	after := time.Now().UTC().Add(time.Second)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("healthz Cache-Control = %q, want no-store", cc)
	}
	assertSecurityHeaders(t, rec.Header())
	h := decodeJSON[healthResponse](t, rec)
	if h.Status != "ok" || h.Version != "1.2.3-test" {
		t.Errorf("healthz = %+v, want status ok version 1.2.3-test", h)
	}
	ts := parseRFC3339(t, h.Time)
	if ts.Before(before) || ts.After(after) {
		t.Errorf("healthz time = %v, want within [%v, %v]", ts, before, after)
	}
	raw := decodeObject(t, rec)
	if len(raw) != 3 {
		t.Errorf("healthz keys = %v, want exactly status, version, time", raw)
	}

	// Database failure -> 503 {"status":"degraded"}.
	if err := env.store.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	rec = env.do(http.MethodGet, "/healthz", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("degraded healthz status = %d, want 503", rec.Code)
	}
	degraded := decodeObject(t, rec)
	if len(degraded) != 1 || degraded["status"] != "degraded" {
		t.Errorf("degraded body = %v, want {\"status\":\"degraded\"}", degraded)
	}
}

func TestMetricsEndpoint(t *testing.T) {
	env := newTestEnv(t)
	mon := env.createMonitor("metrics-mon", "http://1.1.1.1/", 30)

	// Exercise every instrumented route plus uninstrumented ones.
	env.do(http.MethodGet, "/api/monitors", "")
	env.do(http.MethodGet, "/api/monitors/"+mon.ID, "")
	env.do(http.MethodGet, "/api/nope", "")
	env.do(http.MethodGet, "/healthz", "")
	env.do(http.MethodPost, "/api/monitors", `{}`) // 422
	env.do(http.MethodGet, "/", "")                // static, not counted
	// A check observation (normally made by the monitoring engine) so the
	// check counters are present in the exposition.
	env.metrics.ObserveCheck(true, 100*time.Millisecond)

	rec := env.do(http.MethodGet, "/metrics", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("/metrics Cache-Control = %q, want no-store", cc)
	}
	body := rec.Body.String()

	for _, want := range []string{
		"# HELP pulse_http_requests_total",
		`pulse_http_requests_total{method="POST",route="/api/monitors",status="201"} 1`,
		`pulse_http_requests_total{method="POST",route="/api/monitors",status="422"} 1`,
		`pulse_http_requests_total{method="GET",route="/api/monitors",status="200"} 1`,
		`pulse_http_requests_total{method="GET",route="/api/monitors/{id}",status="200"} 1`,
		`pulse_http_requests_total{method="GET",route="unmatched",status="404"} 1`,
		`pulse_http_requests_total{method="GET",route="/healthz",status="200"} 1`,
		`pulse_http_request_duration_seconds_count{method="POST",route="/api/monitors"} 2`,
		`pulse_http_request_duration_seconds_count{method="GET",route="/api/monitors/{id}"} 1`,
		"# HELP pulse_uptime_checks_total",
		`pulse_uptime_checks_total{result="up"} 1`,
		"# HELP pulse_uptime_check_failures_total",
		"# TYPE pulse_uptime_check_duration_seconds histogram",
		`pulse_uptime_check_duration_seconds_count 1`,
		"# TYPE pulse_monitor_up gauge",
		"# TYPE pulse_monitors_total gauge",
		"go_goroutines",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("/metrics missing %q", want)
		}
	}
	for _, unwanted := range []string{
		mon.ID, // raw IDs must never be route labels
		`route="/"`,
		`route="/metrics"`,
		`route="/api/nope"`,
		`path="/"`,
	} {
		if strings.Contains(body, unwanted) {
			t.Errorf("/metrics unexpectedly contains %q", unwanted)
		}
	}

	// A scrape must not count itself: a second scrape shows the same /metrics-free counts.
	rec2 := env.do(http.MethodGet, "/metrics", "")
	if strings.Contains(rec2.Body.String(), `route="/metrics"`) {
		t.Errorf("scraping /metrics inflated HTTP metrics")
	}

	// Deleting a monitor refreshes gauges straight from storage.
	env.recordCheck(mon.ID, time.Now().UTC(), intp(200), 12.3, true, "")
	rec = env.do(http.MethodDelete, "/api/monitors/"+mon.ID, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", rec.Code)
	}
	body = env.do(http.MethodGet, "/metrics", "").Body.String()
	if !strings.Contains(body, "pulse_monitors_total 0") || !strings.Contains(body, "pulse_monitor_up 0") {
		t.Errorf("gauges not refreshed after delete:\n%s", body)
	}
}

func TestDeleteRefreshesGaugesFromStore(t *testing.T) {
	// Nil scheduler: the delete handler itself must refresh gauges so
	// pulse_monitor_up / pulse_monitors_total reflect what remains.
	env := newTestEnvWith(t, envOptions{nilScheduler: true})
	keep := env.createMonitor("keep", "http://1.1.1.1/", 30)
	drop := env.createMonitor("drop", "http://1.1.1.1/", 30)
	// Create the checks directly in storage (they bypass the scheduler).
	now := time.Now().UTC()
	env.recordCheck(keep.ID, now.Add(-2*time.Second), intp(200), 10, true, "")
	env.recordCheck(keep.ID, now.Add(-1*time.Second), intp(200), 10, true, "")
	env.recordCheck(drop.ID, now, intp(503), 10, false, "")

	// Nothing has refreshed gauges yet (no engine in this test) so they are 0.
	body := env.do(http.MethodGet, "/metrics", "").Body.String()
	if !strings.Contains(body, "pulse_monitors_total 0") {
		t.Fatalf("expected initial gauges at zero, got:\n%s", body)
	}

	if rec := env.do(http.MethodDelete, "/api/monitors/"+drop.ID, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want 204", rec.Code)
	}
	body = env.do(http.MethodGet, "/metrics", "").Body.String()
	if !strings.Contains(body, "pulse_monitors_total 1\n") || !strings.Contains(body, "pulse_monitor_up 1\n") {
		t.Errorf("gauges after delete = want monitors_total 1 and monitor_up 1:\n%s", body)
	}
}

func TestNilSchedulerAndSchedulerErrors(t *testing.T) {
	t.Run("nil scheduler", func(t *testing.T) {
		env := newTestEnvWith(t, envOptions{nilScheduler: true})
		mon := env.createMonitor("nil-sched", "http://1.1.1.1/", 15)
		rec := env.do(http.MethodPut, "/api/monitors/"+mon.ID, validPayload("nil-sched-2", "http://1.1.1.1/", 20))
		if rec.Code != http.StatusOK {
			t.Errorf("PUT with nil scheduler status = %d, want 200", rec.Code)
		}
		rec = env.do(http.MethodDelete, "/api/monitors/"+mon.ID, "")
		if rec.Code != http.StatusNoContent {
			t.Errorf("DELETE with nil scheduler status = %d, want 204", rec.Code)
		}
	})

	t.Run("scheduler errors do not fail the request", func(t *testing.T) {
		env := newTestEnvWith(t, envOptions{schedulerErr: errors.New("scheduler offline")})
		mon := env.createMonitor("sched-err", "http://1.1.1.1/", 15)
		rec := env.do(http.MethodPut, "/api/monitors/"+mon.ID, validPayload("sched-err-2", "http://1.1.1.1/", 20))
		if rec.Code != http.StatusOK {
			t.Errorf("PUT with failing scheduler status = %d, want 200", rec.Code)
		}
		rec = env.do(http.MethodDelete, "/api/monitors/"+mon.ID, "")
		if rec.Code != http.StatusNoContent {
			t.Errorf("DELETE with failing scheduler status = %d, want 204", rec.Code)
		}
		logs := env.logs.String()
		if !strings.Contains(logs, "failed to schedule new monitor") || !strings.Contains(logs, "failed to unschedule deleted monitor") {
			t.Errorf("scheduler failures were not logged as warnings:\n%s", logs)
		}
	})
}

func TestAccessLogging(t *testing.T) {
	env := newTestEnv(t)

	// Noise that must not be logged.
	env.do(http.MethodGet, "/api/monitors", "")
	env.do(http.MethodGet, "/api/stats", "")
	env.do(http.MethodGet, "/healthz", "")
	env.do(http.MethodGet, "/metrics", "")
	env.do(http.MethodGet, "/", "")
	env.do(http.MethodGet, "/css/styles.css", "")
	if logs := env.logs.String(); strings.TrimSpace(logs) != "" {
		t.Errorf("successful reads, health, metrics and static requests should not be logged:\n%s", logs)
	}

	// Mutations and errors are logged.
	mon := env.createMonitor("logged", "http://1.1.1.1/", 30)                                               // POST 201
	env.do(http.MethodGet, "/api/monitors/not-a-uuid", "")                                                  // 400
	env.do(http.MethodGet, "/api/monitors/"+uuid.NewString(), "")                                           // 404
	rec := env.do(http.MethodPut, "/api/monitors/"+mon.ID, validPayload("logged-2", "http://1.1.1.1/", 45)) // PUT 200
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, want 200", rec.Code)
	}
	env.do(http.MethodDelete, "/api/monitors/"+mon.ID, "") // DELETE 204

	type logEntry struct {
		Level      string  `json:"level"`
		Msg        string  `json:"msg"`
		Method     string  `json:"method"`
		Path       string  `json:"path"`
		Status     int     `json:"status"`
		DurationMS float64 `json:"duration_ms"`
		RequestID  string  `json:"request_id"`
	}
	var entries []logEntry
	for _, line := range strings.Split(strings.TrimSpace(env.logs.String()), "\n") {
		var entry logEntry
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("log line is not JSON (%q): %v", line, err)
		}
		if entry.Msg != "http request" {
			continue
		}
		entries = append(entries, entry)
	}
	if len(entries) != 5 {
		t.Fatalf("logged http requests = %d, want 5 (POST 201, GET 400, GET 404, PUT 200, DELETE 204):\n%s", len(entries), env.logs.String())
	}
	want := []struct {
		method string
		status int
		level  string
	}{
		{http.MethodPost, 201, "INFO"},
		{http.MethodGet, 400, "WARN"},
		{http.MethodGet, 404, "WARN"},
		{http.MethodPut, 200, "INFO"},
		{http.MethodDelete, 204, "INFO"},
	}
	for i, w := range want {
		e := entries[i]
		if e.Method != w.method || e.Status != w.status || e.Level != w.level {
			t.Errorf("log[%d] = %s %s status %d, want %s %s status %d", i, e.Level, e.Method, e.Status, w.level, w.method, w.status)
		}
		if e.RequestID == "" || e.DurationMS < 0 {
			t.Errorf("log[%d] missing request_id or duration_ms: %+v", i, e)
		}
	}
	if entries[0].Path != "/api/monitors" {
		t.Errorf("log[0].path = %q, want /api/monitors", entries[0].Path)
	}
	// A failing /healthz is logged as an error, unlike successful probes.
	_ = env.store.Close()
	env.do(http.MethodGet, "/healthz", "")
	if !strings.Contains(env.logs.String(), `"path":"/healthz"`) {
		t.Errorf("failing /healthz was not logged")
	}
}

func TestRecoverer(t *testing.T) {
	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := &Server{logger: logger}

	panicking := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom")
	})
	h := s.recoverer(panicking)

	// API path -> JSON internal_error envelope; internals are never leaked.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/monitors", nil)
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		h.ServeHTTP(rec, req)
	}()
	if recovered != nil {
		t.Fatalf("panic escaped recoverer: %v", recovered)
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"code":"internal_error"`) || strings.Contains(body, "boom") {
		t.Errorf("panic body = %q, want internal_error without panic details", body)
	}
	if !strings.Contains(logs.String(), "panic recovered") || !strings.Contains(logs.String(), "boom") {
		t.Errorf("panic was not logged with details: %s", logs.String())
	}

	// Non-API path -> plain 500.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/somewhere", nil))
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "boom") {
		t.Errorf("non-API panic response = %d %q, want plain 500", rec.Code, rec.Body.String())
	}
}

func TestAPIMetricsMiddlewareRecordsPanicAs500(t *testing.T) {
	env := newTestEnv(t)
	// Build a small handler stack mirroring New() around a panicking API route
	// through the real access log and metrics middleware.
	s := &Server{logger: slog.New(slog.NewJSONHandler(io.Discard, nil)), metrics: env.metrics}
	h := s.accessLog(s.recoverer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("kaboom")
	})))
	h = s.metrics.Middleware(h)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/monitors", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	body := env.do(http.MethodGet, "/metrics", "").Body.String()
	if !strings.Contains(body, `pulse_http_requests_total{method="GET",route="unmatched",status="500"} 1`) {
		t.Errorf("panic response not recorded as 500 in metrics:\n%s", body)
	}
}
