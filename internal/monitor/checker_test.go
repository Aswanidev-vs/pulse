package monitor

import (
	"context"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func privateChecker(timeout time.Duration) *Checker {
	return NewChecker(timeout, &Validator{AllowPrivate: true})
}

func TestCheckerStatusClassificationAndUserAgent(t *testing.T) {
	cases := []struct {
		name       string
		path       string
		handler    http.HandlerFunc
		wantUp     bool
		wantStatus int
	}{
		{
			name: "200 is up",
			path: "/ok",
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte("ok"))
			},
			wantUp: true, wantStatus: 200,
		},
		{
			name: "204 is up",
			path: "/no-content",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNoContent)
			},
			wantUp: true, wantStatus: 204,
		},
		{
			name: "399 is up",
			path: "/odd-3xx",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(399)
			},
			wantUp: true, wantStatus: 399,
		},
		{
			name: "302 without Location is final and up",
			path: "/bare-302",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusFound)
			},
			wantUp: true, wantStatus: 302,
		},
		{
			name: "redirect followed to 200",
			path: "/redirect",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/redirect" {
					http.Redirect(w, r, "/ok", http.StatusFound)
					return
				}
				w.WriteHeader(http.StatusOK)
			},
			wantUp: true, wantStatus: 200,
		},
		{
			name: "301 followed to 204",
			path: "/perm",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/perm" {
					http.Redirect(w, r, "/done", http.StatusMovedPermanently)
					return
				}
				w.WriteHeader(http.StatusNoContent)
			},
			wantUp: true, wantStatus: 204,
		},
		{
			name: "404 is down with status",
			path: "/missing",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "nope", http.StatusNotFound)
			},
			wantUp: false, wantStatus: 404,
		},
		{
			name: "500 is down with status",
			path: "/error",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "boom", http.StatusInternalServerError)
			},
			wantUp: false, wantStatus: 500,
		},
		{
			name: "503 is down with status",
			path: "/unavailable",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
			},
			wantUp: false, wantStatus: 503,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotUA atomic.Value
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotUA.Store(r.Header.Get("User-Agent"))
				tc.handler(w, r)
			}))
			defer srv.Close()

			checker := privateChecker(2 * time.Second)
			bg := time.Now().UTC().Add(-time.Second)
			res := checker.Check(context.Background(), srv.URL+tc.path)
			fg := time.Now().UTC().Add(time.Second)

			if res.Up != tc.wantUp {
				t.Errorf("Up = %v, want %v (error=%q status=%v)", res.Up, tc.wantUp, res.Error, res.StatusCode)
			}
			if res.StatusCode == nil {
				t.Fatalf("StatusCode = nil, want %d", tc.wantStatus)
			}
			if *res.StatusCode != tc.wantStatus {
				t.Errorf("StatusCode = %d, want %d", *res.StatusCode, tc.wantStatus)
			}
			if res.Error != "" {
				t.Errorf("Error = %q, want empty for an HTTP response", res.Error)
			}
			if res.LatencyMS <= 0 {
				t.Errorf("LatencyMS = %v, want > 0", res.LatencyMS)
			}
			if res.LatencyMS != round1(res.LatencyMS) {
				t.Errorf("LatencyMS = %v, want one decimal place", res.LatencyMS)
			}
			if res.CheckedAt.Before(bg) || res.CheckedAt.After(fg) {
				t.Errorf("CheckedAt = %v, want within [%v, %v]", res.CheckedAt, bg, fg)
			}
			if res.CheckedAt.Location() != time.UTC {
				t.Errorf("CheckedAt location = %v, want UTC", res.CheckedAt.Location())
			}
			if ua, _ := gotUA.Load().(string); ua != UserAgent {
				t.Errorf("User-Agent = %q, want %q", ua, UserAgent)
			}
		})
	}
}

func TestCheckerFollowsCrossHostRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/final" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/final", http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	res := privateChecker(2*time.Second).Check(context.Background(), origin.URL+"/start")
	if !res.Up || res.StatusCode == nil || *res.StatusCode != http.StatusNoContent {
		t.Fatalf("cross-host redirect result = %+v, want up 204", res)
	}
	if res.Error != "" {
		t.Errorf("Error = %q, want empty", res.Error)
	}
}

