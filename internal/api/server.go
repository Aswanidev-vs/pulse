package api

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"pulse/internal/config"
	"pulse/internal/metrics"
	"pulse/internal/monitor"
	"pulse/internal/storage"
	"pulse/web"
)

// contentSecurityPolicy is sent on every response. It allows the dashboard's
// own assets plus Google Fonts stylesheets/font files and nothing else.
const contentSecurityPolicy = "default-src 'self'; style-src 'self' https://fonts.googleapis.com; font-src https://fonts.gstatic.com; img-src 'self' data:; script-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

// Scheduler is the subset of the monitoring engine the API drives when
// monitors are created, updated or deleted. It is an interface so API tests
// can substitute a stub; in production it is *monitor.Engine.
type Scheduler interface {
	Schedule(ctx context.Context, m storage.Monitor) error
	Unschedule(ctx context.Context, id string) error
}

// Deps are the collaborators required to build the HTTP handler.
type Deps struct {
	// Store is the persistence layer. Required.
	Store *storage.Store
	// Scheduler is notified after monitor create/update/delete. Optional;
	// when nil, monitors are persisted but not scheduled (useful in tests).
	Scheduler Scheduler
	// Metrics receives HTTP observations and gauge updates. When nil a fresh
	// private registry is created.
	Metrics *metrics.Metrics
	// Logger receives request, recovery and error logs. nil uses slog.Default().
	Logger *slog.Logger
	// Version is reported by /healthz ("dev" when empty).
	Version string
	// Config supplies the default/min/max monitor intervals.
	Config config.Config
}

// Server holds the API dependencies and implements every HTTP handler.
type Server struct {
	store           *storage.Store
	scheduler       Scheduler
	metrics         *metrics.Metrics
	logger          *slog.Logger
	version         string
	validator       *monitor.Validator
	defaultInterval int
	minInterval     int
	maxInterval     int
}

// New builds the complete Pulse HTTP handler: middlewares, REST API,
// /healthz, /metrics and the embedded static dashboard.
func New(deps Deps) http.Handler {
	if deps.Store == nil {
		panic("api: Deps.Store is required")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	version := deps.Version
	if version == "" {
		version = "dev"
	}
	m := deps.Metrics
	if m == nil {
		m = metrics.New()
	}
	defInterval, minInterval, maxInterval := normalizeIntervals(deps.Config)

	s := &Server{
		store:     deps.Store,
		scheduler: deps.Scheduler,
		metrics:   m,
		logger:    logger,
		version:   version,
		// API validation is always strict: private destinations are never allowed.
		validator:       &monitor.Validator{AllowPrivate: false},
		defaultInterval: defInterval,
		minInterval:     minInterval,
		maxInterval:     maxInterval,
	}

	r := chi.NewRouter()
	// Order matters: security/cache headers are set before anything can
	// write; metrics and access logging wrap the recoverer so a panic turned
	// into a 500 is still observed and logged with status 500.
	r.Use(middleware.RequestID)
	r.Use(s.requestIDHeader)
	r.Use(s.securityHeaders)
	r.Use(s.cacheControl)
	r.Use(s.metrics.Middleware)
	r.Use(s.accessLog)
	r.Use(s.recoverer)

	r.Route("/api", func(ar chi.Router) {
		ar.NotFound(s.handleAPINotFound)
		ar.MethodNotAllowed(s.handleAPIMethodNotAllowed)

		ar.Get("/monitors", s.handleListMonitors)
		ar.Post("/monitors", s.handleCreateMonitor)
		ar.Get("/monitors/{id}", s.handleGetMonitor)
		ar.Put("/monitors/{id}", s.handleUpdateMonitor)
		ar.Delete("/monitors/{id}", s.handleDeleteMonitor)
		ar.Get("/monitors/{id}/checks", s.handleListChecks)
		ar.Get("/stats", s.handleStats)
	})

	r.Get("/healthz", s.handleHealthz)
	r.Get("/metrics", m.Handler().ServeHTTP)
	r.Handle("/*", newStaticHandler(web.Files))

	return r
}

// normalizeIntervals fills unset interval settings from config defaults and
// clamps the default interval into [min, max].
func normalizeIntervals(cfg config.Config) (def, mn, mx int) {
	defaults := config.Default()
	mn = cfg.MinIntervalSeconds
	if mn < 1 {
		mn = defaults.MinIntervalSeconds
	}
	mx = cfg.MaxIntervalSeconds
	if mx <= 0 {
		mx = defaults.MaxIntervalSeconds
	}
	if mx < mn {
		mx = mn
	}
	def = cfg.DefaultIntervalSeconds
	if def <= 0 {
		def = defaults.DefaultIntervalSeconds
	}
	if def < mn {
		def = mn
	}
	if def > mx {
		def = mx
	}
	return def, mn, mx
}

func isAPIPath(path string) bool {
	return path == "/api" || strings.HasPrefix(path, "/api/")
}

// requestIDHeader echoes the chi request ID back on every response so logs
// and client error reports can be correlated.
func (s *Server) requestIDHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id := middleware.GetReqID(r.Context()); id != "" {
			w.Header().Set("X-Request-Id", id)
		}
		next.ServeHTTP(w, r)
	})
}

