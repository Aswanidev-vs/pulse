package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"pulse/internal/storage"
)

const (
	// healthPingTimeout bounds the database ping behind /healthz.
	healthPingTimeout = 2 * time.Second
	// gaugeRefreshTimeout bounds the stats query used to refresh gauges after deletes.
	gaugeRefreshTimeout = 3 * time.Second
)

// isValidMonitorID reports whether id parses as a UUID.
func isValidMonitorID(id string) bool {
	if id == "" {
		return false
	}
	_, err := uuid.Parse(id)
	return err == nil
}

// handleListMonitors serves GET /api/monitors.
func (s *Server) handleListMonitors(w http.ResponseWriter, r *http.Request) {
	summaries, err := s.store.ListMonitorSummaries(r.Context())
	if err != nil {
		s.internalError(w, r, "list monitors", err)
		return
	}
	views := make([]MonitorView, 0, len(summaries))
	for _, sum := range summaries {
		views = append(views, toMonitorView(sum))
	}
	s.writeJSON(w, http.StatusOK, monitorListResponse{
		Monitors:    views,
		GeneratedAt: nowTimestamp(),
	})
}

// handleCreateMonitor serves POST /api/monitors.
func (s *Server) handleCreateMonitor(w http.ResponseWriter, r *http.Request) {
	var req *monitorRequest
	if !s.decodeJSONBody(w, r, &req) {
		return
	}
	if req == nil {
		s.writeError(w, http.StatusBadRequest, codeInvalidJSON, "request body must be a JSON object", nil)
		return
	}
	input, fields := s.validateMonitorRequest(r, *req)
	if len(fields) > 0 {
		s.writeError(w, http.StatusUnprocessableEntity, codeValidation, "monitor validation failed", fields)
		return
	}

	mon, err := s.store.CreateMonitor(r.Context(), input.Name, input.URL, input.IntervalSeconds)
	if err != nil {
		s.internalError(w, r, "create monitor", err)
		return
	}
	if s.scheduler != nil {
		if err := s.scheduler.Schedule(r.Context(), mon); err != nil {
			s.logger.Warn("failed to schedule new monitor", "monitor_id", mon.ID, "error", err)
		}
	}

	w.Header().Set("Location", "/api/monitors/"+mon.ID)
	// A newly created monitor has no checks yet: pending with empty recent_checks.
	s.writeJSON(w, http.StatusCreated, toMonitorView(storage.MonitorSummary{Monitor: mon}))
}

// handleGetMonitor serves GET /api/monitors/{id}.
func (s *Server) handleGetMonitor(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !isValidMonitorID(id) {
		s.writeError(w, http.StatusBadRequest, codeInvalidID, "monitor id must be a valid UUID", nil)
		return
	}
	sum, err := s.store.GetMonitorSummary(r.Context(), id)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			s.writeNotFound(w)
			return
		}
		s.internalError(w, r, "get monitor", err)
		return
	}
	s.writeJSON(w, http.StatusOK, toMonitorView(sum))
}

// handleUpdateMonitor serves PUT /api/monitors/{id}.
func (s *Server) handleUpdateMonitor(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !isValidMonitorID(id) {
		s.writeError(w, http.StatusBadRequest, codeInvalidID, "monitor id must be a valid UUID", nil)
		return
	}
	var req *monitorRequest
	if !s.decodeJSONBody(w, r, &req) {
		return
	}
	if req == nil {
		s.writeError(w, http.StatusBadRequest, codeInvalidJSON, "request body must be a JSON object", nil)
		return
	}
	input, fields := s.validateMonitorRequest(r, *req)
	if len(fields) > 0 {
		s.writeError(w, http.StatusUnprocessableEntity, codeValidation, "monitor validation failed", fields)
		return
	}

	updated, err := s.store.UpdateMonitor(r.Context(), id, input.Name, input.URL, input.IntervalSeconds)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			s.writeNotFound(w)
			return
		}
		s.internalError(w, r, "update monitor", err)
		return
	}
	if s.scheduler != nil {
		// Rescheduling replaces the cron entry and triggers an immediate check.
		if err := s.scheduler.Schedule(r.Context(), updated); err != nil {
			s.logger.Warn("failed to reschedule updated monitor", "monitor_id", updated.ID, "error", err)
		}
	}

	sum, err := s.store.GetMonitorSummary(r.Context(), id)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			s.writeNotFound(w)
			return
		}
		s.internalError(w, r, "load updated monitor", err)
		return
	}
	s.writeJSON(w, http.StatusOK, toMonitorView(sum))
}

