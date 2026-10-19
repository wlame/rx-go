// Package hooks implements the webhook dispatch subsystem — the
// "async webhook notifications for trace events" feature from
// rx-python/src/rx/hooks.py.
//
// Three events are dispatched:
//
//   - on_file     — fired once per file after the scan completes
//   - on_match    — fired once per match (very hot; typically gated
//     by max_results)
//   - on_complete — fired once per full trace request
//
// Delivery is FIRE-AND-FORGET. No retry, no backoff, no
// acknowledgement: a single HTTP GET per event, with the payload as
// query parameters and a 3 s timeout. If the call fails, log a warning
// and move on. Implementation uses a buffered channel +
// goroutine pool so the trace engine never blocks on a hook call.
//
// Security:
//
//   - Each hook URL is validated at configuration time (http/https
//     only, must parse as *url.URL).
//   - When RX_DISABLE_CUSTOM_HOOKS is set, request-level URL
//     overrides are rejected and only env-var hooks fire.
//   - SSRF guard covers loopback / link-local / RFC 1918 / CGNAT
//     (see internalHostReason).
//   - Option X (R2M5): DNS names are resolved at validation time and
//     the resulting IPs are checked against the internal-address
//     list.
//   - Option Z (R2M5): when RX_HOOK_STRICT_IP_ONLY=true, hostname
//     URLs are rejected wholesale — operators must supply IP
//     literals. This is the strongest defense against DNS
//     rebinding attacks (where DNS flips to an internal address
//     AFTER validation but BEFORE the call).
package hooks

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/wlame/rx-go/internal/config"
)

// ============================================================================
// Configuration
// ============================================================================

// HookConfig holds the three webhook URLs that are currently in effect
// for a single trace request. A zero-value (all-empty) HookConfig
// means "no webhooks configured" — dispatch calls become no-ops.
type HookConfig struct {
	OnFileURL     string
	OnMatchURL    string
	OnCompleteURL string
}

// HasAny reports whether at least one hook URL is set.
func (c HookConfig) HasAny() bool {
	return c.OnFileURL != "" || c.OnMatchURL != "" || c.OnCompleteURL != ""
}

// HasMatchHook reports whether on_match is configured. Useful for the
// engine hot loop: when on_match isn't wired, skip the per-match Go
// channel send entirely.
func (c HookConfig) HasMatchHook() bool { return c.OnMatchURL != "" }

// HookOverrides is the per-request override shape (subset of HookConfig).
// Passed in from the HTTP layer when a client explicitly sets hook
// parameters on a trace request. Each field is a pointer because nil
// means "don't override; use env default" and "" means "disable this
// hook for this request".
type HookOverrides struct {
	OnFileURL     *string
	OnMatchURL    *string
	OnCompleteURL *string
}

// ============================================================================
// Environment-driven defaults
// ============================================================================

// HookEnv captures the process-wide hook configuration: the URLs of
// the environment hooks, whether per-request hooks are allowed, and the
// address policy (Policy). It is read once, when the process starts
// (`rx serve` reads it before it binds; a CLI trace reads it before it
// searches), and every validation, dial and /health answer of that
// process uses the one snapshot, so a policy an operator set never
// disagrees with itself between the check of a URL and its call.
type HookEnv struct {
	OnFileURL     string
	OnMatchURL    string
	OnCompleteURL string
	// DisableCustom mirrors RX_DISABLE_CUSTOM_HOOKS — when true,
	// per-request overrides are ignored and only env values fire.
	DisableCustom bool
	// Policy is the address policy of RX_ALLOW_INTERNAL_HOOKS and
	// RX_HOOK_STRICT_IP_ONLY, read with the rest.
	Policy Policy
}

// Policy is the two operator switches of the webhook SSRF guard, as one
// value: how a destination may be named (StrictIPOnly: only as an IP
// literal) and which addresses it may have (AllowInternal: internal
// ones too). ValidateURL applies it when a URL is checked and the
// dispatcher's dialer when a call goes out; both take the same value.
type Policy struct {
	AllowInternal bool
	StrictIPOnly  bool
}

