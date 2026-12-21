package monitor

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// SafeDialer is the SSRF-hardened dialer used by the HTTP checker. It
// re-resolves the destination hostname at dial time, validates every resolved
// address, and then dials only a validated IP literal (never the hostname
// again), pinning the connection to the addresses that passed the policy.
// This closes DNS-rebinding gaps between URL validation and the actual dial.
type SafeDialer struct {
	// Validator supplies the AllowPrivate flag and LookupIP function. A nil
	// Validator means the strict production policy with the default resolver.
	Validator *Validator
	// Timeout bounds a single dial attempt. Zero relies on the context.
	Timeout time.Duration
	// KeepAlive sets TCP keep-alive probes for established connections.
	KeepAlive time.Duration
}

func (d *SafeDialer) policy() *Validator {
	if d != nil && d.Validator != nil {
		return d.Validator
	}
	return &Validator{}
}

// DialContext implements the signature required by http.Transport.
func (d *SafeDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	v := d.policy()
	allowPrivate := v.AllowPrivate

	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, invalidURL(msgDialHostInvalid)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return nil, invalidURL(msgDialInvalidPort)
	}
	if strings.Contains(host, "%") {
		return nil, invalidURL(msgHostNotAllowed)
	}

	candidates := make([]netip.Addr, 0, 4)

	if addr, err := netip.ParseAddr(host); err == nil {
		addr = addr.Unmap()
		if DisallowedIP(addr, allowPrivate) {
			return nil, invalidURL(msgDialNotAllowed)
		}
		candidates = append(candidates, addr)
	} else {
		norm := NormalizeHost(host)
		if norm == "" {
			return nil, invalidURL(msgDialHostInvalid)
		}
		if !allowPrivate && isBlockedHostname(norm) {
			return nil, invalidURL(msgDialBlockedHost)
		}
		ips, err := v.lookup(ctx, norm)
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w", norm, err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("resolve %s: no addresses found", norm)
		}
		for _, ipAddr := range ips {
			if ipAddr.Zone != "" && !allowPrivate {
				return nil, invalidURL(msgDialNotAllowed)
			}
			addr, ok := netip.AddrFromSlice(ipAddr.IP)
			if !ok {
				return nil, invalidURL(msgDialNotAllowed)
			}
			addr = addr.Unmap()
			if DisallowedIP(addr, allowPrivate) {
				return nil, invalidURL(msgDialNotAllowed)
			}
			candidates = append(candidates, addr)
		}
	}

	nd := &net.Dialer{Timeout: d.Timeout, KeepAlive: d.KeepAlive}
	var lastErr error
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// Dial the validated IP literal with the original port so the
		// resolver is never consulted a second time for this connection.
		conn, err := nd.DialContext(ctx, network, net.JoinHostPort(candidate.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = invalidURL(msgDialNotAllowed)
	}
	return nil, lastErr
}
