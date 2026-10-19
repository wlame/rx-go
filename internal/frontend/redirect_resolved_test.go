package frontend

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/wlame/rx-go/internal/hooks"
)

// answers is a resolver of invented names: each name maps to the
// answers its lookups get in turn (the last one repeats), so a test can
// make a name answer otherwise at the dial than at the redirect check.
// Any other name fails with "no such host"; no test asks a real
// resolver anything.
type answers struct {
	mu    sync.Mutex
	names map[string][][]string
}

func (a *answers) resolve(_ context.Context, host string) ([]net.IP, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	turns, ok := a.names[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	turn := turns[0]
	if len(turns) > 1 {
		a.names[host] = turns[1:]
	}
	ips := make([]net.IP, 0, len(turn))
	for _, text := range turn {
		ips = append(ips, net.ParseIP(text))
	}
	return ips, nil
}

// tenIsInternal holds only 10/8 internal, so the loopback of the test's
// servers counts as public.
func tenIsInternal(ip net.IP) string {
	if v4 := ip.To4(); v4 != nil && v4[0] == 10 {
		return "points at a private-network address"
	}
	return ""
}

// redirectingTo starts a loopback server whose /a redirects to location
// ("{port}" replaced by the server's port) and whose /b answers 200; it
// returns the server's base URL and port.
func redirectingTo(t *testing.T, location string) (string, string) {
	t.Helper()
	var port string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a" {
			http.Redirect(w, r, strings.ReplaceAll(location, "{port}", port), http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)
	_, port, _ = net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	return srv.URL, port
}

// getStatus fetches url through client and returns the status or the
// error's text.
func getStatus(client *http.Client, url string) (int, string) {
	resp, err := client.Get(url)
	if err != nil {
		return 0, err.Error()
	}
	_ = resp.Body.Close()
	return resp.StatusCode, ""
}

// A redirect hop to a name is checked by every address the name
// resolves to; one internal address refuses the hop.
func TestDownloadClient_RefusesARedirectToANameThatResolvesInternally(t *testing.T) {
	base, port := redirectingTo(t, "http://inside.test:{port}/b")
	for _, tc := range []struct{ address, reason string }{
		{"127.0.0.1", "points at a loopback address"},
		{"10.0.0.1", "points at a private-network address"},
		{"169.254.169.254", "points at a link-local address"},
	} {
		resolver := &answers{names: map[string][][]string{"inside.test": {{tc.address}}}}
		client := newDownloadClient(resolver.resolve, hooks.InternalIPReason)
		_, got := getStatus(client, base+"/a")
		want := fmt.Sprintf("Get \"http://inside.test:%s/b\": refused redirect to http://inside.test:%s/b: DNS resolved \"inside.test\" → %s, %s",
			port, port, tc.address, tc.reason)
		if got != want {
			t.Errorf("error = %q\nwant    %q", got, want)
		}
	}
}

// A name public when the hop is checked and internal when it is dialed
// (DNS rebinding) is refused at the dial, in the dial guard's words.
func TestDownloadClient_RefusesARedirectToANameThatTurnsInternalAtTheDial(t *testing.T) {
	base, port := redirectingTo(t, "http://rebind.test:{port}/b")
	resolver := &answers{names: map[string][][]string{"rebind.test": {{"127.0.0.1"}, {"10.0.0.1"}}}}
	client := newDownloadClient(resolver.resolve, tenIsInternal)
	_, got := getStatus(client, base+"/a")
	want := fmt.Sprintf("Get \"http://rebind.test:%s/b\": refused redirect to http://rebind.test:%s/b: refusing to connect to \"rebind.test:%s\": it resolved to 10.0.0.1, which points at a private-network address",
		port, port, port)
	if got != want {
		t.Errorf("error = %q\nwant    %q", got, want)
	}
}

// The plain release-host-to-CDN redirect still works: a hop to a name
// that resolves publicly is followed and dialed at its checked address.
func TestDownloadClient_FollowsARedirectToANameThatResolvesPublicly(t *testing.T) {
	base, _ := redirectingTo(t, "http://cdn.test:{port}/b")
	resolver := &answers{names: map[string][][]string{"cdn.test": {{"127.0.0.1"}}}}
	client := newDownloadClient(resolver.resolve, tenIsInternal)
	if status, err := getStatus(client, base+"/a"); status != http.StatusOK {
		t.Fatalf("status = %d (%s), want 200", status, err)
	}
}

// The first request of a download goes where the operator pointed it,
// unchecked: a mirror on the operator's own network keeps working.
func TestDownloadClient_DoesNotCheckTheFirstRequest(t *testing.T) {
	base, _ := redirectingTo(t, "/b")
	client := newDownloadClient((&answers{}).resolve, hooks.InternalIPReason)
	if status, err := getStatus(client, base+"/b"); status != http.StatusOK {
		t.Fatalf("status = %d (%s), want 200 from a loopback mirror", status, err)
	}
}