// PolicyFromEnv reads RX_ALLOW_INTERNAL_HOOKS and RX_HOOK_STRICT_IP_ONLY
// with the one boolean grammar every RX_* switch follows
// (config.GetBoolEnv: true, yes, 1, on; false, no, 0, off; the
// default, off, for anything else).
func PolicyFromEnv() Policy {
	return Policy{
		AllowInternal: config.GetBoolEnv("RX_ALLOW_INTERNAL_HOOKS", false),
		StrictIPOnly:  config.GetBoolEnv("RX_HOOK_STRICT_IP_ONLY", false),
	}
}

// HookEnvFromEnv reads the current process environment and returns a
// HookEnv. Call once during server startup. Tests can build a HookEnv
// literal directly.
//
// Env vars (Python-compatible names):
//
//   - RX_HOOK_ON_FILE_URL
//   - RX_HOOK_ON_MATCH_URL
//   - RX_HOOK_ON_COMPLETE_URL
//   - RX_DISABLE_CUSTOM_HOOKS (truthy = disable per-request overrides)
//   - RX_ALLOW_INTERNAL_HOOKS, RX_HOOK_STRICT_IP_ONLY (Policy)
func HookEnvFromEnv() HookEnv {
	return HookEnv{
		OnFileURL:     os.Getenv("RX_HOOK_ON_FILE_URL"),
		OnMatchURL:    os.Getenv("RX_HOOK_ON_MATCH_URL"),
		OnCompleteURL: os.Getenv("RX_HOOK_ON_COMPLETE_URL"),
		DisableCustom: config.GetBoolEnv("RX_DISABLE_CUSTOM_HOOKS", false),
		Policy:        PolicyFromEnv(),
	}
}

// EnvConfig is the hooks of env alone, as HookConfig: what fires when a
// request names none, and what `rx serve` validates at startup.
func (env HookEnv) EnvConfig() HookConfig {
	return HookConfig{OnFileURL: env.OnFileURL, OnMatchURL: env.OnMatchURL, OnCompleteURL: env.OnCompleteURL}
}

// ============================================================================
// Precedence
// ============================================================================

// EffectiveHooks returns the HookConfig actually used for a single
// request, given the process-wide env config and the per-request
// overrides (which may be nil).
//
// Precedence (matches rx-python/src/rx/hooks.py::get_effective_hooks):
//
//  1. If RX_DISABLE_CUSTOM_HOOKS is set → env values only; overrides
//     are silently dropped.
//  2. Otherwise, per-override: non-nil pointer value wins over env
//     default. Empty-string pointer value disables that hook for the
//     request.
func EffectiveHooks(env HookEnv, override HookOverrides) HookConfig {
	if env.DisableCustom {
		return HookConfig{
			OnFileURL:     env.OnFileURL,
			OnMatchURL:    env.OnMatchURL,
			OnCompleteURL: env.OnCompleteURL,
		}
	}
	return HookConfig{
		OnFileURL:     chooseString(override.OnFileURL, env.OnFileURL),
		OnMatchURL:    chooseString(override.OnMatchURL, env.OnMatchURL),
		OnCompleteURL: chooseString(override.OnCompleteURL, env.OnCompleteURL),
	}
}

// chooseString picks the override if non-nil, else the default. No
// caller passes a pointer to an empty string: the CLI and the HTTP
// layer both read an empty value as "no override", so the default
// stays.
func chooseString(override *string, def string) string {
	if override == nil {
		return def
	}
	return *override
}

// ============================================================================
// Validation
// ============================================================================

// ErrInvalidHookURL is returned when a hook URL fails validation.
// Wrapped errors preserve the offending URL in the message.
var ErrInvalidHookURL = errors.New("invalid hook URL")

