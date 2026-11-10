package main

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"syscall"
	"testing"
)

// invalidSettingNames is the name of every invalid_setting record in
// text, in order.
func invalidSettingNames(text string) []string {
	var names []string
	for _, m := range regexp.MustCompile(`invalid_setting name=(\S+)`).FindAllStringSubmatch(text, -1) {
		names = append(names, m[1])
	}
	return names
}

// `rx serve` checks every integer and zone setting as it starts: each
// bad value's record is written before the banner, in the settings
// table's order, and a request that reads one later writes nothing more.
func TestServe_ChecksEverySettingAtStartInTheTablesOrder(t *testing.T) {
	root := t.TempDir()
	logPath := filepath.Join(root, "a.log")
	if err := os.WriteFile(logPath, []byte("LINE 1 ERROR a\nLINE 2 b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := rxCommand(t, []string{
		"RX_CACHE_DIR=" + t.TempDir(),
		"RX_LOG_TZ=Mars/Base",
		"RX_MAX_SIGNATURE_SCANS=zz",
		"RX_SAMPLES_HEAD_MB=abc",
		"RX_WORKERS=zero",
	}, "serve", "--host=127.0.0.1", "--port=0", "--skip-frontend", "--search-root="+root)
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
	go func() { _, _ = io.Copy(io.Discard, stdout) }()
	port := bannerPort(t, first, "127.0.0.1")

	// A samples lookup reads RX_SAMPLES_HEAD_MB and RX_LOG_TZ again.
	query := url.Values{"path": {logPath}, "lines": {"1"}}
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/v1/samples?%s", port, query.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	errText, _ := io.ReadAll(stderrPipe)
	_ = cmd.Wait()

	want := []string{"RX_WORKERS", "RX_SAMPLES_HEAD_MB", "RX_MAX_SIGNATURE_SCANS", "RX_LOG_TZ"}
	if got := invalidSettingNames(string(errText)); !slices.Equal(got, want) {
		t.Errorf("records: got %q, want %q\n%s", got, want, errText)
	}
}

// Every other command checks only what it reads: rx trace never reads
// RX_SAMPLES_HEAD_MB, so a bad value of it writes nothing.
func TestTrace_DoesNotCheckASettingItDoesNotRead(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "a.log")
	if err := os.WriteFile(logPath, []byte("LINE 1 ERROR a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runRxIn(t, dir, []string{"RX_SAMPLES_HEAD_MB=abc"}, "trace", "-e", "ERROR", logPath)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if names := invalidSettingNames(stderr); len(names) != 0 {
		t.Errorf("records: %q\n%s", names, stderr)
	}
}