func TestCheckerTimeoutIsDownWithoutStatus(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer func() {
		close(release)
		srv.Close()
	}()

	start := time.Now()
	res := privateChecker(80*time.Millisecond).Check(context.Background(), srv.URL+"/slow")
	elapsed := time.Since(start)

	if res.Up {
		t.Fatalf("Up = true, want false on timeout")
	}
	if res.StatusCode != nil {
		t.Errorf("StatusCode = %v, want nil on timeout", *res.StatusCode)
	}
	if !strings.Contains(res.Error, "timed out") {
		t.Errorf("Error = %q, want it to mention timeout", res.Error)
	}
	if res.LatencyMS <= 0 {
		t.Errorf("LatencyMS = %v, want > 0", res.LatencyMS)
	}
	if elapsed > time.Second {
		t.Errorf("timeout check took %v, want well under 1s", elapsed)
	}
}

func TestCheckerNetworkErrorIsDownWithoutStatus(t *testing.T) {
	// Grab a free local port, then close it so connections are refused.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	res := privateChecker(2*time.Second).Check(context.Background(), "http://"+addr+"/health")
	if res.Up {
		t.Fatalf("Up = true, want false for a refused connection")
	}
	if res.StatusCode != nil {
		t.Errorf("StatusCode = %v, want nil", *res.StatusCode)
	}
	if res.Error == "" {
		t.Errorf("Error is empty, want the transport failure reason")
	}
	if strings.Contains(res.Error, "timed out") {
		t.Errorf("Error = %q, did not expect a timeout", res.Error)
	}
	if res.LatencyMS <= 0 {
		t.Errorf("LatencyMS = %v, want > 0", res.LatencyMS)
	}
}

func TestCheckerRejectsDisallowedURLBeforeRequest(t *testing.T) {
	// Strict checker; literal loopback and non-HTTP schemes never touch the network.
	checker := NewChecker(time.Second, &Validator{})
	for _, raw := range []string{"http://127.0.0.1:8080/health", "ftp://1.1.1.1/file", "http://169.254.169.254/latest/meta-data/"} {
		res := checker.Check(context.Background(), raw)
		if res.Up {
			t.Errorf("Check(%q) Up = true, want false", raw)
		}
		if res.StatusCode != nil {
			t.Errorf("Check(%q) StatusCode = %d, want nil", raw, *res.StatusCode)
		}
		if res.Error == "" {
			t.Errorf("Check(%q) Error is empty, want validation reason", raw)
		}
		if res.LatencyMS <= 0 {
			t.Errorf("Check(%q) LatencyMS = %v, want > 0", raw, res.LatencyMS)
		}
	}
}

func TestCheckerBlocksDNSRebindingAtDialTime(t *testing.T) {
	// First lookup (URL validation) returns a public address; the second
	// lookup (dial time inside SafeDialer) returns loopback. The dialer must
	// reject it before any connection attempt.
	var calls atomic.Int32
	lookup := func(ctx context.Context, host string) ([]net.IPAddr, error) {
		n := calls.Add(1)
		if n == 1 {
			return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
		}
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
	}
	checker := NewChecker(time.Second, &Validator{LookupIP: lookup})

	res := checker.Check(context.Background(), "http://rebind.example/health")
	if res.Up {
		t.Fatalf("Up = true, want false for rebound destination")
	}
	if res.StatusCode != nil {
		t.Errorf("StatusCode = %v, want nil", *res.StatusCode)
	}
	if !strings.Contains(res.Error, "blocked") || !strings.Contains(res.Error, "non-public") {
		t.Errorf("Error = %q, want blocked non-public destination message", res.Error)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("lookup calls = %d, want 2 (validate + dial-time re-resolve)", got)
	}
}

