package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// stampedVersion is an invented version these tests stamp into the
// binary the way the justfile's build does (-X main.appVersion=...), so
// a caller that forgot to pass the version on would send rx/dev and fail.
const stampedVersion = "v1.4.0-3-gabc1234-dirty"

var (
	stampedOnce   sync.Once
	stampedBinary string
	stampedErr    error
)

// stampedRx builds cmd/rx once with stampedVersion and returns a command
// that runs it with args, in the environment testEnviron gives (with
// extra).
func stampedRx(t *testing.T, extra []string, args ...string) *exec.Cmd {
	t.Helper()
	stampedOnce.Do(func() {
		dir, err := os.MkdirTemp("", "rx-stamped")
		if err != nil {
			stampedErr = err
			return
		}
		out := filepath.Join(dir, "rx")
		build := exec.Command("go", "build", "-ldflags=-X main.appVersion="+stampedVersion, "-o", out, ".")
		if output, err := build.CombinedOutput(); err != nil {
			stampedErr = err
			t.Logf("build output: %s", output)
			return
		}
		stampedBinary = out
	})
	if stampedErr != nil {
		t.Fatalf("build stamped rx: %v", stampedErr)
	}
	cmd := exec.Command(stampedBinary, args...)
	cmd.Env = testEnviron(extra...)
	return cmd
}

// The stamped binary prints the version these tests expect.
func requireStampedVersion(t *testing.T) {
	t.Helper()
	out, err := stampedRx(t, nil, "--version").Output()
	if err != nil || strings.TrimSpace(string(out)) != "rx version "+stampedVersion {
		t.Fatalf("rx --version = %q, %v; want rx version %s", out, err, stampedVersion)
	}
}

// A webhook of `rx trace` names rx in User-Agent with the version
// `rx --version` prints.
func TestRxBinary_HookSendsTheVersionRxPrints(t *testing.T) {
	requireStampedVersion(t)
	agents := make(chan string, 4)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agents <- r.Header.Get("User-Agent")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(hook.Close)
	_, path := writeLog(t)
	env := []string{"RX_ALLOW_INTERNAL_HOOKS=true", "RX_HOOK_ON_COMPLETE_URL=" + hook.URL}

	if out, err := stampedRx(t, env, "trace", "error", path, "--json").CombinedOutput(); err != nil {
		t.Fatalf("rx trace: %v, %s", err, out)
	}
	if got := <-agents; got != "rx/"+stampedVersion {
		t.Errorf("User-Agent = %q, want %q", got, "rx/"+stampedVersion)
	}
}

// The viewer download of `rx serve` names rx in User-Agent with the
// version `rx --version` prints. The test reads the first request
// (RX_FRONTEND_URL, answered 404 so nothing is installed) and stops the
// server.
func TestRxBinary_ServeViewerDownloadSendsTheVersionRxPrints(t *testing.T) {
	requireStampedVersion(t)
	agents := make(chan string, 4)
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agents <- r.Header.Get("User-Agent")
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(mirror.Close)

	// A free loopback port: listen on port 0, note the port, close.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	_ = ln.Close()

	cmd := stampedRx(t, []string{"RX_FRONTEND_URL=" + mirror.URL + "/dist.tar.gz", "RX_CACHE_DIR=" + t.TempDir()},
		"serve", "--host=127.0.0.1", "--port="+port, "--search-root="+t.TempDir())
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Go note: the deferred kill and wait run when the test returns,
	// whichever way it ends, so no server outlives the test.
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	select {
	case got := <-agents:
		if got != "rx/"+stampedVersion {
			t.Errorf("User-Agent = %q, want %q", got, "rx/"+stampedVersion)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("rx serve made no viewer download request within 30 s")
	}
}
