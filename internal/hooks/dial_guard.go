package hooks

import (
	"context"
	"errors"
	"fmt"
	"net"
)

// RefusalError is the guard's refusal of an address the policy holds
// internal. A caller that wraps the guard (the viewer download names the
// redirect hop it was refusing) finds it with errors.As; its text is the
// whole message.
type RefusalError struct{ text string }

// Error returns the refusal's text.
func (e *RefusalError) Error() string { return e.text }

// refuse builds a *RefusalError from a format and its arguments.
func refuse(format string, args ...any) error {
	return &RefusalError{text: fmt.Sprintf(format, args...)}
}

// dialFunc is the shape http.Transport.DialContext expects. Naming it
// lets the guard wrap a real dialer in production and a stub in tests.
type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// ResolveFunc resolves a host name to its addresses. The guard calls it
// for every connection to a name; tests pass one that answers invented
// names, so no test asks a real resolver anything.
type ResolveFunc func(ctx context.Context, host string) ([]net.IP, error)

// DialGuard is a DialContext that applies the SSRF address policy to the
// addresses a call actually connects to.
//
// ValidateURL checks a hook URL when it is configured: it resolves the
// host name and rejects internal addresses. A name can answer otherwise
// by the time a call goes out — as a deliberate DNS rebinding attack, or
// simply because a short-TTL record changed. A check that does not run
// on the address being dialed is advisory.
//
// SECURITY: this is the check that is not advisory. Go's http.Transport
// calls DialContext with the URL's "host:port", before any resolution.
// For a name, the guard resolves it itself, checks every address the
// answer holds, and dials only those checked addresses, so there is no
// window left for the answer to change between the check and the
// connection. One internal address among the answers refuses the call,
// so the client cannot fall through to it after a public one fails. The
// request keeps the name in its Host header and as the TLS server name:
// http.Transport takes both from the URL, never from the address dialed.
//
// The zero value is the production guard: the system resolver, the
// internal address classes, a plain net.Dialer.
type DialGuard struct {
	// Resolve answers a host name's addresses; nil uses the resolver
	// ValidateURL uses.
	Resolve ResolveFunc
	// AddressReason says why an address is internal, or "" for one that
	// looks public; nil uses the internal address classes. A test that
	// needs a loopback receiver to count as public passes its own.
	AddressReason func(net.IP) string
	// Dial connects to one checked "ip:port"; nil uses net.Dialer.
	Dial dialFunc
}

// DialContext checks the address of one connection and dials it. It has
// the shape http.Transport.DialContext expects.
//
// Errors flow back to http.Client.Do, which wraps them in a *url.Error
// ("Get \"<url>\": <this error>"); the dispatcher logs that text as the
// hook_failed record's error.
func (g DialGuard) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("refusing to connect to %q: %w", address, err)
	}
	reasonOf := g.AddressReason
	if reasonOf == nil {
		reasonOf = internalIPReason
	}
	dial := g.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	if ip := net.ParseIP(host); ip != nil {
		if reason := reasonOf(ip); reason != "" {
			return nil, refuse("refusing to connect to %s: it %s", address, reason)
		}
		return dial(ctx, network, address)
	}
	ips, err := g.lookup(ctx, host)
	if err != nil {
		// Go's own dialer reports a failed lookup as a *net.OpError
		// around the *net.DNSError: "dial tcp: lookup <host>: <reason>".
		return nil, &net.OpError{Op: "dial", Net: network, Err: err}
	}
	// INVARIANT: every address is checked before any is dialed.
	for _, ip := range ips {
		if reason := reasonOf(ip); reason != "" {
			return nil, refuse("refusing to connect to %q: it resolved to %s, which %s", address, ip, reason)
		}
	}
	return dialInOrder(ctx, dial, network, ips, port)
}

// lookup resolves host within DNSResolveTimeout (the bound ValidateURL
// uses) and returns its error as a *net.DNSError, so the caller's text
// is Go's own whatever resolver answered.
func (g DialGuard) lookup(ctx context.Context, host string) ([]net.IP, error) {
	resolve := g.Resolve
	if resolve == nil {
		resolve = resolveHostFunc
	}
	// The derived context ends at the earlier of the request's deadline
	// and the DNS bound; cancel releases its timer as soon as the lookup
	// returns, whichever way it ends.
	ctx, cancel := context.WithTimeout(ctx, DNSResolveTimeout)
	defer cancel()
	ips, err := resolve(ctx, host)
	if err == nil && len(ips) == 0 {
		err = errors.New("no such host")
	}
	if err == nil {
		return ips, nil
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return nil, dnsErr
	}
	if ctx.Err() != nil {
		return nil, &net.DNSError{Err: "i/o timeout", Name: host, IsTimeout: true}
	}
	return nil, &net.DNSError{Err: err.Error(), Name: host}
}

// dialInOrder dials the checked addresses one after another, in the
// order the resolver gave them, and returns the first connection that
// succeeds. When every one fails it returns the first failure, as Go's
// own dialer does for a name with several addresses.
func dialInOrder(ctx context.Context, dial dialFunc, network string, ips []net.IP, port string) (net.Conn, error) {
	var first error
	for _, ip := range ips {
		conn, err := dial(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		if first == nil {
			first = err
		}
		// A cancelled or expired request ends the attempts at once.
		if ctx.Err() != nil {
			break
		}
	}
	return nil, first
}

// guardedDialer is the dispatcher's DialContext: the guard with the
// given resolver and dialer (nil for the production ones), or no guard
// at all when the operator opted in with RX_ALLOW_INTERNAL_HOOKS.
//
// allowInternal is the same opt-in ValidateURL honors. An operator who
// deliberately points a hook at a collector on localhost has said so
// once; the dial guard must not silently override that decision.
func guardedDialer(inner dialFunc, resolve ResolveFunc, allowInternal bool) dialFunc {
	if inner == nil {
		inner = (&net.Dialer{}).DialContext
	}
	if allowInternal {
		return inner
	}
	return DialGuard{Resolve: resolve, Dial: inner}.DialContext
}