// TestCheckerRedirectTargetsAreValidated wires a checker with the strict
// validator and a fake dialer that routes every allowed connection to a local
// httptest server. Redirects to private hostnames must be refused before the
// dialer is reached; redirects to public hostnames are followed normally.
func TestCheckerRedirectTargetsAreValidated(t *testing.T) {
	var secretHits, okHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/to-private":
			http.Redirect(w, r, "http://private.example/secret", http.StatusFound)
		case "/to-public":
			http.Redirect(w, r, "http://public2.example/ok", http.StatusFound)
		case "/secret":
			secretHits.Add(1)
			w.WriteHeader(http.StatusOK)
		case "/ok":
			okHits.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	resolver := newFakeResolver(map[string][]string{
		"public.example":  {"93.184.216.34"},
		"public2.example": {"1.1.1.1"},
		"private.example": {"10.0.0.7"},
	})
	checker := NewChecker(2*time.Second, &Validator{LookupIP: resolver.lookup})
	// Route the dial to the local test server; when AllowPrivate is false the
	// SafeDialer would reject loopback, so this test substitutes only the
	// transport dial while keeping the real CheckRedirect validation.
	checker.client.Transport = &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}

	blocked := checker.Check(context.Background(), "http://public.example/to-private")
	if blocked.Up {
		t.Fatalf("redirect to private host: Up = true, want false")
	}
	if blocked.StatusCode != nil {
		t.Errorf("redirect to private host: StatusCode = %v, want nil", *blocked.StatusCode)
	}
	if !strings.Contains(blocked.Error, "redirect blocked") {
		t.Errorf("redirect to private host: Error = %q, want 'redirect blocked'", blocked.Error)
	}
	if n := secretHits.Load(); n != 0 {
		t.Errorf("private redirect target received %d requests, want 0", n)
	}

	allowed := checker.Check(context.Background(), "http://public.example/to-public")
	if !allowed.Up || allowed.StatusCode == nil || *allowed.StatusCode != http.StatusNoContent {
		t.Fatalf("redirect to public host result = %+v, want up 204", allowed)
	}
	if allowed.Error != "" {
		t.Errorf("redirect to public host: Error = %q, want empty", allowed.Error)
	}
	if n := okHits.Load(); n != 1 {
		t.Errorf("public redirect target hits = %d, want 1", n)
	}
}

func TestCheckerRedirectLimit(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, "/loop", http.StatusFound)
	}))
	defer srv.Close()

	res := privateChecker(2*time.Second).Check(context.Background(), srv.URL+"/loop")
	if res.Up {
		t.Fatalf("Up = true, want false after exceeding redirect limit")
	}
	if res.StatusCode != nil {
		t.Errorf("StatusCode = %v, want nil when redirects are aborted", *res.StatusCode)
	}
	if !strings.Contains(res.Error, "stopped after 5 redirects") {
		t.Errorf("Error = %q, want 'stopped after 5 redirects'", res.Error)
	}
	// 1 initial request + 5 followed redirects; the 6th redirect is refused.
	if got := hits.Load(); got != 6 {
		t.Errorf("server hits = %d, want 6 (initial + 5 redirects)", got)
	}
}

func TestErrorSanitization(t *testing.T) {
	long := strings.Repeat("é", maxErrorLength+50)
	got := sanitizeError("  " + long + "\n")
	if !utf8.ValidString(got) {
		t.Errorf("sanitized error is not valid UTF-8")
	}
	if n := utf8.RuneCountInString(got); n != maxErrorLength {
		t.Errorf("sanitized error rune count = %d, want %d", n, maxErrorLength)
	}
	if sanitizeError("   ") != "unknown error" {
		t.Errorf("blank error should become 'unknown error', got %q", sanitizeError("   "))
	}
	if got := sanitizeError("valid\xff\xfemsg"); !utf8.ValidString(got) {
		t.Errorf("invalid UTF-8 was not repaired: %q", got)
	}
}

func TestLatencyHelpers(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want float64
	}{
		{0, 0.1},
		{10 * time.Microsecond, 0.1},
		{50 * time.Microsecond, 0.1},
		{123456 * time.Microsecond, 123.5},
		{123449 * time.Microsecond, 123.4},
		{100 * time.Millisecond, 100},
		{1500 * time.Microsecond, 1.5},
	}
	for _, tc := range cases {
		if got := latencyMS(tc.in); got != tc.want {
			t.Errorf("latencyMS(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}