// securityHeaders adds the hardening headers required on every response.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		next.ServeHTTP(w, r)
	})
}

// cacheControl marks API, health and metrics responses no-store and static
// assets no-cache (the binary's embedded assets change on every deploy).
func (s *Server) cacheControl(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if isAPIPath(p) || p == "/healthz" || p == "/metrics" {
			w.Header().Set("Cache-Control", "no-store")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		next.ServeHTTP(w, r)
	})
}

// recoverer converts handler panics into a logged 500 response: JSON for API
// paths, plain text elsewhere.
func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if rec == http.ErrAbortHandler {
				// Preserve net/http's intentional abort semantics.
				panic(rec)
			}
			s.logger.Error("panic recovered",
				"panic", fmt.Sprint(rec),
				"method", r.Method,
				"path", r.URL.Path,
				"request_id", middleware.GetReqID(r.Context()),
				"stack", string(debug.Stack()),
			)
			if isAPIPath(r.URL.Path) {
				s.writeError(w, http.StatusInternalServerError, codeInternalError, "internal server error", nil)
				return
			}
			http.Error(w, "internal server error", http.StatusInternalServerError)
		}()
		next.ServeHTTP(w, r)
	})
}

// shouldLogRequest limits access logging to API mutations and errors (plus
// failing health checks) so static assets, successful reads, health probes
// and metrics scrapes do not flood the log.
func shouldLogRequest(r *http.Request, status int) bool {
	p := r.URL.Path
	if p == "/healthz" {
		return status >= http.StatusInternalServerError
	}
	if !isAPIPath(p) {
		return false
	}
	if status >= http.StatusBadRequest {
		return true
	}
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch:
		return true
	}
	return false
}

// accessLog logs API mutations and error responses with slog.
func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sr := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		start := time.Now()
		next.ServeHTTP(sr, r)
		if !shouldLogRequest(r, sr.status) {
			return
		}
		ms := float64(time.Since(start).Microseconds()) / 1000
		attrs := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"status", sr.status,
			"duration_ms", math.Round(ms*100) / 100,
			"request_id", middleware.GetReqID(r.Context()),
		}
		switch {
		case sr.status >= http.StatusInternalServerError:
			s.logger.Error("http request", attrs...)
		case sr.status >= http.StatusBadRequest:
			s.logger.Warn("http request", attrs...)
		default:
			s.logger.Info("http request", attrs...)
		}
	})
}

// statusRecorder captures the final response status for logging.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusRecorder) WriteHeader(code int) {
	if code >= 100 && code < 200 {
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

func (w *statusRecorder) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusRecorder) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// newStaticHandler serves the embedded dashboard. Directory listings are
// disabled: only "/" (which resolves to index.html) and real files resolve.
func newStaticHandler(fsys fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(noDirectoryListingFS{fsys: fsys}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}

// noDirectoryListingFS hides every directory except the root from
// http.FileServer so embedded folders such as /css/ never render listings.
type noDirectoryListingFS struct {
	fsys fs.FS
}

func (f noDirectoryListingFS) Open(name string) (fs.File, error) {
	file, err := f.fsys.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if info.IsDir() && name != "." {
		_ = file.Close()
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return file, nil
}
