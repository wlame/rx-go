package hooks

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wlame/rx-go/internal/trace"
)

// The SSRF guard validates a hook URL once, when it is configured, by
// resolving the hostname and checking the addresses. The HTTP client
// then resolves the same hostname again when the request is made.
//
// Nothing forces the two answers to agree. A name that resolved to a
// public address at configuration time can resolve to 127.0.0.1 by the
// time the request goes out — deliberately, as DNS rebinding, or simply
// because a short-TTL record changed. Validation that happens anywhere
// other than on the address actually dialed is advisory.
//
// These tests drive the dial guard directly, since making a hostname
// change its answer mid-test would need a DNS server.
func TestSafeDialer_RefusesAnInternalAddress(t *testing.T) {
	dial := guardedDialer(nil, nil, false)

	for _, address := range []string{
		"127.0.0.1:80",
		"[::1]:80",
		"10.0.0.1:80",
		"192.168.1.1:80",
		"172.16.0.1:80",
		"169.254.169.254:80", // AWS instance metadata
		"100.64.0.1:80",      // CGNAT
		"0.0.0.0:80",
		"[::ffff:127.0.0.1]:80", // IPv4-mapped loopback
	} {
		conn, err := dial(context.Background(), "tcp", address)
		if err == nil {
			_ = conn.Close()
			t.Errorf("dialing %s was allowed; the SSRF guard must refuse it", address)
			continue
		}
		if !strings.Contains(err.Error(), "refusing to connect") {
			t.Errorf("dialing %s failed with %v, want the guard's refusal", address, err)
		}
	}
}

// The guard must not break the case it exists to protect: a genuinely
// external target still has to be reachable.
func TestSafeDialer_AllowsAPublicAddress(t *testing.T) {
	var dialed atomic.Int32
	inner := func(_ context.Context, _, address string) (net.Conn, error) {
		dialed.Add(1)
		return nil, net.ErrClosed // not connecting for real; only the decision matters
	}
	dial := guardedDialer(inner, nil, false)

	if _, err := dial(context.Background(), "tcp", "93.184.216.34:443"); err != net.ErrClosed {
		t.Fatalf("a public address was refused: %v", err)
	}
	if dialed.Load() != 1 {
		t.Error("the guard did not pass a public address through to the real dialer")
	}
}

// End to end: a dispatcher whose target resolves to loopback must not
// reach a local server, even though the URL passed configuration-time
// validation.
func TestDispatcher_DoesNotReachALoopbackTargetAtRequestTime(t *testing.T) {
	t.Setenv("RX_ALLOW_INTERNAL_HOOKS", "false")

	var hits atomic.Int32
	srv := newLocalServer(t, &hits)

	d := NewDispatcher(DispatcherConfig{
		Workers:    1,
		QueueDepth: 4,
		Timeout:    2 * time.Second,
		Logger:     newSilentLogger(),
	})
	// Pass the URL directly, bypassing ValidateURL, to stand in for a
	// hostname that passed validation and then changed its answer.
	d.ForRequest(HookConfig{OnFileURL: srv.URL}, "req-dial").
		OnFile(context.Background(), "/x", trace.FileInfo{})
	d.Close()
	d.Wait()

	if hits.Load() != 0 {
		t.Errorf("the hook reached a loopback server %d times; the dial guard did not fire", hits.Load())
	}
}

func newLocalServer(t *testing.T, hits *atomic.Int32) *localServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
		}),
		ReadHeaderTimeout: time.Second,
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &localServer{URL: "http://" + ln.Addr().String()}
}

type localServer struct{ URL string }

// An operator who opts in with RX_ALLOW_INTERNAL_HOOKS has already said
// that an internal target is intended. The dial guard must respect that
// rather than overriding a documented setting.
func TestSafeDialer_AllowsAnInternalAddressWhenTheOperatorOptedIn(t *testing.T) {
	var dialed atomic.Int32
	inner := func(_ context.Context, _, _ string) (net.Conn, error) {
		dialed.Add(1)
		return nil, net.ErrClosed
	}
	dial := guardedDialer(inner, nil, true)

	if _, err := dial(context.Background(), "tcp", "127.0.0.1:80"); err != net.ErrClosed {
		t.Fatalf("loopback was refused despite the opt-in: %v", err)
	}
	if dialed.Load() != 1 {
		t.Error("the opt-in did not reach the real dialer")
	}
}

// fakeResolver answers each invented name from a table and fails any
// other name with the resolver's "no such host", so no test asks a real
// resolver anything.
func fakeResolver(answers map[string][]string) ResolveFunc {
	return func(_ context.Context, host string) ([]net.IP, error) {
		texts, ok := answers[host]
		if !ok {
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		}
		ips := make([]net.IP, 0, len(texts))
		for _, text := range texts {
			ips = append(ips, net.ParseIP(text))
		}
		return ips, nil
	}
}

// A hook named by a host name is resolved when the call goes out, and
// the dialer connects to the checked address, never to the name.
func TestDialGuard_DialsTheCheckedAddressesOfAName(t *testing.T) {
	var dialed []string
	guard := DialGuard{
		Resolve: fakeResolver(map[string][]string{"hooks.test": {"203.0.113.7", "203.0.113.8"}}),
		Dial: func(_ context.Context, _, address string) (net.Conn, error) {
			dialed = append(dialed, address)
			if len(dialed) == 1 {
				return nil, errors.New("connection refused")
			}
			client, server := net.Pipe() // stands for a connection; only the order matters
			_ = server.Close()
			return client, nil
		},
	}
	conn, err := guard.DialContext(context.Background(), "tcp", "hooks.test:8443")
	if err != nil {
		t.Fatalf("dial = %v, want the second address's connection", err)
	}
	_ = conn.Close()
	want := []string{"203.0.113.7:8443", "203.0.113.8:8443"}
	if strings.Join(dialed, ",") != strings.Join(want, ",") {
		t.Errorf("dialed %v, want %v", dialed, want)
	}
}