// cgnat100_64_10 is RFC 6598 CGNAT address space (100.64.0.0/10),
// which Go's net.IP.IsPrivate() does NOT recognize. Parsed once at
// package init; referenced from internalHostReason.
//
// R2M4 (2026-04-18): extending the SSRF guard to cover CGNAT. A
// webhook server sitting behind a carrier-grade NAT (common in
// some cloud deployments) exposes services in this range; treating
// it as public-facing was a latent SSRF hole.
var cgnat100_64_10 = mustParseCIDR("100.64.0.0/10")

func mustParseCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		// Package-init panic is fine for compile-time constants.
		panic(fmt.Sprintf("hooks: invalid CGNAT CIDR %q: %v", s, err))
	}
	return n
}

// DNSResolveTimeout caps how long ValidateURL, the dial guard and the
// viewer download's redirect check wait on DNS. ValidateURL then gives
// up and soft-accepts the hostname. 2 s matches typical
// DNS SLA; longer would let a slow resolver stall startup.
const DNSResolveTimeout = 2 * time.Second

// resolveHostFunc is the DNS resolver used by ValidateURL. Exposed
// as a package variable so tests can inject a deterministic
// resolver without touching the real network. Production callers
// use the default implementation that delegates to net.Resolver.
var resolveHostFunc = defaultResolveHost

// defaultResolveHost resolves a hostname to a list of IPs using the
// stdlib resolver with a short timeout. Returns the first error
// encountered; if the host doesn't resolve, the returned slice is
// empty and err is non-nil.
func defaultResolveHost(ctx context.Context, host string) ([]net.IP, error) {
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	out := make([]net.IP, 0, len(addrs))
	for _, a := range addrs {
		out = append(out, a.IP)
	}
	return out, nil
}

