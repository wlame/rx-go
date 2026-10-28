package frontend

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"

	"github.com/wlame/rx-go/internal/hooks"
)

// newDownloadClient builds the viewer download's HTTP client.
//
// GitHub redirects asset URLs to a CDN, so the client follows redirects,
// and every hop is held to the hooks' address policy twice:
//
//   - when the hop is checked (redirectChecker): `localhost` and an
//     internal IP literal by name, a host name by every address it
//     resolves to;
//   - when the hop's connection is dialed (hooks.DialGuard): the name is
//     resolved again, every address checked, and only checked addresses
//     dialed, so a name that turns internal between the check and the
//     connection (DNS rebinding) is refused too.
//
// The first request of a download goes where the operator pointed it
// (RX_FRONTEND_URL, or GitHub's API) without either check, so a mirror on
// the operator's own network keeps working.
//
// resolve answers host names (nil: the resolver the hooks use) and
// addressReason says why an address is internal (nil: the hooks'
// internal address classes); tests pass invented ones.
func newDownloadClient(resolve hooks.ResolveFunc, addressReason func(net.IP) string) *http.Client {
	if resolve == nil {
		resolve = hooks.LookupHost
	}
	if addressReason == nil {
		addressReason = hooks.InternalIPReason
	}
	// Clone gives each transport its own connection pool, with the
	// defaults of http.DefaultTransport (the environment's proxy, the
	// timeouts). The hop transport differs only in its dialer.
	// DisableCompression: Go's transport would add `Accept-Encoding:
	// gzip` and undo a Content-Encoding it asked for; the bundle, its
	// sidecar and the release list are read as the server sends them.
	first := http.DefaultTransport.(*http.Transport).Clone()
	first.DisableCompression = true
	hop := first.Clone()
	hop.DialContext = hooks.DialGuard{Resolve: resolve, AddressReason: addressReason}.DialContext
	return &http.Client{
		Timeout:       RequestTimeout,
		CheckRedirect: redirectChecker(resolve, addressReason),
		Transport:     hopTransport{first: first, hop: hop},
	}
}

// hopTransport sends the first request of a download through first and
// every redirect hop through hop, whose dialer is the hooks' dial guard.
//
// net/http's Client sets req.Response on a request it makes to follow a
// redirect (the response that redirected it), and leaves it nil on the
// request the caller made: that is how RoundTrip tells a hop from the
// first request.
type hopTransport struct {
	first *http.Transport
	hop   *http.Transport
}

// RoundTrip implements http.RoundTripper.
func (t hopTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Response == nil || t.isProxied(req) {
		return t.first.RoundTrip(req)
	}
	resp, err := t.hop.RoundTrip(req)
	// The guard's refusal names the address; the download's error names
	// the hop it was refusing too, as the redirect check's refusal does.
	var refusal *hooks.RefusalError
	if errors.As(err, &refusal) {
		return nil, fmt.Errorf("refused redirect to %s: %w", req.URL.Redacted(), refusal)
	}
	return resp, err
}

// isProxied reports whether the environment's proxy connects req. The
// proxy then resolves the hop's name, and the dial guard would check the
// proxy's address instead of the hop's, so the hop goes through the
// plain transport; the redirect check of the hop is the one that applies.
func (t hopTransport) isProxied(req *http.Request) bool {
	if t.first.Proxy == nil {
		return false
	}
	proxy, err := t.first.Proxy(req)
	return err == nil && proxy != nil
}

// redirectChecker is the client's CheckRedirect: at most maxRedirects
// hops, and none to an internal host.
//
// A hop to `localhost` or an internal IP literal is refused by its name.
// A hop to any other name is refused when any address the name resolves
// to is internal. A name that does not resolve here is let through, as
// the hooks' URL check lets one through; the dial guard then fails the
// hop when its lookup fails again.
//
// Returning an error aborts the request; net/http wraps it in a
// *url.Error naming the hop ("Get \"<hop>\": refused redirect to ...").
func redirectChecker(resolve hooks.ResolveFunc, addressReason func(net.IP) string) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return fmt.Errorf("stopped after %d redirects", maxRedirects)
		}
		host := req.URL.Hostname()
		if reason := hooks.InternalHostReason(host); reason != "" {
			return fmt.Errorf("refused redirect to %s: %s", req.URL.Redacted(), reason)
		}
		if host == "" || net.ParseIP(host) != nil {
			return nil
		}
		ips := lookupWithin(req.Context(), resolve, host)
		for _, ip := range ips {
			if reason := addressReason(ip); reason != "" {
				return fmt.Errorf("refused redirect to %s: DNS resolved %q → %s, %s",
					req.URL.Redacted(), host, ip, reason)
			}
		}
		return nil
	}
}

// lookupWithin resolves host within hooks.DNSResolveTimeout; a failed
// lookup gives no addresses.
func lookupWithin(ctx context.Context, resolve hooks.ResolveFunc, host string) []net.IP {
	// The derived context ends at the earlier of the request's deadline
	// and the DNS bound; cancel releases its timer when the lookup returns.
	ctx, cancel := context.WithTimeout(ctx, hooks.DNSResolveTimeout)
	defer cancel()
	ips, err := resolve(ctx, host)
	if err != nil {
		return nil
	}
	return ips
}
