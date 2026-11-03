package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// exitCodeOf is the exit code of a process that ended with err from
// Wait: 0 for nil, -1 for an end that was no exit (a signal).
func exitCodeOf(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("wait: %v", err)
	}
	return exitErr.ExitCode()
}

// A stop SIGTERM or SIGINT asks for, which drains in time, exits 0. The
// stop line goes to stderr; stdout holds the banner alone.
func TestServe_ARequestedStopExitsZeroWithItsLineOnStderr(t *testing.T) {
	signals := []struct {
		signal syscall.Signal
		name   string
	}{
		{syscall.SIGTERM, "terminated"},
		{syscall.SIGINT, "interrupt"},
	}
	for _, tc := range signals {
		t.Run(tc.name, func(t *testing.T) {
			cmd, stdoutPipe, stderrPipe := startServe(t, "--host=127.0.0.1", "--port=0")
			stdout := bufio.NewReader(stdoutPipe)
			// The first banner line is written after the server took its
			// signals and bound its socket: the stop is heard from here.
			first, err := stdout.ReadString('\n')
			if err != nil {
				t.Fatalf("read the banner: %v", err)
			}
			if err := cmd.Process.Signal(tc.signal); err != nil {
				t.Fatal(err)
			}
			rest, _ := io.ReadAll(stdout)
			errText, _ := io.ReadAll(stderrPipe)
			if code := exitCodeOf(t, cmd.Wait()); code != 0 {
				t.Errorf("exit %d, want 0; stderr: %s", code, errText)
			}
			all := first + string(rest)
			if strings.Contains(all, "Received") || !strings.HasSuffix(all, "/metrics\n\n") {
				t.Errorf("stdout holds more than the banner:\n%s", all)
			}
			if line := fmt.Sprintf("\nReceived %s, shutting down...\n", tc.name); !strings.Contains(string(errText), line) {
				t.Errorf("stderr lacks %q:\n%s", line, errText)
			}
		})
	}
}

// stalledServe starts `rx serve` with a viewer directory holding a large
// asset, asks for that asset and reads the status line of the answer,
// then stops reading: the server is left writing an answer nobody reads,
// so a drain cannot end by itself. It returns the server and a reader of
// its stderr lines.
func stalledServe(t *testing.T) (*exec.Cmd, *bufio.Reader) {
	t.Helper()
	viewer := t.TempDir()
	if err := os.MkdirAll(filepath.Join(viewer, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(viewer, "index.html"), []byte("<!doctype html>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// 32 MiB: more than the loopback socket buffers of both ends hold.
	big := strings.Repeat("console.log('LINE 1');\n", 32<<20/23)
	if err := os.WriteFile(filepath.Join(viewer, "assets", "big-1a2b.js"), []byte(big), 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := rxCommand(t, []string{"RX_CACHE_DIR=" + t.TempDir(), "RX_FRONTEND_PATH=" + viewer},
		"serve", "--host=127.0.0.1", "--port=0", "--search-root="+t.TempDir())
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	stdout := bufio.NewReader(stdoutPipe)
	first, err := stdout.ReadString('\n')
	if err != nil {
		t.Fatalf("read the banner: %v", err)
	}
	port := bannerPort(t, first, "127.0.0.1")
	// Go note: the rest of stdout is drained in the background so the
	// server never blocks on a full pipe; the goroutine ends at EOF.
	go func() { _, _ = io.Copy(io.Discard, stdout) }()

	conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.Write([]byte("GET /assets/big-1a2b.js HTTP/1.1\r\nHost: x\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	status, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil || !strings.HasPrefix(status, "HTTP/1.1 200") {
		t.Fatalf("the asset's answer: %q, %v", status, err)
	}
	return cmd, bufio.NewReader(stderrPipe)
}

// readLinesUntil reads lines from r until one equals want, and returns
// every line read. It fails the test at the end of the stream.
func readLinesUntil(t *testing.T, r *bufio.Reader, want string) []string {
	t.Helper()
	var seen []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("no line %q before the end of stderr: %q", want, seen)
		}
		line = strings.TrimSuffix(line, "\n")
		seen = append(seen, line)
		if line == want {
			return seen
		}
	}
}

// A second signal while the server drains ends the process at once with
// exit 5: no drain deadline passes, so no Shutdown error is written.
func TestServe_ASecondSignalDuringTheDrainExitsFiveAtOnce(t *testing.T) {
	cmd, stderr := stalledServe(t)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	seen := readLinesUntil(t, stderr, "Received terminated, shutting down...")
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	rest, _ := io.ReadAll(stderr)
	if code := exitCodeOf(t, cmd.Wait()); code != 5 {
		t.Errorf("exit %d, want 5; stderr: %q %s", code, seen, rest)
	}
	if strings.Contains(string(rest), "Shutdown error") {
		t.Errorf("the drain ran to its deadline: %s", rest)
	}
}

// A drain that passes its deadline exits 5 with the Shutdown error. The
// test waits for the server to end by itself (the drain's 10 s).
func TestServe_ADrainPastItsDeadlineExitsFive(t *testing.T) {
	if testing.Short() {
		t.Skip("waits for the 10 s drain deadline")
	}
	cmd, stderr := stalledServe(t)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	rest, _ := io.ReadAll(stderr)
	if code := exitCodeOf(t, cmd.Wait()); code != 5 {
		t.Errorf("exit %d, want 5; stderr: %s", code, rest)
	}
	if !strings.Contains(string(rest), "Shutdown error: context deadline exceeded") {
		t.Errorf("stderr lacks the Shutdown error: %s", rest)
	}
}
