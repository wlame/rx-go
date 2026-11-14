package main

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"testing"

	"github.com/wlame/rx-go/internal/testutil/traceanswer"
)

// rxRustBinaryEnv names the rx-rust binary the cross-reading test runs
// beside this one; the test is skipped when it is unset.
const rxRustBinaryEnv = "RX_RUST_BINARY"

// traceWith runs `trace --json` of binary with args in the test
// environment plus env, and returns its parsed answer.
func traceWith(t *testing.T, binary string, env []string, args ...string) map[string]any {
	t.Helper()
	cmd := exec.Command(binary, append([]string{"trace"}, args...)...) //nolint:gosec // the binaries the test was given
	cmd.Env = testEnviron(env...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s trace %v: %v", binary, args, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("decode %s trace JSON: %v", binary, err)
	}
	return doc
}

// entryFieldsBut parses every trace-cache entry of files and drops the
// fields that describe the writing rather than the scan's answer.
func entryFieldsBut(t *testing.T, files map[string]string, volatile ...string) map[string]map[string]any {
	t.Helper()
	out := make(map[string]map[string]any, len(files))
	for path, body := range files {
		var entry map[string]any
		if err := json.Unmarshal([]byte(body), &entry); err != nil {
			t.Fatalf("parse entry %s: %v", path, err)
		}
		for _, key := range volatile {
			delete(entry, key)
		}
		out[path] = entry
	}
	return out
}

// rx-go and rx-rust write the same format 7 trace-cache entries (but for
// when they were written and how long the scan took), and each answers
// from the other's entry: the entry's bytes stay as the other binary
// wrote them, and the answer is the scan's. The test runs rx-rust from
// RX_RUST_BINARY and is skipped without it.
func TestTraceCache_RxGoAndRxRustAnswerFromEachOthersEntries(t *testing.T) {
	rust := os.Getenv(rxRustBinaryEnv)
	if rust == "" {
		t.Skipf("%s is not set", rxRustBinaryEnv)
	}
	goBinary := rxBinary(t)
	path := writeMultiChunkLog(t)
	args := []string{"-e", "NEEDLE", "-e", "line 7", path, "--json"}
	settings := []string{"RX_LARGE_FILE_MB=1", "RX_MIN_CHUNK_SIZE_MB=1", "RX_MAX_SUBPROCESSES=4", "RX_TRACE_CACHE_MIN_SCAN_MS=0"}

	entries := map[string]map[string]string{}
	for _, tc := range []struct{ name, writer, reader string }{
		{"rx-go writes, rx-rust reads", goBinary, rust},
		{"rx-rust writes, rx-go reads", rust, goBinary},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cacheDir := t.TempDir()
			env := append(append([]string(nil), settings...), "RX_CACHE_DIR="+cacheDir)

			scan := traceWith(t, tc.writer, env, args...)
			written := traceCacheFiles(t, cacheDir)
			hit := traceWith(t, tc.reader, env, args...)

			if !maps.Equal(traceCacheFiles(t, cacheDir), written) {
				t.Fatal("the reader took the writer's entry for no entry and wrote its own")
			}
			traceanswer.RequireSame(t, "the other binary's entry", hit, scan)
			entries[tc.name] = written
		})
	}
	if len(entries) != 2 {
		return
	}
	goEntries := entryFieldsBut(t, entries["rx-go writes, rx-rust reads"], "created_at", "scan_ms")
	rustEntries := entryFieldsBut(t, entries["rx-rust writes, rx-go reads"], "created_at", "scan_ms")
	if len(goEntries) != 1 || len(rustEntries) != 1 {
		t.Fatalf("entries: rx-go %d, rx-rust %d; want one each", len(goEntries), len(rustEntries))
	}
	for _, g := range goEntries {
		for _, r := range rustEntries {
			if !jsonEqual(g, r) {
				t.Errorf("the two entries differ beyond the time fields:\nrx-go   %v\nrx-rust %v", g, r)
			}
		}
	}
}

// jsonEqual reports whether two parsed JSON values are equal.
func jsonEqual(a, b any) bool {
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(ab) == string(bb)
}
