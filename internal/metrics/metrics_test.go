package metrics

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func scrape(t *testing.T, m *Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	m.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("/metrics status = %d, want 200", rec.Code)
	}
	return rec.Body.String()
}

func wantSample(t *testing.T, body, sample string) {
	t.Helper()
	for _, line := range strings.Split(body, "\n") {
		if line == sample {
			return
		}
	}
	t.Errorf("metrics exposition missing sample %q", sample)
}

func TestNewExposesRegisteredCollectors(t *testing.T) {
	m := New()
	body := scrape(t, m)

	for _, want := range []string{
		"# HELP pulse_monitor_up",
		"# TYPE pulse_monitor_up gauge",
		"pulse_monitor_up 0",
		"# TYPE pulse_monitors_total gauge",
		"pulse_monitors_total 0",
		"# HELP pulse_uptime_check_failures_total",
		"pulse_uptime_check_failures_total 0",
		"# TYPE pulse_uptime_check_duration_seconds histogram",
		"# HELP pulse_uptime_checks_total",
		`pulse_uptime_checks_total{result="up"} 0`,
		`pulse_uptime_checks_total{result="down"} 0`,
		"go_goroutines",
		"process_",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics exposition missing %q", want)
		}
	}
}

func TestObserveHTTPRequestNormalization(t *testing.T) {
	m := New()
	m.ObserveHTTPRequest("GET", "/api/monitors", 200, 20*time.Millisecond)
	m.ObserveHTTPRequest("get", "/api/monitors", 200, 15*time.Millisecond)
	m.ObserveHTTPRequest("POST", "", 404, time.Millisecond)
	m.ObserveHTTPRequest("BREW", "/*", 418, time.Millisecond)
	m.ObserveHTTPRequest("PROPFIND", "/api/*", 200, time.Millisecond)
	m.ObserveHTTPRequest("DELETE", "/api/monitors/{id}", 204, time.Millisecond)

	body := scrape(t, m)

	wantSample(t, body, `pulse_http_requests_total{method="GET",route="/api/monitors",status="200"} 2`)
	wantSample(t, body, `pulse_http_requests_total{method="POST",route="unmatched",status="404"} 1`)
	wantSample(t, body, `pulse_http_requests_total{method="OTHER",route="unmatched",status="418"} 1`)
	wantSample(t, body, `pulse_http_requests_total{method="OTHER",route="unmatched",status="200"} 1`)
	wantSample(t, body, `pulse_http_requests_total{method="DELETE",route="/api/monitors/{id}",status="204"} 1`)
	wantSample(t, body, `pulse_http_request_duration_seconds_count{method="GET",route="/api/monitors"} 2`)
	// Route must be the pattern, never the raw path with an ID.
	if strings.Contains(body, `route="/api/monitors/abc"`) {
		t.Errorf("unexpected raw path label in metrics")
	}
	for _, bucket := range []string{"0.005", "0.01", "0.025", "0.05", "0.1", "0.25", "0.5", "1", "2.5", "5"} {
		if !strings.Contains(body, `pulse_http_request_duration_seconds_bucket{method="GET",route="/api/monitors",le="`+bucket+`"}`) {
			t.Errorf("missing http duration bucket le=%s", bucket)
		}
	}
}

func TestObserveCheckAndGauges(t *testing.T) {
	m := New()
	m.ObserveCheck(true, 100*time.Millisecond)
	m.ObserveCheck(true, 400*time.Millisecond)
	m.ObserveCheck(false, 5*time.Second)
	m.SetMonitorGauges(2, 3)

	body := scrape(t, m)
	wantSample(t, body, `pulse_uptime_checks_total{result="up"} 2`)
	wantSample(t, body, `pulse_uptime_checks_total{result="down"} 1`)
	wantSample(t, body, `pulse_uptime_check_failures_total 1`)
	wantSample(t, body, `pulse_uptime_check_duration_seconds_count 3`)
	wantSample(t, body, `pulse_uptime_check_duration_seconds_sum 5.5`)
	wantSample(t, body, `pulse_monitor_up 2`)
	wantSample(t, body, `pulse_monitors_total 3`)
	for _, bucket := range []string{"0.05", "0.1", "0.25", "0.5", "1", "2", "5", "10"} {
		if !strings.Contains(body, `pulse_uptime_check_duration_seconds_bucket{le="`+bucket+`"}`) {
			t.Errorf("missing check duration bucket le=%s", bucket)
		}
	}
}

func TestMiddlewareInstrumentsOnlyAPIAndHealth(t *testing.T) {
	m := New()
	r := chi.NewRouter()
	r.Use(m.Middleware)
	r.Get("/api/monitors/{id}", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	r.Post("/api/things", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusCreated) })
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	r.Get("/metrics", m.Handler().ServeHTTP)
	r.Get("/static/app.js", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("js")) })

	do := func(method, path string) int {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec.Code
	}

	if code := do(http.MethodGet, "/api/monitors/8b0c0e4e-1d2f-4d3a-9f6e-5c1a2b3c4d5e"); code != 200 {
		t.Fatalf("GET monitor route status = %d", code)
	}
	if code := do(http.MethodPost, "/api/things"); code != 201 {
		t.Fatalf("POST things status = %d", code)
	}
	if code := do(http.MethodGet, "/api/does-not-exist"); code != 404 {
		t.Fatalf("unmatched API route status = %d", code)
	}
	if code := do(http.MethodGet, "/api/things"); code != 405 {
		t.Fatalf("method not allowed status = %d", code)
	}
	if code := do(http.MethodGet, "/healthz"); code != 503 {
		t.Fatalf("healthz status = %d", code)
	}
	if code := do(http.MethodGet, "/static/app.js"); code != 200 {
		t.Fatalf("static status = %d", code)
	}
	if code := do(http.MethodGet, "/static/missing.css"); code != 404 {
		t.Fatalf("static 404 status = %d", code)
	}
	if code := do(http.MethodGet, "/not-api"); code != 404 {
		t.Fatalf("root 404 status = %d", code)
	}

	body := scrape(t, m) // /metrics itself must not be counted
	wantSample(t, body, `pulse_http_requests_total{method="GET",route="/api/monitors/{id}",status="200"} 1`)
	wantSample(t, body, `pulse_http_requests_total{method="POST",route="/api/things",status="201"} 1`)
	wantSample(t, body, `pulse_http_requests_total{method="GET",route="unmatched",status="404"} 1`)
	wantSample(t, body, `pulse_http_requests_total{method="GET",route="unmatched",status="405"} 1`)
	wantSample(t, body, `pulse_http_requests_total{method="GET",route="/healthz",status="503"} 1`)

	if strings.Contains(body, "app.js") || strings.Contains(body, "missing.css") || strings.Contains(body, `route="/metrics"`) || strings.Contains(body, `route="/not-api"`) {
		t.Errorf("static, /metrics or non-API paths leaked into HTTP metrics:\n%s", body)
	}
	if strings.Contains(body, "8b0c0e4e") {
		t.Errorf("raw monitor ID leaked into route label")
	}
}

func TestNilMetricsAreSafe(t *testing.T) {
	var m *Metrics
	m.ObserveHTTPRequest("GET", "/api/monitors", 200, time.Millisecond)
	m.ObserveCheck(true, time.Millisecond)
	m.SetMonitorGauges(1, 1)
	if m.Registry() != nil {
		t.Errorf("nil Registry() should return nil")
	}
	h := m.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/monitors", nil))
	if rec.Code != 204 {
		t.Errorf("nil middleware pass-through status = %d, want 204", rec.Code)
	}
}