// handleDeleteMonitor serves DELETE /api/monitors/{id}.
func (s *Server) handleDeleteMonitor(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !isValidMonitorID(id) {
		s.writeError(w, http.StatusBadRequest, codeInvalidID, "monitor id must be a valid UUID", nil)
		return
	}
	if err := s.store.DeleteMonitor(r.Context(), id); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			s.writeNotFound(w)
			return
		}
		s.internalError(w, r, "delete monitor", err)
		return
	}
	if s.scheduler != nil {
		if err := s.scheduler.Unschedule(r.Context(), id); err != nil {
			s.logger.Warn("failed to unschedule deleted monitor", "monitor_id", id, "error", err)
		}
	}
	s.refreshGauges(r.Context())
	w.WriteHeader(http.StatusNoContent)
}

// handleListChecks serves GET /api/monitors/{id}/checks?limit=50.
func (s *Server) handleListChecks(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !isValidMonitorID(id) {
		s.writeError(w, http.StatusBadRequest, codeInvalidID, "monitor id must be a valid UUID", nil)
		return
	}
	limit, limitErr := parseLimit(r)
	if limitErr != "" {
		s.writeError(w, http.StatusUnprocessableEntity, codeValidation, "invalid query parameter", map[string]string{"limit": limitErr})
		return
	}
	checks, err := s.store.ListChecks(r.Context(), id, limit)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			s.writeNotFound(w)
			return
		}
		s.internalError(w, r, "list checks", err)
		return
	}
	s.writeJSON(w, http.StatusOK, checkListResponse{Checks: toCheckViews(checks)})
}

// handleStats serves GET /api/stats.
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	st, err := s.store.Stats(r.Context())
	if err != nil {
		s.internalError(w, r, "stats", err)
		return
	}
	s.writeJSON(w, http.StatusOK, toStatsResponse(st))
}

// handleHealthz serves GET /healthz: 200 when SQLite answers, 503 otherwise.
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), healthPingTimeout)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		s.logger.Warn("health check failed", "error", err)
		s.writeJSON(w, http.StatusServiceUnavailable, degradedResponse{Status: "degraded"})
		return
	}
	s.writeJSON(w, http.StatusOK, healthResponse{
		Status:  "ok",
		Version: s.version,
		Time:    nowTimestamp(),
	})
}

// handleAPINotFound writes the JSON 404 envelope for unknown /api routes.
func (s *Server) handleAPINotFound(w http.ResponseWriter, r *http.Request) {
	s.writeNotFound(w)
}

// handleAPIMethodNotAllowed writes the JSON 405 envelope for unsupported
// methods on known /api routes.
func (s *Server) handleAPIMethodNotAllowed(w http.ResponseWriter, r *http.Request) {
	s.writeError(w, http.StatusMethodNotAllowed, codeMethodNotAllowed, "method not allowed", nil)
}

// refreshGauges recomputes the aggregate monitor gauges after a deletion so
// pulse_monitor_up and pulse_monitors_total stay current even when no
// scheduler is wired in.
func (s *Server) refreshGauges(ctx context.Context) {
	statsCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), gaugeRefreshTimeout)
	defer cancel()
	st, err := s.store.Stats(statsCtx)
	if err != nil {
		s.logger.Warn("failed to refresh monitor gauges", "error", err)
		return
	}
	s.metrics.SetMonitorGauges(st.Up, st.TotalMonitors)
}
