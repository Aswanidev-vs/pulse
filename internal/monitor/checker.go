package monitor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// UserAgent identifies Pulse probes to monitored servers.
	UserAgent = "Pulse-Uptime-Monitor/1.0"

	// maxRedirects is the number of redirects followed before the check fails.
	maxRedirects = 5

	// maxBodyDrain bounds how much of a response body is read so connections
	// can be reused without chasing unbounded or streaming bodies.
	maxBodyDrain = 1 << 20 // 1 MiB

	// maxErrorLength caps recorded error messages (in runes).
	maxErrorLength = 500

	defaultCheckTimeout = 5 * time.Second
)

var (
	// errTooManyRedirects is returned when a redirect chain exceeds maxRedirects.
	errTooManyRedirects = fmt.Errorf("stopped after %d redirects", maxRedirects)
	// errEmptyErrorText replaces an unexpectedly blank error message.
	errEmptyErrorText = errors.New("unknown error")
)

// redirectBlockedError marks a redirect whose target failed SSRF validation.
type redirectBlockedError struct {
	err error
}

func (e *redirectBlockedError) Error() string { return "redirect blocked: " + e.err.Error() }
func (e *redirectBlockedError) Unwrap() error { return e.err }

// CheckResult is the outcome of one HTTP check.
type CheckResult struct {
	// Up is true when a final status in 200..399 was received within timeout.
	Up bool
	// StatusCode is the final HTTP status, or nil when no response arrived
	// (network error, timeout, blocked destination, redirect failure).
	StatusCode *int
	// LatencyMS is the measured duration in milliseconds, rounded to one
	// decimal (minimum 0.1 for any completed attempt).
	LatencyMS float64
	// Error is empty for UP checks and for HTTP 4xx/5xx DOWN results; it
	// carries the sanitized failure reason for transport-level failures.
	Error string
	// CheckedAt is the UTC completion time, truncated to milliseconds.
	CheckedAt time.Time
}

// Checker performs SSRF-safe HTTP GET probes.
type Checker struct {
	timeout   time.Duration
	validator *Validator
	client    *http.Client
}

// NewChecker builds a Checker with the given per-check timeout and URL
// validator. The HTTP client ignores environment proxies and dials only
// through SafeDialer.
func NewChecker(timeout time.Duration, validator *Validator) *Checker {
	if timeout <= 0 {
		timeout = defaultCheckTimeout
	}
	if validator == nil {
		validator = &Validator{}
	}

	dialer := &SafeDialer{
		Validator: validator,
		Timeout:   timeout,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		// Proxy explicitly nil: never route probes through HTTP_PROXY et al.
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	c := &Checker{timeout: timeout, validator: validator}
	c.client = &http.Client{
		Timeout:       timeout,
		Transport:     transport,
		CheckRedirect: c.checkRedirect,
	}
	return c
}

// checkRedirect enforces the redirect hop limit and re-validates every
// redirect target with the full SSRF policy before it is requested.
func (c *Checker) checkRedirect(req *http.Request, via []*http.Request) error {
	// via holds the requests already issued; len(via) > 5 means five
	// redirects were already followed, so the sixth is refused.
	if len(via) > maxRedirects {
		return errTooManyRedirects
	}
	if err := c.validator.Validate(req.Context(), req.URL.String()); err != nil {
		return &redirectBlockedError{err: err}
	}
	return nil
}

// Check probes rawURL once. It never panics on transport errors: every
// failure mode is reported as a DOWN CheckResult. The parent context bounds
// the whole probe together with the checker's own configured timeout.
func (c *Checker) Check(ctx context.Context, rawURL string) CheckResult {
	start := time.Now()
	fail := func(message string) CheckResult {
		return CheckResult{
			Up:         false,
			StatusCode: nil,
			LatencyMS:  latencyMS(time.Since(start)),
			Error:      sanitizeError(message),
			CheckedAt:  time.Now().UTC().Truncate(time.Millisecond),
		}
	}

	target := strings.TrimSpace(rawURL)
	if err := c.validator.Validate(ctx, target); err != nil {
		return fail(err.Error())
	}

	checkCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(checkCtx, http.MethodGet, target, nil)
	if err != nil {
		return fail(err.Error())
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "*/*")

	resp, err := c.client.Do(req)
	if err != nil {
		return fail(c.formatClientError(err))
	}
	defer resp.Body.Close()

	// Drain a bounded amount of the body so the connection can be reused;
	// the status line has already been received within the timeout.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBodyDrain))
	elapsed := time.Since(start)

	status := resp.StatusCode
	return CheckResult{
		Up:         status >= 200 && status <= 399,
		StatusCode: &status,
		LatencyMS:  latencyMS(elapsed),
		Error:      "",
		CheckedAt:  time.Now().UTC().Truncate(time.Millisecond),
	}
}

// CloseIdleConnections releases pooled keep-alive connections.
func (c *Checker) CloseIdleConnections() {
	c.client.CloseIdleConnections()
}

// formatClientError turns a client.Do error into a concise, user-safe message.
func (c *Checker) formatClientError(err error) string {
	var blocked *redirectBlockedError
	if errors.As(err, &blocked) {
		return blocked.Error()
	}
	if errors.Is(err, errTooManyRedirects) {
		return errTooManyRedirects.Error()
	}
	if isTimeoutError(err) {
		return fmt.Sprintf("request timed out after %s", c.timeout)
	}
	var validation *ValidationError
	if errors.As(err, &validation) {
		// Raised by SafeDialer at dial time (e.g. DNS rebinding to a private IP).
		return "blocked: " + validation.Reason
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return urlErr.Err.Error()
	}
	return err.Error()
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// latencyMS converts a duration to milliseconds rounded to one decimal and
// floored at 0.1 so a completed attempt always reports a positive latency.
func latencyMS(d time.Duration) float64 {
	ms := float64(d) / float64(time.Millisecond)
	rounded := math.Round(ms*10) / 10
	if rounded < 0.1 {
		return 0.1
	}
	return rounded
}

// sanitizeError normalizes an error string for storage: trims whitespace,
// guarantees valid UTF-8 and truncates to maxErrorLength runes.
func sanitizeError(message string) string {
	s := strings.TrimSpace(message)
	if s == "" {
		return errEmptyErrorText.Error()
	}
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	if utf8.RuneCountInString(s) > maxErrorLength {
		s = string([]rune(s)[:maxErrorLength])
	}
	return s
}