// ValidateURL rejects anything that isn't http or https. Empty input
// is OK (represents "hook not configured"); returns nil.
//
// Parity: Python uses HttpUrl from pydantic. httpx accepts http/https;
// we match that.
//
// SSRF PROTECTION LAYERS:
//
// URLs pointing at loopback addresses (127.x / ::1 / "localhost"),
// link-local space (169.254.x including the AWS IMDS 169.254.169.254),
// RFC 1918 private ranges (10/8, 172.16/12, 192.168/16), or the
// RFC 6598 CGNAT range (100.64/10) are REJECTED by default.
//
// Option X (R2M5): hostnames are also resolved at validation time;
// if DNS returns ANY internal address, the URL is rejected. This
// catches static DNS poisoning (attacker controls DNS, points
// evil.example.com → 127.0.0.1).
//
// The two operator switches answer different questions and are
// independent of each other. RX_HOOK_STRICT_IP_ONLY=true says how a
// destination may be named: only as an IP literal, so no name is ever
// resolved and no DNS answer can steer a call (the strongest defense
// against DNS rebinding, where DNS flips after validation, between
// validation and call time; opt-in because operators then maintain IP
// allowlists). RX_ALLOW_INTERNAL_HOOKS=true says which addresses a
// webhook may reach: internal ones too (a sidecar logging collector),
// so it switches off the address checks and nothing else. With both
// set, a hostname is refused and an internal IP literal is accepted.
func ValidateURL(raw string, policy Policy) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: %s (%v)", ErrInvalidHookURL, raw, err)
	}
	switch u.Scheme {
	case "http", "https":
		// ok
	default:
		return fmt.Errorf("%w: %s (scheme %q not allowed)",
			ErrInvalidHookURL, raw, u.Scheme)
	}
	if u.Host == "" {
		return fmt.Errorf("%w: %s (no host)", ErrInvalidHookURL, raw)
	}
	// Credentials in the URL land in proxy logs and in the target's
	// access log, and rx never needs to authenticate to a webhook that
	// way. Checked before the operator opt-in below: this is not an
	// internal-address rule, so RX_ALLOW_INTERNAL_HOOKS does not
	// switch it off.
	if u.User != nil {
		return fmt.Errorf("%w: %s (URL must not contain credentials)", ErrInvalidHookURL, raw)
	}
	host := u.Hostname()

	// Strict-IP-only mode: reject any hostname that is not a literal
	// IP. It is a rule about how the destination is named, not about
	// its address, so it is checked before RX_ALLOW_INTERNAL_HOOKS and
	// before the static internalHostReason check: the policy applies
	// whatever the hostname might resolve to, and whatever addresses
	// the operator allows.
	if policy.StrictIPOnly {
		if net.ParseIP(host) == nil {
			return fmt.Errorf("%w: %s (RX_HOOK_STRICT_IP_ONLY is set — hostname %q must be an IP literal)",
				ErrInvalidHookURL, raw, host)
		}
		// Fall through: IP literal — still needs to clear the
		// internal-host guard below, unless the operator allows
		// internal addresses.
	}

	// Operator opt-in: internal addresses are allowed, so the address
	// checks below are skipped. The naming rule above is not an
	// address check and has been applied already.
	if policy.AllowInternal {
		return nil
	}

	// Static guard: covers IP literals and the 'localhost' string.
	if reason := internalHostReason(host); reason != "" {
		return fmt.Errorf("%w: %s (%s — set RX_ALLOW_INTERNAL_HOOKS=true to allow)",
			ErrInvalidHookURL, raw, reason)
	}

	// Option X: DNS-resolution-time check. Skip if the host is already
	// an IP literal (the static guard above handled it). Skip if strict-
	// IP mode is on (we already proved it's an IP). Otherwise resolve
	// and reject if any returned IP is internal.
	if net.ParseIP(host) == nil {
		ctx, cancel := context.WithTimeout(context.Background(), DNSResolveTimeout)
		defer cancel()
		ips, err := resolveHostFunc(ctx, host)
		if err != nil {
			// Soft-accept on resolution failure: better to let a
			// DNS blip through than false-positive-reject every
			// validation during a transient outage. The runtime
			// webhook call will fail naturally if the host is truly
			// unreachable. Operators who want hard-fail semantics
			// can enable strict-IP mode.
			return nil
		}
		for _, ip := range ips {
			if reason := internalIPReason(ip); reason != "" {
				return fmt.Errorf("%w: %s (DNS resolved %q → %s, %s)",
					ErrInvalidHookURL, raw, host, ip.String(), reason)
			}
		}
	}
	return nil
}

// internalHostReason returns a non-empty description if the host
// resolves to a loopback, link-local, private-network, or CGNAT
// address, or is the literal string "localhost". Empty string means
// "public-looking host, allowed at this layer."
//
// Behavior:
//
//   - Bare IP literals are parsed and checked via net.IP helpers
//     plus the CGNAT-range check.
//   - The hostname "localhost" is treated as loopback regardless of
//     what /etc/hosts says, because an operator typing "localhost"
//     clearly intends the local machine.
//   - Other DNS names pass this layer. The caller may then run the
//     Option X DNS-resolution check (ValidateURL does this).
//
// This is a conservative static check; the deeper DNS resolution
// is layered on top in ValidateURL itself.
func internalHostReason(host string) string {
	if host == "" {
		return ""
	}
	// Hostname "localhost" is special — recognized by most stdlibs
	// including Go's net package. Reject without resolving.
	if strings.EqualFold(host, "localhost") {
		return "points at localhost"
	}
	ip := net.ParseIP(host)
	if ip == nil {
		// Not an IP literal. Accept at this layer — the caller runs
		// the Option X DNS-resolution check separately.
		return ""
	}
	return internalIPReason(ip)
}

// InternalHostReason is the exported form of internalHostReason, for
// callers outside this package that make outbound HTTP requests and
// need the same address policy — the frontend downloader re-checks
// every redirect hop with it.
//
// Returns an empty string when the host looks public-routable.
func InternalHostReason(host string) string { return internalHostReason(host) }

