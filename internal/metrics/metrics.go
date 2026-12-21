// Package metrics owns the Prometheus registry, collectors, HTTP
// instrumentation middleware and exposition handler for Pulse.
package metrics

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const (
	// UnmatchedRoute is the route label used when no chi route pattern
	// matched the request (or only a catch-all wildcard matched).
	UnmatchedRoute = "unmatched"

	// scrapeTimeout bounds a single /metrics exposition.
	scrapeTimeout = 10 * time.Second
)

var (
	httpDurationBuckets  = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}
	checkDurationBuckets = []float64{0.05, 0.1, 0.25, 0.5, 1, 2, 5, 10}
)

// Metrics holds a private Prometheus registry and every Pulse collector.
// All methods are safe to call on a nil receiver and safe for concurrent use.
type Metrics struct {
	registry *prometheus.Registry

	httpRequests  *prometheus.CounterVec
	httpDuration  *prometheus.HistogramVec
	checksTotal   *prometheus.CounterVec
	checkFailures prometheus.Counter
	checkDuration prometheus.Histogram
	monitorUp     prometheus.Gauge
	monitorsTotal prometheus.Gauge
}

// New builds an isolated registry with the Go runtime collector, the process
// collector and all Pulse metrics.
func New() *Metrics {
	reg := prometheus.NewRegistry()
	m := &Metrics{
		registry: reg,
		httpRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "pulse_http_requests_total",
			Help: "Total HTTP requests handled for API and health endpoints, by method, chi route pattern and status code.",
		}, []string{"method", "route", "status"}),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "pulse_http_request_duration_seconds",
			Help:    "HTTP request duration in seconds for API and health endpoints, by method and chi route pattern.",
			Buckets: httpDurationBuckets,
		}, []string{"method", "route"}),
		checksTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "pulse_uptime_checks_total",
			Help: "Total uptime checks recorded, partitioned by result.",
		}, []string{"result"}),
		checkFailures: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "pulse_uptime_check_failures_total",
			Help: "Total uptime checks that failed (result=down).",
		}),
		checkDuration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "pulse_uptime_check_duration_seconds",
			Help:    "Duration of uptime checks in seconds.",
			Buckets: checkDurationBuckets,
		}),
		monitorUp: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "pulse_monitor_up",
			Help: "Number of monitors whose latest check is up.",
		}),
		monitorsTotal: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "pulse_monitors_total",
			Help: "Number of registered monitors.",
		}),
	}
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		m.httpRequests,
		m.httpDuration,
		m.checksTotal,
		m.checkFailures,
		m.checkDuration,
		m.monitorUp,
		m.monitorsTotal,
	)
	// Materialize both result series at zero so dashboards and alerts see a
	// continuous counter from process start rather than a late first sample.
	m.checksTotal.WithLabelValues("up")
	m.checksTotal.WithLabelValues("down")
	return m
}

// Registry exposes the underlying registry (used by tests and the handler).
func (m *Metrics) Registry() *prometheus.Registry {
	if m == nil {
		return nil
	}
	return m.registry
}

// Handler returns the /metrics exposition handler.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{
		ErrorHandling: promhttp.ContinueOnError,
		Registry:      m.registry,
		Timeout:       scrapeTimeout,
	})
}

// ObserveHTTPRequest records one instrumented HTTP request. Method, route and
// status are normalized to bounded label values before observation.
func (m *Metrics) ObserveHTTPRequest(method, route string, status int, duration time.Duration) {
	if m == nil {
		return
	}
	method = NormalizeMethod(method)
	route = NormalizeRoute(route)
	statusLabel := StatusLabel(status)
	m.httpRequests.WithLabelValues(method, route, statusLabel).Inc()
	m.httpDuration.WithLabelValues(method, route).Observe(max(duration.Seconds(), 0))
}

// ObserveCheck records one completed uptime check: the up/down counter, the
// failures counter (for down results) and the check duration histogram.
func (m *Metrics) ObserveCheck(up bool, duration time.Duration) {
	if m == nil {
		return
	}
	if up {
		m.checksTotal.WithLabelValues("up").Inc()
	} else {
		m.checksTotal.WithLabelValues("down").Inc()
		m.checkFailures.Inc()
	}
	m.checkDuration.Observe(max(duration.Seconds(), 0))
}

// SetMonitorGauges sets the aggregate monitor gauges: the number of monitors
// whose latest check is up and the total number of registered monitors.
func (m *Metrics) SetMonitorGauges(up, total int) {
	if m == nil {
		return
	}
	m.monitorUp.Set(float64(max(up, 0)))
	m.monitorsTotal.Set(float64(max(total, 0)))
}

// Middleware instruments requests to /api/... and /healthz only. Static
// assets and /metrics scrapes pass through untouched so they never inflate
// request metrics. The route label is the chi route pattern resolved after
// the handler ran.
func (m *Metrics) Middleware(next http.Handler) http.Handler {
	if m == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !InstrumentedPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		next.ServeHTTP(sw, r)
		route := UnmatchedRoute
		if rctx := chi.RouteContext(r.Context()); rctx != nil {
			route = NormalizeRoute(rctx.RoutePattern())
		}
		m.ObserveHTTPRequest(r.Method, route, sw.status, time.Since(start))
	})
}

// InstrumentedPath reports whether a request path is covered by HTTP metrics.
func InstrumentedPath(path string) bool {
	return path == "/healthz" || path == "/api" || strings.HasPrefix(path, "/api/")
}

// NormalizeMethod maps a request method to one of the bounded method labels.
func NormalizeMethod(method string) string {
	switch m := strings.ToUpper(strings.TrimSpace(method)); m {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete,
		http.MethodPatch, http.MethodHead, http.MethodOptions:
		return m
	default:
		return "OTHER"
	}
}

// NormalizeRoute maps empty routes and wildcard catch-alls (such as "/*" or
// "/api/*") to UnmatchedRoute. Real chi route patterns pass through as-is.
func NormalizeRoute(route string) string {
	r := strings.TrimSpace(route)
	if r == "" || r == "*" || r == "/*" || strings.HasSuffix(r, "/*") {
		return UnmatchedRoute
	}
	return r
}

// StatusLabel renders an HTTP status code as a three-digit string.
func StatusLabel(status int) string {
	if status < 100 || status > 999 {
		status = 0
	}
	return fmt.Sprintf("%03d", status)
}

// statusWriter captures the final response status for metrics.
type statusWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusWriter) WriteHeader(code int) {
	if code >= 100 && code < 200 {
		// Informational responses are not final; forward without recording.
		w.ResponseWriter.WriteHeader(code)
		return
	}
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
