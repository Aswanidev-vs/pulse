package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5/middleware"
)

const (
	// maxRequestBodyBytes caps POST/PUT request bodies.
	maxRequestBodyBytes = 64 << 10 // 64 KiB

	// maxNameLength is the maximum monitor name length in Unicode code points.
	maxNameLength = 80

	// validationTimeout bounds blocking DNS resolution during URL validation.
	validationTimeout = 3 * time.Second

	defaultChecksLimit = 50
	minChecksLimit     = 1
	maxChecksLimit     = 200
)

// Error codes used in the consistent error envelope.
const (
	codeInvalidJSON      = "invalid_json"
	codeUnsupportedMedia = "unsupported_media_type"
	codeValidation       = "validation_error"
	codeInvalidID        = "invalid_id"
	codeNotFound         = "not_found"
	codeMethodNotAllowed = "method_not_allowed"
	codeInternalError    = "internal_error"
)

// errorBody is the "error" object of the error envelope.
type errorBody struct {
	Code    string            `json:"code"`
	Message string            `json:"message"`
	Fields  map[string]string `json:"fields,omitempty"`
}

// errorEnvelope is the single error shape returned by every API endpoint.
type errorEnvelope struct {
	Error errorBody `json:"error"`
}

// monitorRequest is the POST/PUT body. IntervalSeconds is a pointer so an
// omitted (or null) value is distinguishable from an explicit number.
type monitorRequest struct {
	Name            string `json:"name"`
	URL             string `json:"url"`
	IntervalSeconds *int   `json:"interval_seconds"`
}

// validatedMonitor holds the normalized, policy-compliant monitor fields.
type validatedMonitor struct {
	Name            string
	URL             string
	IntervalSeconds int
}

// writeJSON marshals payload and writes it with the given status code.
func (s *Server) writeJSON(w http.ResponseWriter, status int, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		s.logger.Error("failed to marshal JSON response", "error", err)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"code":"internal_error","message":"internal server error"}}`))
		return
	}
	body = append(body, '\n')
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// writeError writes the consistent error envelope. fields may be nil, in
// which case the "fields" key is omitted.
func (s *Server) writeError(w http.ResponseWriter, status int, code, message string, fields map[string]string) {
	s.writeJSON(w, status, errorEnvelope{Error: errorBody{
		Code:    code,
		Message: message,
		Fields:  fields,
	}})
}

// writeNotFound writes the standard 404 error envelope.
func (s *Server) writeNotFound(w http.ResponseWriter) {
	s.writeError(w, http.StatusNotFound, codeNotFound, "resource not found", nil)
}

// internalError logs the underlying error and returns an opaque 500 envelope.
func (s *Server) internalError(w http.ResponseWriter, r *http.Request, operation string, err error) {
	s.logger.Error("request failed",
		"operation", operation,
		"error", err,
		"method", r.Method,
		"path", r.URL.Path,
		"request_id", middleware.GetReqID(r.Context()),
	)
	s.writeError(w, http.StatusInternalServerError, codeInternalError, "internal server error", nil)
}

// isJSONContentType reports whether the request declares application/json
// (parameters such as charset=utf-8 are accepted).
func isJSONContentType(r *http.Request) bool {
	raw := r.Header.Get("Content-Type")
	if raw == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(raw)
	if err != nil {
		return false
	}
	return strings.EqualFold(mediaType, "application/json")
}

// decodeJSONBody enforces the JSON content type, the 64 KiB body limit and
// strict field matching (unknown fields are rejected), then decodes exactly
// one JSON value into dst. On failure it writes the error response and
// returns false.
func (s *Server) decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if !isJSONContentType(r) {
		s.writeError(w, http.StatusUnsupportedMediaType, codeUnsupportedMedia, "Content-Type must be application/json", nil)
		return false
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		switch {
		case errors.As(err, &maxErr):
			s.writeError(w, http.StatusBadRequest, codeInvalidJSON, "request body must not exceed 64 KiB", nil)
		case errors.Is(err, io.EOF):
			s.writeError(w, http.StatusBadRequest, codeInvalidJSON, "request body must not be empty", nil)
		case strings.Contains(err.Error(), "unknown field"):
			s.writeError(w, http.StatusBadRequest, codeInvalidJSON, "request body contains an unknown field; allowed fields are name, url and interval_seconds", nil)
		default:
			s.writeError(w, http.StatusBadRequest, codeInvalidJSON, "request body is not valid JSON", nil)
		}
		return false
	}

	// Anything other than trailing whitespace (EOF) after the first value is
	// a malformed body.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			s.writeError(w, http.StatusBadRequest, codeInvalidJSON, "request body must not exceed 64 KiB", nil)
			return false
		}
		s.writeError(w, http.StatusBadRequest, codeInvalidJSON, "request body must contain a single JSON object", nil)
		return false
	}
	return true
}

// validateMonitorRequest trims and validates the fields of req. It returns
// either a normalized input or a map of field errors keyed by JSON field name.
func (s *Server) validateMonitorRequest(r *http.Request, req monitorRequest) (validatedMonitor, map[string]string) {
	fields := make(map[string]string)

	name := strings.TrimSpace(req.Name)
	switch {
	case name == "":
		fields["name"] = "name is required"
	case utf8.RuneCountInString(name) > maxNameLength:
		fields["name"] = fmt.Sprintf("name must be %d characters or fewer", maxNameLength)
	}

	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		fields["url"] = "url is required"
	} else {
		ctx, cancel := context.WithTimeout(r.Context(), validationTimeout)
		err := s.validator.Validate(ctx, rawURL)
		cancel()
		if err != nil {
			fields["url"] = err.Error()
		}
	}

	interval := s.defaultInterval
	if req.IntervalSeconds != nil && *req.IntervalSeconds != 0 {
		interval = *req.IntervalSeconds
	}
	if interval < s.minInterval || interval > s.maxInterval {
		fields["interval_seconds"] = fmt.Sprintf("interval_seconds must be between %d and %d", s.minInterval, s.maxInterval)
	}

	if len(fields) > 0 {
		return validatedMonitor{}, fields
	}
	return validatedMonitor{Name: name, URL: rawURL, IntervalSeconds: interval}, nil
}

// parseLimit parses the optional ?limit= query parameter for the checks
// endpoint. It returns a non-empty message when the value is invalid.
func parseLimit(r *http.Request) (int, string) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return defaultChecksLimit, ""
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < minChecksLimit || n > maxChecksLimit {
		return 0, fmt.Sprintf("limit must be an integer between %d and %d", minChecksLimit, maxChecksLimit)
	}
	return n, ""
}

// jsonTimeLayout is a fixed-width UTC RFC3339 timestamp with millisecond
// precision, matching the storage format and the documented API examples.
const jsonTimeLayout = "2006-01-02T15:04:05.000Z"

// formatTimestamp renders t as a UTC RFC3339 timestamp with millisecond
// precision. Rounding/truncation to milliseconds happens in storage, so API
// timestamps are byte-identical to the stored values.
func formatTimestamp(t time.Time) string {
	return t.UTC().Truncate(time.Millisecond).Format(jsonTimeLayout)
}