// InternalIPReason says why an address is internal (loopback,
// link-local, private network, CGNAT, multicast, unspecified), or ""
// for one that looks public. The dial guard and the viewer download's
// redirect check hold every resolved address to it.
func InternalIPReason(ip net.IP) string { return internalIPReason(ip) }

// LookupHost resolves a host name with the resolver ValidateURL uses.
// The caller bounds it with its context (DNSResolveTimeout).
func LookupHost(ctx context.Context, host string) ([]net.IP, error) {
	return resolveHostFunc(ctx, host)
}

// internalIPReason returns a description if the given IP falls in
// any of the address spaces considered internal for SSRF purposes,
// or empty if the IP is routable-public.
//
// Checked categories (in order of most-to-least common attack vector):
//
//   - loopback (127/8, ::1) — local services, rx-viewer dev server
//   - link-local (169.254/16 including IMDS, fe80::/10) — cloud
//     metadata endpoints with IAM creds
//   - RFC 1918 private (10/8, 172.16/12, 192.168/16, fc00::/7) —
//     typical internal network
//   - CGNAT (100.64/10) — carrier-grade NAT, some cloud deployments
//   - unspecified (0.0.0.0, ::) — locally-routed by default
//
// Extracted from internalHostReason so the Option X resolution
// path can call it directly on each resolved IP.
func internalIPReason(ip net.IP) string {
	if ip == nil {
		return ""
	}
	if ip.IsLoopback() {
		return "points at a loopback address"
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		// 169.254.0.0/16 and fe80::/10 — includes AWS IMDS.
		return "points at a link-local address"
	}
	if ip.IsPrivate() {
		// 10/8, 172.16/12, 192.168/16, fc00::/7 per RFC 1918 / RFC 4193.
		return "points at a private-network address"
	}
	// R2M4: RFC 6598 CGNAT (100.64.0.0/10). net.IP.IsPrivate() does
	// NOT cover this range; we check it explicitly via the CIDR
	// parsed at package init.
	if cgnat100_64_10.Contains(ip) {
		return "points at a CGNAT address"
	}
	// Multicast beyond the link-local range handled above (224.0.0.0/4,
	// ff00::/8). A webhook has no business addressing a group.
	if ip.IsMulticast() {
		return "points at a multicast address"
	}
	if ip.IsUnspecified() {
		// 0.0.0.0 or :: — routing on the local machine typically sends
		// these to the host's default interface. Still locally-directed.
		return "points at an unspecified address"
	}
	return ""
}

// ValidateConfig runs ValidateURL over all three fields under policy
// and returns the first error, or nil.
func ValidateConfig(c HookConfig, policy Policy) error {
	for _, u := range []string{c.OnFileURL, c.OnMatchURL, c.OnCompleteURL} {
		if err := ValidateURL(u, policy); err != nil {
			return err
		}
	}
	return nil
}

// ============================================================================
// Tunables
// ============================================================================

// DefaultTimeout is the HTTP client timeout for every webhook call. Matches
// Python's HOOK_TIMEOUT_SECONDS. Not adjustable — making this an env var
// would let operators accidentally block the scan pipeline.
const DefaultTimeout = 3 * time.Second

// DefaultQueueDepth is the buffered-channel size for the dispatcher.
// 512 is generous: on a 1000-file / 100-match-per-file trace, we'd
// push 1000 + 100000 events; at 3 s per failed call, a smaller buffer
// would quickly block. 512 trims memory while keeping the normal
// case (live hook target) non-blocking.
const DefaultQueueDepth = 512

// DefaultWorkers is the number of goroutines consuming from the queue.
// 8 × typical worker limit (which is NumCPU) keeps HTTP latency from
// being the scan bottleneck. Tests inject smaller numbers for
// determinism.
const DefaultWorkers = 8