// One internal address among a name's answers refuses the call before
// any connection, so the client cannot fall through to it after a
// public address fails.
func TestDialGuard_RefusesANameWithOneInternalAddress(t *testing.T) {
	cases := []struct {
		name    string
		answers []string
		want    string
	}{
		{"private", []string{"93.184.216.34", "10.0.0.1"},
			`refusing to connect to "mixed.test:9": it resolved to 10.0.0.1, which points at a private-network address`},
		{"loopback", []string{"127.0.0.1"},
			`refusing to connect to "mixed.test:9": it resolved to 127.0.0.1, which points at a loopback address`},
		{"metadata", []string{"169.254.169.254"},
			`refusing to connect to "mixed.test:9": it resolved to 169.254.169.254, which points at a link-local address`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var dials atomic.Int32
			guard := DialGuard{
				Resolve: fakeResolver(map[string][]string{"mixed.test": tc.answers}),
				Dial: func(context.Context, string, string) (net.Conn, error) {
					dials.Add(1)
					return nil, net.ErrClosed
				},
			}
			_, err := guard.DialContext(context.Background(), "tcp", "mixed.test:9")
			if err == nil || err.Error() != tc.want {
				t.Fatalf("dial error = %v, want %q", err, tc.want)
			}
			var refusal *RefusalError
			if !errors.As(err, &refusal) {
				t.Errorf("the refusal is a %T, want *RefusalError", err)
			}
			if dials.Load() != 0 {
				t.Errorf("the guard dialed %d times after a refusal", dials.Load())
			}
		})
	}
}

// A name that does not resolve when the call goes out fails it with the
// words Go's own dialer uses.
func TestDialGuard_ANameThatDoesNotResolveFailsWithTheLookupWords(t *testing.T) {
	guard := DialGuard{Resolve: fakeResolver(map[string][]string{"other.test": {"203.0.113.7"}})}
	_, err := guard.DialContext(context.Background(), "tcp", "gone.test:9")
	want := "dial tcp: lookup gone.test: no such host"
	if err == nil || err.Error() != want {
		t.Fatalf("dial error = %v, want %q", err, want)
	}
}

// jsonRecords is a logger whose records a test can read back.
func jsonRecords() (*slog.Logger, *lockedBuffer) {
	buf := &lockedBuffer{}
	return slog.New(slog.NewJSONHandler(buf, nil)), buf
}

// lockedBuffer is a bytes.Buffer the dispatcher's worker goroutine and
// the test can share: slog writes from the worker, the test reads after
// Wait, and the mutex keeps the race detector satisfied either way.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// A name that passed the URL check and resolves to the loopback when
// the call goes out (DNS rebinding) is refused with the hooks' reason,
// and the receiver on the loopback gets nothing.
func TestDispatcher_RefusesANameThatResolvesToTheLoopbackAtTheCall(t *testing.T) {
	var hits atomic.Int32
	srv := newLocalServer(t, &hits)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	logger, records := jsonRecords()
	d := NewDispatcher(DispatcherConfig{
		Workers: 1, QueueDepth: 4, Timeout: 2 * time.Second,
		Logger:  logger,
		Policy:  &Policy{},
		resolve: fakeResolver(map[string][]string{"rebind.test": {"127.0.0.1"}}),
	})
	d.ForRequest(HookConfig{OnFileURL: "http://rebind.test:" + port + "/x"}, "r").
		OnFile(context.Background(), "/x", trace.FileInfo{})
	d.Close()
	d.Wait()

	if hits.Load() != 0 {
		t.Errorf("the receiver got %d calls through a rebound name", hits.Load())
	}
	want := `refusing to connect to \"rebind.test:` + port + `\": it resolved to 127.0.0.1, which points at a loopback address"`
	if out := records.String(); !strings.Contains(out, `"msg":"hook_failed"`) || !strings.Contains(out, want) {
		t.Errorf("log records = %s, want hook_failed ending with %s", out, want)
	}
}

// A name that resolves to a public address delivers: the connection
// goes to the checked address and the request keeps the name in its
// Host header.
func TestDispatcher_DeliversToANameThroughItsCheckedAddress(t *testing.T) {
	var hits atomic.Int32
	hosts := make(chan string, 1)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			hosts <- r.Host
			w.WriteHeader(http.StatusOK)
		}),
		ReadHeaderTimeout: time.Second,
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	var dialed atomic.Value
	d := NewDispatcher(DispatcherConfig{
		Workers: 1, QueueDepth: 4, Timeout: 2 * time.Second,
		Logger:  newSilentLogger(),
		Policy:  &Policy{},
		resolve: fakeResolver(map[string][]string{"hooks.test": {"203.0.113.7"}}),
		// The checked public address stands for a remote receiver; the
		// connection itself goes to the local listener.
		dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			dialed.Store(address)
			return (&net.Dialer{}).DialContext(ctx, network, ln.Addr().String())
		},
	})
	d.ForRequest(HookConfig{OnFileURL: "http://hooks.test:8080/rx"}, "r").
		OnFile(context.Background(), "/x", trace.FileInfo{})
	d.Close()
	d.Wait()

	if hits.Load() != 1 {
		t.Fatalf("the receiver got %d calls, want 1", hits.Load())
	}
	if got := <-hosts; got != "hooks.test:8080" {
		t.Errorf("Host = %q, want hooks.test:8080", got)
	}
	if got, _ := dialed.Load().(string); got != "203.0.113.7:8080" {
		t.Errorf("dialed %q, want the checked address 203.0.113.7:8080", got)
	}
}
