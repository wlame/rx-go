package webapi

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestListenAddress_JoinsTheBindHostAndThePortAsJoinHostPortDoes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		host string
		port int
		want string
	}{
		{"", 0, "127.0.0.1:0"},
		{"", 8080, "127.0.0.1:8080"},
		{"0.0.0.0", 0, "0.0.0.0:0"},
		{"::1", 9, "[::1]:9"},
		{"::ffff:127.0.0.1", 9, "[::ffff:127.0.0.1]:9"},
		{"127.0.0.1", 70000, "127.0.0.1:70000"},
		{"127.0.0.1", -1, "127.0.0.1:-1"},
	}
	for _, tc := range cases {
		if got := ListenAddress(tc.host, tc.port); got != tc.want {
			t.Errorf("ListenAddress(%q, %d) = %q, want %q", tc.host, tc.port, got, tc.want)
		}
	}
}

func TestURLHost_BracketsAnIPv6LiteralAndGivesAnEmptyHostTheLoopback(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"":                 "127.0.0.1",
		"127.0.0.1":        "127.0.0.1",
		"localhost":        "localhost",
		"::1":              "[::1]",
		"::ffff:127.0.0.1": "[::ffff:127.0.0.1]",
	}
	for host, want := range cases {
		if got := URLHost(host); got != want {
			t.Errorf("URLHost(%q) = %q, want %q", host, got, want)
		}
	}
}

// Port 0 is the system's choice: the server listens on the port it was
// given, which Listen reports, and answers there.
func TestServer_ListenOnPortZeroBindsThePortTheSystemChose(t *testing.T) {
	srv := NewServer(Config{Host: "127.0.0.1", Port: 0, AppVersion: "test"})
	addr, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	port := addr.(*net.TCPAddr).Port
	if port == 0 {
		t.Fatalf("bound port 0: %v", addr)
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Start() }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-errCh
	}()

	// The socket is bound before Listen returns, so a connection queues
	// until Start accepts it: no retry is needed.
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	if err != nil {
		t.Fatalf("GET /health: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("health: status %d, want 200", resp.StatusCode)
	}
}

// An IPv4 address written as IPv4-mapped IPv6 is bound as the IPv4
// address, as net.Listen binds it.
func TestServer_ListenOnAnIPv4MappedHostBindsTheIPv4Address(t *testing.T) {
	srv := NewServer(Config{Host: "::ffff:127.0.0.1", Port: 0, AppVersion: "test"})
	addr, err := srv.Listen()
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	defer func() { _ = srv.Shutdown(context.Background()) }()
	tcp := addr.(*net.TCPAddr)
	if tcp.IP.To4() == nil || !tcp.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Errorf("bound %v, want 127.0.0.1", addr)
	}
}
