// Package monitor implements SSRF-safe URL validation, the HTTP uptime
// checker and the cron-driven monitoring engine.
package monitor

import (
	"context"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// MaxURLLength is the longest accepted monitor URL (in bytes, after trimming).
const MaxURLLength = 2048

// LookupIPFunc resolves a hostname to IP addresses. Its signature matches
// net.Resolver.LookupIPAddr so tests can inject a deterministic resolver.
type LookupIPFunc func(ctx context.Context, host string) ([]net.IPAddr, error)

// ValidationError explains why a URL cannot be monitored. Its message is
// written for humans and is safe to return to API clients.
type ValidationError struct {
	Reason string
}

func (e *ValidationError) Error() string { return e.Reason }

func invalidURL(reason string) error { return &ValidationError{Reason: reason} }

const (
	msgURLRequired      = "url is required"
	msgURLInvalid       = "url is not a valid URL"
	msgScheme           = "url scheme must be http or https"
	msgCredentials      = "url must not include credentials"
	msgNoHost           = "url must include a host"
	msgBadPort          = "url port must be a number between 1 and 65535"
	msgHostNotAllowed   = "url host is not allowed"
	msgNotPublic        = "url host must be a public internet address"
	msgResolvesPrivate  = "url host resolves to a non-public address"
	msgUnresolvable     = "url host could not be resolved"
	msgDialNotAllowed   = "connection to a non-public address is not allowed"
	msgDialBlockedHost  = "connection to this host is not allowed"
	msgDialHostInvalid  = "url host is not valid"
	msgDialInvalidPort  = "invalid destination port"
	msgTooLongURLFormat = "url must be at most 2048 characters"
)

// blockedHostnames are rejected by name before any DNS lookup. "localhost" is
// additionally matched as a suffix (".localhost") to cover RFC 6761 names.
var blockedHostnames = map[string]struct{}{
	"localhost":                {},
	"metadata.google.internal": {},
	"metadata":                 {},
	"instance-data":            {},
}

// disallowedPrefixes lists IPv4 and IPv6 ranges that must never be contacted
// by an uptime probe. Loopback, unspecified, link-local and multicast ranges
// are also caught by netip.Addr.IsGlobalUnicast before this table is checked;
// the explicit entries keep the policy readable and independent of netip
// helper semantics.
var disallowedPrefixes = []netip.Prefix{
	// IPv4
	netip.MustParsePrefix("0.0.0.0/8"),       // "this" network / unspecified
	netip.MustParsePrefix("10.0.0.0/8"),      // RFC 1918 private
	netip.MustParsePrefix("100.64.0.0/10"),   // RFC 6598 CGNAT
	netip.MustParsePrefix("127.0.0.0/8"),     // loopback
	netip.MustParsePrefix("169.254.0.0/16"),  // link-local, includes 169.254.169.254 metadata
	netip.MustParsePrefix("172.16.0.0/12"),   // RFC 1918 private
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1 documentation
	netip.MustParsePrefix("192.88.99.0/24"),  // deprecated 6to4 relay anycast
	netip.MustParsePrefix("192.168.0.0/16"),  // RFC 1918 private
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2 documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3 documentation
	netip.MustParsePrefix("224.0.0.0/4"),     // multicast
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved + broadcast 255.255.255.255
	// IPv6
	netip.MustParsePrefix("::/128"),         // unspecified
	netip.MustParsePrefix("::1/128"),        // loopback
	netip.MustParsePrefix("::/96"),          // deprecated IPv4-compatible addresses
	netip.MustParsePrefix("64:ff9b::/96"),   // NAT64 well-known prefix (embeds IPv4)
	netip.MustParsePrefix("64:ff9b:1::/48"), // NAT64 local-use prefix
	netip.MustParsePrefix("100::/64"),       // discard-only
	netip.MustParsePrefix("2001::/23"),      // IETF protocol assignments (Teredo, benchmarking, ORCHID)
	netip.MustParsePrefix("2001:db8::/32"),  // documentation
	netip.MustParsePrefix("2002::/16"),      // 6to4 (embeds IPv4)
	netip.MustParsePrefix("fc00::/7"),       // unique local (ULA)
	netip.MustParsePrefix("fe80::/10"),      // link-local
	netip.MustParsePrefix("fec0::/10"),      // deprecated site-local
	netip.MustParsePrefix("ff00::/8"),       // multicast
}

// Validator enforces Pulse's outbound URL policy.
//
// The zero value is the production policy: only http/https URLs without
// credentials whose host resolves exclusively to public unicast addresses are
// accepted. AllowPrivate and LookupIP exist for tests only; production wiring
// (main and the API) always leaves AllowPrivate false.
type Validator struct {
	// AllowPrivate disables destination restrictions (hostname blocklist and
	// IP range checks) so tests can probe httptest servers on loopback.
	AllowPrivate bool
	// LookupIP overrides DNS resolution. nil uses net.DefaultResolver.
	LookupIP LookupIPFunc
}

// lookup resolves host with the injected resolver or the default resolver.
func (v *Validator) lookup(ctx context.Context, host string) ([]net.IPAddr, error) {
	if v != nil && v.LookupIP != nil {
		return v.LookupIP(ctx, host)
	}
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

// NormalizeHost lowercases a hostname and strips trailing dots. It returns ""
// when the result is not a usable hostname (empty, leading dot or "..").
func NormalizeHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimRight(h, ".")
	if h == "" || strings.HasPrefix(h, ".") || strings.Contains(h, "..") {
		return ""
	}
	return h
}

// isBlockedHostname reports whether a normalized hostname is on the static
// SSRF blocklist.
func isBlockedHostname(host string) bool {
	if _, ok := blockedHostnames[host]; ok {
		return true
	}
	return strings.HasSuffix(host, ".localhost")
}

// DisallowedIP reports whether ip must not be contacted. IPv4-mapped IPv6
// addresses are unwrapped and evaluated as IPv4. When allowPrivate is true
// every syntactically valid IP is allowed (tests only).
func DisallowedIP(ip netip.Addr, allowPrivate bool) bool {
	if !ip.IsValid() {
		return true
	}
	if allowPrivate {
		return false
	}
	ip = ip.Unmap()
	for _, p := range disallowedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	if !ip.IsGlobalUnicast() {
		// Unspecified, loopback, link-local, multicast and broadcast.
		return true
	}
	return false
}

// Validate checks rawURL against the outbound policy. When the host is a
// hostname it blocks on DNS resolution, so callers should pass a context with
// a short deadline.
func (v *Validator) Validate(ctx context.Context, rawURL string) error {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return invalidURL(msgURLRequired)
	}
	if len(raw) > MaxURLLength {
		return invalidURL(msgTooLongURLFormat)
	}
	// Backslashes and embedded whitespace are never valid in the URLs Pulse
	// accepts; rejecting them early avoids parser differentials.
	if strings.ContainsAny(raw, "\\ \t\r\n") {
		return invalidURL(msgURLInvalid)
	}

	u, err := url.Parse(raw)
	if err != nil {
		// Go 1.27+ rejects malformed authorities such as ":80:90" during
		// parsing; keep the specific, actionable port message for those.
		if strings.Contains(strings.ToLower(err.Error()), "port") {
			return invalidURL(msgBadPort)
		}
		return invalidURL(msgURLInvalid)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return invalidURL(msgScheme)
	}
	if u.Opaque != "" {
		// e.g. "http:example.com" parses with an opaque body and no host.
		return invalidURL(msgNoHost)
	}
	if u.User != nil {
		return invalidURL(msgCredentials)
	}
	host := u.Hostname()
	if host == "" {
		return invalidURL(msgNoHost)
	}
	if strings.HasSuffix(u.Host, ":") {
		// Empty port such as "http://example.com:/".
		return invalidURL(msgBadPort)
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return invalidURL(msgBadPort)
		}
	}
	if strings.Contains(host, "%") {
		// IPv6 zone identifiers (e.g. fe80::1%eth0) are not allowed.
		return invalidURL(msgHostNotAllowed)
	}
	// Hostname() strips the brackets from IPv6 literals, so any remaining
	// colon in the host is either part of a valid IPv6 literal or a
	// malformed authority such as "http://1.1.1.1:80:90/" (which url.Parse
	// accepts with Hostname() "1.1.1.1:80"). Reject the latter.
	if strings.Contains(host, ":") {
		if _, err := netip.ParseAddr(host); err != nil {
			return invalidURL(msgBadPort)
		}
	}
	if strings.ContainsAny(host, "[]") {
		return invalidURL(msgURLInvalid)
	}

	norm := NormalizeHost(host)
	if norm == "" {
		return invalidURL(msgURLInvalid)
	}

	allowPrivate := v != nil && v.AllowPrivate
	if allowPrivate {
		return nil
	}

	if isBlockedHostname(norm) {
		return invalidURL(msgHostNotAllowed)
	}

	if addr, err := netip.ParseAddr(norm); err == nil {
		if DisallowedIP(addr, false) {
			return invalidURL(msgNotPublic)
		}
		return nil
	}

	ips, err := v.lookup(ctx, norm)
	if err != nil || len(ips) == 0 {
		return invalidURL(msgUnresolvable)
	}
	// Every resolved address must be allowed: if ANY address is private or
	// reserved the whole host is rejected, which defeats round-robin DNS
	// tricks that mix public and internal answers.
	for _, ipAddr := range ips {
		if ipAddr.Zone != "" {
			return invalidURL(msgResolvesPrivate)
		}
		addr, ok := netip.AddrFromSlice(ipAddr.IP)
		if !ok || DisallowedIP(addr.Unmap(), false) {
			return invalidURL(msgResolvesPrivate)
		}
	}
	return nil
}
