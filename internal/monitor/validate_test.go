package monitor

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeResolver builds an injectable LookupIPFunc backed by a static table.
// It records every hostname it is asked to resolve.
type fakeResolver struct {
	mu    sync.Mutex
	table map[string][]string
	errs  map[string]error
	calls []string
}

func newFakeResolver(table map[string][]string) *fakeResolver {
	return &fakeResolver{table: table, errs: map[string]error{}}
}

func (f *fakeResolver) lookup(ctx context.Context, host string) ([]net.IPAddr, error) {
	f.mu.Lock()
	f.calls = append(f.calls, host)
	f.mu.Unlock()

	if err, ok := f.errs[host]; ok {
		return nil, err
	}
	ips, ok := f.table[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	out := make([]net.IPAddr, 0, len(ips))
	for _, s := range ips {
		ip := net.ParseIP(s)
		if ip == nil {
			return nil, errors.New("bad test IP " + s)
		}
		out = append(out, net.IPAddr{IP: ip})
	}
	return out, nil
}

func (f *fakeResolver) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func TestValidatorRejectsBadURLs(t *testing.T) {
	resolver := newFakeResolver(map[string][]string{
		// Even if DNS claims these are public, the hostname blocklist wins.
		"localhost":                {"93.184.216.34"},
		"api.localhost":            {"93.184.216.34"},
		"metadata.google.internal": {"93.184.216.34"},
		"metadata":                 {"93.184.216.34"},
		"instance-data":            {"93.184.216.34"},
	})
	v := &Validator{LookupIP: resolver.lookup}
	ctx := context.Background()

	cases := []struct {
		name string
		url  string
		want string // substring of the error message
	}{
		{"empty", "", "required"},
		{"blank", "   \t ", "required"},
		{"too long", "http://1.1.1.1/" + strings.Repeat("a", MaxURLLength), "2048"},
		{"garbage", "not a url at all", "valid URL"},
		{"missing scheme", "1.1.1.1/health", "scheme"},
		{"scheme relative", "//1.1.1.1/health", "scheme"},
		{"ftp scheme", "ftp://1.1.1.1/file", "scheme"},
		{"file scheme", "file:///etc/passwd", "scheme"},
		{"gopher scheme", "gopher://1.1.1.1/", "scheme"},
		{"javascript scheme", "javascript:alert(1)", "scheme"},
		{"opaque http", "http:1.1.1.1/health", "host"},
		{"embedded space", "http://1.1.1.1/health check", "valid URL"},
		{"backslash", `http://1.1.1.1\@8.8.8.8/`, "valid URL"},
		{"user and password", "http://user:secret@1.1.1.1/", "credentials"},
		{"username only", "http://user@1.1.1.1/", "credentials"},
		{"empty username", "https://@1.1.1.1/", "credentials"},
		{"missing host triple slash", "http:///path", "host"},
		{"missing host", "http://", "host"},
		{"missing host with port", "https://:443/", "host"},
		{"bad host characters", "http://exa mple.com/", "valid URL"},
		{"port zero", "http://1.1.1.1:0/", "port"},
		{"port too large", "http://1.1.1.1:65536/", "port"},
		{"port way too large", "http://1.1.1.1:99999/", "port"},
		{"port non numeric", "http://1.1.1.1:abc/", "port"},
		{"port empty", "http://1.1.1.1:/", "port"},
		{"port negative", "http://1.1.1.1:-1/", "port"},
		{"port double colon", "http://1.1.1.1:80:90/", "port"},
		{"port double colon hostname", "http://example.com:80:90/x", "port"},
		{"localhost", "http://localhost/", "not allowed"},
		{"localhost uppercase", "http://LOCALHOST/", "not allowed"},
		{"localhost trailing dot", "http://localhost./", "not allowed"},
		{"subdomain localhost", "http://api.localhost/", "not allowed"},
		{"subdomain localhost trailing dot", "http://API.LOCALHOST./x", "not allowed"},
		{"metadata google", "http://metadata.google.internal/computeMetadata/v1/", "not allowed"},
		{"metadata google trailing dot", "http://metadata.google.internal./", "not allowed"},
		{"metadata short", "http://metadata/", "not allowed"},
		{"instance data", "http://instance-data/latest/", "not allowed"},
		{"ipv6 zone id", "http://[fe80::1%25eth0]/", "not allowed"},
		{"leading dot host", "http://.example.com/", "valid URL"},
		{"double dot host", "http://example..com/", "valid URL"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := v.Validate(ctx, tc.url)
			if err == nil {
				t.Fatalf("Validate(%q) = nil, want error containing %q", tc.url, tc.want)
			}
			var verr *ValidationError
			if !errors.As(err, &verr) {
				t.Fatalf("Validate(%q) error type = %T, want *ValidationError", tc.url, err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Validate(%q) error = %q, want substring %q", tc.url, err.Error(), tc.want)
			}
		})
	}
}

func TestValidatorRejectsDisallowedLiteralIPs(t *testing.T) {
	resolver := newFakeResolver(nil)
	v := &Validator{LookupIP: resolver.lookup}

	blocked := []string{
		// IPv4
		"0.0.0.0", "0.1.2.3", "10.0.0.1", "10.255.255.254",
		"100.64.0.1", "100.127.255.254",
		"127.0.0.1", "127.255.255.254",
		"169.254.169.254", "169.254.0.1",
		"172.16.0.1", "172.31.255.255",
		"192.0.0.1", "192.0.2.1", "192.0.2.255", "192.88.99.1",
		"192.168.0.1", "192.168.255.254",
		"198.18.0.1", "198.19.255.255",
		"198.51.100.1", "203.0.113.1",
		"224.0.0.1", "239.255.255.255",
		"240.0.0.1", "255.255.255.255",
		// IPv6
		"::", "::1", "::127.0.0.1",
		"64:ff9b::a00:1", "100::1",
		"2001::1", "2001:db8::1", "2002:7f00:1::1",
		"fc00::1", "fd12:3456:789a::1",
		"fe80::1", "ff02::1",
		// IPv4-mapped IPv6 must be unwrapped and blocked
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:169.254.169.254",
		"::ffff:192.168.1.1", "::ffff:100.64.0.1",
	}
	for _, host := range blocked {
		var raw string
		if strings.Contains(host, ":") {
			raw = "http://[" + host + "]/"
		} else {
			raw = "http://" + host + "/"
		}
		t.Run(host, func(t *testing.T) {
			err := v.Validate(context.Background(), raw)
			if err == nil {
				t.Fatalf("Validate(%q) = nil, want rejection", raw)
			}
			var verr *ValidationError
			if !errors.As(err, &verr) {
				t.Fatalf("error type = %T, want *ValidationError", err)
			}
		})
	}

	if len(resolver.Calls()) != 0 {
		t.Errorf("literal IP validation should not consult DNS, got calls %v", resolver.Calls())
	}
}

func TestValidatorAllowsPublicLiterals(t *testing.T) {
	v := &Validator{LookupIP: newFakeResolver(nil).lookup}

	allowed := []string{
		"http://1.1.1.1/",
		"https://1.1.1.1/health",
		"HTTPS://8.8.8.8/status?format=json",
		"http://93.184.216.34:8080/health",
		"http://93.184.216.34:65535/x#frag",
		"https://[2606:4700:4700::1111]/",
		"https://[2606:4700:4700::1111]:8443/dns-query",
		// Boundary addresses just outside disallowed ranges.
		"http://100.63.255.255/",
		"http://100.128.0.1/",
		"http://172.15.255.255/",
		"http://172.32.0.1/",
		"http://192.0.1.1/",
		"http://192.88.100.1/",
		"http://198.17.255.255/",
		"http://198.20.0.1/",
		"http://198.51.101.1/",
		"http://203.0.114.1/",
		"http://169.253.255.255/",
		"http://223.255.255.254/",
		"http://[::ffff:8.8.8.8]/",
		// Hostname form of an IPv4 address.
		"http://1.1.1.1:80/",
	}
	for _, raw := range allowed {
		if err := v.Validate(context.Background(), raw); err != nil {
			t.Errorf("Validate(%q) = %v, want nil", raw, err)
		}
	}
}

func TestValidatorResolvesHostnames(t *testing.T) {
	resolver := newFakeResolver(map[string][]string{
		"example.com":        {"93.184.216.34", "2606:2800:220:1:248:1893:25c8:1946"},
		"public.example":     {"1.1.1.1"},
		"internal.example":   {"10.0.0.5"},
		"mixed.example":      {"93.184.216.34", "192.168.1.10"},
		"metadata.example":   {"169.254.169.254"},
		"loop.example":       {"127.0.0.1"},
		"v6loop.example":     {"::1"},
		"ula.example":        {"fd00::1"},
		"doc.example":        {"2001:db8::1"},
		"mapped.example":     {"::ffff:10.0.0.1"},
		"cgnat.example":      {"100.64.1.1"},
		"empty.example":      {},
		"private-v6.example": {"fc00::1", "1.1.1.1"},
	})
	resolver.errs["broken.example"] = &net.DNSError{Err: "server misbehaving", Name: "broken.example", IsTemporary: true}
	v := &Validator{LookupIP: resolver.lookup}
	ctx := context.Background()

	// Public-only resolution passes, and the resolver receives the normalized
	// (lowercase, no trailing dot) hostname.
	if err := v.Validate(ctx, "https://EXAMPLE.com.:8443/health"); err != nil {
		t.Fatalf("Validate(example.com) = %v, want nil", err)
	}
	calls := resolver.Calls()
	if len(calls) != 1 || calls[0] != "example.com" {
		t.Errorf("resolver calls = %v, want [example.com]", calls)
	}
	if err := v.Validate(ctx, "http://public.example/"); err != nil {
		t.Errorf("Validate(public.example) = %v, want nil", err)
	}

	rejected := []string{
		"http://internal.example/",
		"https://mixed.example/",
		"http://metadata.example/latest/meta-data/",
		"http://loop.example/",
		"http://v6loop.example/",
		"http://ula.example/",
		"http://doc.example/",
		"http://mapped.example/",
		"http://cgnat.example/",
		"http://private-v6.example/",
		"http://empty.example/",
		"http://broken.example/",
		"http://unknown.example/",
	}
	for _, raw := range rejected {
		err := v.Validate(ctx, raw)
		if err == nil {
			t.Errorf("Validate(%q) = nil, want rejection", raw)
			continue
		}
		var verr *ValidationError
		if !errors.As(err, &verr) {
			t.Errorf("Validate(%q) error type = %T, want *ValidationError", raw, err)
		}
	}
}

func TestValidatorAllowPrivateIsTestOnlySwitch(t *testing.T) {
	resolver := newFakeResolver(nil)
	v := &Validator{AllowPrivate: true, LookupIP: resolver.lookup}
	ctx := context.Background()

	for _, raw := range []string{
		"http://127.0.0.1:8080/health",
		"http://localhost:9000/",
		"http://10.0.0.5/",
		"http://169.254.169.254/",
		"http://[::1]:8080/",
		"http://internal.example/",
	} {
		if err := v.Validate(ctx, raw); err != nil {
			t.Errorf("Validate(%q) with AllowPrivate = %v, want nil", raw, err)
		}
	}
	if len(resolver.Calls()) != 0 {
		t.Errorf("AllowPrivate validation should not resolve hostnames, got %v", resolver.Calls())
	}
	// Basic URL hygiene still applies even in test mode.
	for _, raw := range []string{"ftp://127.0.0.1/", "http://user:pw@127.0.0.1/", "http://127.0.0.1:0/"} {
		if err := v.Validate(ctx, raw); err == nil {
			t.Errorf("Validate(%q) with AllowPrivate = nil, want error", raw)
		}
	}
}

func TestDisallowedIPBoundaries(t *testing.T) {
	cases := []struct {
		ip   string
		want bool
	}{
		{"1.1.1.1", false},
		{"8.8.4.4", false},
		{"2606:4700:4700::1111", false},
		{"::ffff:8.8.8.8", false},
		{"10.0.0.0", true},
		{"172.16.0.0", true},
		{"172.31.255.255", true},
		{"192.168.1.1", true},
		{"127.0.0.1", true},
		{"0.0.0.0", true},
		{"169.254.169.254", true},
		{"100.64.0.0", true},
		{"100.127.255.255", true},
		{"100.63.255.255", false},
		{"100.128.0.0", false},
		{"198.18.0.0", true},
		{"198.19.255.255", true},
		{"198.20.0.0", false},
		{"192.0.0.0", true},
		{"192.0.0.255", true},
		{"192.0.1.0", false},
		{"192.0.2.1", true},
		{"198.51.100.7", true},
		{"203.0.113.7", true},
		{"224.0.0.1", true},
		{"240.0.0.1", true},
		{"255.255.255.255", true},
		{"::", true},
		{"::1", true},
		{"fc00::", true},
		{"fdff:ffff::1", true},
		{"fe80::1", true},
		{"febf::1", true},
		{"fec0::1", true}, // deprecated site-local, not global unicast
		{"ff02::1", true},
		{"2001:db8::1", true},
		{"2001:db8:ffff::1", true},
		{"::ffff:10.0.0.1", true},
		{"::ffff:127.0.0.1", true},
		{"::ffff:169.254.169.254", true},
		{"::ffff:100.64.0.1", true},
		{"64:ff9b::7f00:1", true},
		{"2002:7f00:1::", true},
		{"100::1", true},
	}
	for _, tc := range cases {
		if got := DisallowedIP(netip.MustParseAddr(tc.ip), false); got != tc.want {
			t.Errorf("DisallowedIP(%s) = %v, want %v", tc.ip, got, tc.want)
		}
	}
	if DisallowedIP(netip.Addr{}, false) != true {
		t.Errorf("invalid Addr must be disallowed")
	}
	if DisallowedIP(netip.MustParseAddr("127.0.0.1"), true) != false {
		t.Errorf("AllowPrivate=true must allow loopback in tests")
	}
}

func TestSafeDialerRejectsDisallowedDestinations(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	t.Run("private literal", func(t *testing.T) {
		d := &SafeDialer{}
		_, err := d.DialContext(ctx, "tcp", "127.0.0.1:80")
		var verr *ValidationError
		if !errors.As(err, &verr) {
			t.Fatalf("DialContext(127.0.0.1) error = %v, want *ValidationError", err)
		}
	})

	t.Run("metadata literal", func(t *testing.T) {
		d := &SafeDialer{}
		_, err := d.DialContext(ctx, "tcp", "169.254.169.254:80")
		var verr *ValidationError
		if !errors.As(err, &verr) {
			t.Fatalf("DialContext(169.254.169.254) error = %v, want *ValidationError", err)
		}
	})

	t.Run("hostname resolves to private at dial time (DNS rebinding)", func(t *testing.T) {
		resolver := newFakeResolver(map[string][]string{"rebind.example": {"127.0.0.1"}})
		d := &SafeDialer{Validator: &Validator{LookupIP: resolver.lookup}, Timeout: time.Second}
		_, err := d.DialContext(ctx, "tcp", "rebind.example:80")
		var verr *ValidationError
		if !errors.As(err, &verr) {
			t.Fatalf("DialContext(rebind.example) error = %v, want *ValidationError", err)
		}
		if err := ctx.Err(); err != nil {
			t.Fatalf("dial must fail before any network timeout: %v", err)
		}
		if calls := resolver.Calls(); len(calls) != 1 || calls[0] != "rebind.example" {
			t.Errorf("resolver calls = %v, want exactly [rebind.example]", calls)
		}
	})

	t.Run("mixed public and private answers are rejected", func(t *testing.T) {
		resolver := newFakeResolver(map[string][]string{"mixed.example": {"93.184.216.34", "10.0.0.7"}})
		d := &SafeDialer{Validator: &Validator{LookupIP: resolver.lookup}, Timeout: time.Second}
		_, err := d.DialContext(ctx, "tcp", "mixed.example:80")
		var verr *ValidationError
		if !errors.As(err, &verr) {
			t.Fatalf("DialContext(mixed.example) error = %v, want *ValidationError", err)
		}
	})

	t.Run("blocked hostname", func(t *testing.T) {
		d := &SafeDialer{}
		_, err := d.DialContext(ctx, "tcp", "localhost:80")
		var verr *ValidationError
		if !errors.As(err, &verr) {
			t.Fatalf("DialContext(localhost) error = %v, want *ValidationError", err)
		}
	})

	t.Run("bad port", func(t *testing.T) {
		d := &SafeDialer{}
		for _, addr := range []string{"1.1.1.1:0", "1.1.1.1:70000", "1.1.1.1:http"} {
			if _, err := d.DialContext(ctx, "tcp", addr); err == nil {
				t.Errorf("DialContext(%q) = nil error, want error", addr)
			}
		}
	})
}

func TestSafeDialerDialsValidatedIPs(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(ln.Addr().String())

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// AllowPrivate dials a loopback IP literal.
	d := &SafeDialer{Validator: &Validator{AllowPrivate: true}, Timeout: time.Second}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", port))
	if err != nil {
		t.Fatalf("DialContext(loopback literal) error = %v", err)
	}
	_ = conn.Close()

	// Trying allowed IPs: the first candidate is unreachable, the second works.
	resolver := newFakeResolver(map[string][]string{
		"multi.test": {"127.0.0.2", "127.0.0.1"},
	})
	d2 := &SafeDialer{Validator: &Validator{AllowPrivate: true, LookupIP: resolver.lookup}, Timeout: 500 * time.Millisecond}
	conn, err = d2.DialContext(ctx, "tcp", net.JoinHostPort("multi.test", port))
	if err != nil {
		t.Fatalf("DialContext(multi.test) error = %v, want fallback to second address", err)
	}
	_ = conn.Close()
}
