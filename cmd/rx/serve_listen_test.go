package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// bannerPrefix is the start of the first line `rx serve` writes, up to
// the port, for a server whose URL host is urlHost.
func bannerPrefix(urlHost string) string {
	return "Starting RX API server on http://" + urlHost + ":"
}

// bannerPort is the port the first banner line names for urlHost.
func bannerPort(t *testing.T, first, urlHost string) int {
	t.Helper()
	rest, ok := strings.CutPrefix(strings.TrimSuffix(first, "\n"), bannerPrefix(urlHost))
	if !ok {
		t.Fatalf("no banner for %s: %q", urlHost, first)
	}
	port, err := strconv.Atoi(rest)
	if err != nil {
		t.Fatalf("banner port %q: %v", rest, err)
	}
	return port
}

// startServe starts `rx serve` with args, --skip-frontend and a search
// root of its own, with stdout and stderr piped. The caller reads them.
func startServe(t *testing.T, args ...string) (*exec.Cmd, io.ReadCloser, io.ReadCloser) {
	t.Helper()
	full := append([]string{"serve"}, args...)
	full = append(full, "--skip-frontend", "--search-root="+t.TempDir())
	cmd := rxCommand(t, []string{"RX_CACHE_DIR=" + t.TempDir()}, full...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Go note: the cleanup runs when the test ends, whichever way, so no
	// server outlives it; Kill on an ended process only returns an error.
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd, stdout, stderr
}

// serveAndProbe starts `rx serve` with args, reads its first banner line,
// answers GET /health at hostPort's host and the port the banner names,
// then stops the server with SIGTERM. It returns the whole stdout and
// the stderr. The banner is written once the socket is bound, so the
// request needs no retry.
func serveAndProbe(t *testing.T, urlHost string, args ...string) (string, string) {
	t.Helper()
	cmd, stdoutPipe, stderrPipe := startServe(t, args...)
	stdout := bufio.NewReader(stdoutPipe)
	first, err := stdout.ReadString('\n')
	if err != nil {
		t.Fatalf("read the banner: %v (%q)", err, first)
	}
	port := bannerPort(t, first, urlHost)
	if port == 0 {
		t.Fatalf("the banner names port 0: %q", first)
	}
	resp, err := http.Get(fmt.Sprintf("http://%s:%d/health", urlHost, port))
	if err != nil {
		t.Fatalf("GET /health at %s port %d: %v", urlHost, port, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("health: status %d", resp.StatusCode)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	rest, _ := io.ReadAll(stdout)
	errText, _ := io.ReadAll(stderrPipe)
	_ = cmd.Wait()
	return first + string(rest), string(errText)
}

func TestServe_PortZeroBindsAPortTheSystemChoseAndTheBannerNamesIt(t *testing.T) {
	stdout, _ := serveAndProbe(t, "127.0.0.1", "--host=127.0.0.1", "--port=0")
	port := bannerPort(t, stdout[:strings.Index(stdout, "\n")+1], "127.0.0.1")
	for _, line := range []string{
		fmt.Sprintf("API docs available at http://127.0.0.1:%d/docs\n", port),
		fmt.Sprintf("Metrics available at http://127.0.0.1:%d/metrics\n", port),
	} {
		if !strings.Contains(stdout, line) {
			t.Errorf("stdout lacks %q:\n%s", line, stdout)
		}
	}
}

func TestServe_AnEmptyHostBindsTheLoopbackWithoutAWarning(t *testing.T) {
	stdout, stderr := serveAndProbe(t, "127.0.0.1", "--host=", "--port=0")
	if strings.Contains(stderr, "Warning: listening on") {
		t.Errorf("stderr warns of a wide bind: %s", stderr)
	}
	if !strings.HasPrefix(stdout, bannerPrefix("127.0.0.1")) {
		t.Errorf("stdout: %s", stdout)
	}
}

func TestServe_AnIPv6HostIsBoundAndBracketedInTheBanner(t *testing.T) {
	probe, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skipf("this host has no IPv6 loopback: %v", err)
	}
	_ = probe.Close()
	stdout, _ := serveAndProbe(t, "[::1]", "--host=::1", "--port=0")
	port := bannerPort(t, stdout[:strings.Index(stdout, "\n")+1], "[::1]")
	if line := fmt.Sprintf("Metrics available at http://[::1]:%d/metrics\n", port); !strings.Contains(stdout, line) {
		t.Errorf("stdout lacks %q:\n%s", line, stdout)
	}
}

// An IPv4-mapped host is bound as the IPv4 address: the server answers at
// 127.0.0.1, and the banner shows the host as given, in brackets.
func TestServe_AnIPv4MappedHostBindsTheIPv4Address(t *testing.T) {
	cmd, stdoutPipe, _ := startServe(t, "--host=::ffff:127.0.0.1", "--port=0")
	first, err := bufio.NewReader(stdoutPipe).ReadString('\n')
	if err != nil {
		t.Fatalf("read the banner: %v (%q)", err, first)
	}
	port := bannerPort(t, first, "[::ffff:127.0.0.1]")
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	if err != nil {
		t.Fatalf("GET /health at 127.0.0.1 port %d: %v", port, err)
	}
	_ = resp.Body.Close()
	_ = cmd.Process.Signal(syscall.SIGTERM)
}

// A bind that fails still writes the banner, with the port asked for,
// and then the error.
func TestServe_ABindThatFailsWritesTheBannerWithThePortAskedFor(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()
	port := taken.Addr().(*net.TCPAddr).Port

	code, stdout, stderr := runRxIn(t, t.TempDir(), nil,
		"serve", "--host=127.0.0.1", fmt.Sprintf("--port=%d", port), "--skip-frontend", "--search-root="+t.TempDir())
	if code != 1 {
		t.Errorf("exit %d, want 1; stderr: %s", code, stderr)
	}
	if want := fmt.Sprintf("%s%d\n", bannerPrefix("127.0.0.1"), port); !strings.HasPrefix(stdout, want) {
		t.Errorf("stdout: got %q, want it to start with %q", stdout, want)
	}
	if !strings.Contains(stderr, "Error: Server failed: listen tcp 127.0.0.1:") || !strings.Contains(stderr, "address already in use") {
		t.Errorf("stderr: %s", stderr)
	}
}
