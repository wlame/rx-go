package trace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/wlame/rx-go/internal/index"
	"github.com/wlame/rx-go/internal/testutil/traceanswer"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// cacheFixture writes a chunked fixture, scans it once so a cache is
// written, and returns the fixture path and the path of its cache file.
func cacheFixture(t *testing.T, patterns []string) (string, string, *rxtypes.TraceResponse) {
	t.Helper()
	requireRipgrep(t)
	t.Setenv("RX_MIN_CHUNK_SIZE_MB", "1")
	t.Setenv("RX_MAX_SUBPROCESSES", "4")
	// Cache writes are gated on the large-file threshold; 1 MB puts the
	// fixture over it without making the test slow.
	t.Setenv("RX_LARGE_FILE_MB", "1")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	path, _ := writeChunkedFixture(t, "cached.log", 4<<20)
	fresh, err := New().RunWithOptions(
		context.Background(), []string{path}, patterns, Options{},
	)
	if err != nil {
		t.Fatalf("first scan: %v", err)
	}
	cachePath := CachePath(path, patterns, nil)
	if _, statErr := os.Stat(cachePath); statErr != nil {
		t.Fatalf("no cache written at %s: %v", cachePath, statErr)
	}
	return path, cachePath, fresh
}

// TestCacheHitMatchesFreshScan is the regression test for a cache hit
// that returned a different line's text than the scan that filled it.
// The hit answers as the scan did in every field, and every number is
// the line its text names.
func TestCacheHitMatchesFreshScan(t *testing.T) {
	path, _, fresh := cacheFixture(t, []string{"NEEDLE"})

	cached := traceFromCache(t, path, []string{"NEEDLE"})
	traceanswer.RequireSame(t, "cache hit", cached, fresh)
	for i, c := range cached.Matches {
		if want := lineNumberFromText(t, *c.LineText); c.AbsoluteLineNumber != want {
			t.Fatalf("match %d: cache line number %d, line text says %d",
				i, c.AbsoluteLineNumber, want)
		}
	}
}

// TestCacheHitIgnoresAStoredLineNumber pins the rule that keeps a cache
// written by an older version from returning the wrong text: the byte
// offset addresses the line, and the line number is counted during the
// pass rather than read from the file.
func TestCacheHitIgnoresAStoredLineNumber(t *testing.T) {
	path, cachePath, fresh := cacheFixture(t, []string{"NEEDLE"})

	raw, err := os.ReadFile(cachePath) //nolint:gosec // path built by CachePath
	if err != nil {
		t.Fatalf("read cache: %v", err)
	}
	var data rxtypes.TraceCacheData
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("parse cache: %v", err)
	}
	// Every stored number one line short: numbers a text could have (an
	// impossible one is refused, see TestCacheEntry_AStoredLineNumberNoTextCanHaveIsInconsistent),
	// but not this file's.
	for i := range data.Matches {
		data.Matches[i].LineNumber--
	}
	patched, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal cache: %v", err)
	}
	if err := os.WriteFile(cachePath, patched, 0o600); err != nil {
		t.Fatalf("write cache: %v", err)
	}

	cached, err := New().RunWithOptions(
		context.Background(), []string{path}, []string{"NEEDLE"}, Options{},
	)
	if err != nil {
		t.Fatalf("scan with patched cache: %v", err)
	}
	if len(cached.Matches) != len(fresh.Matches) {
		t.Fatalf("patched cache returned %d matches, want %d",
			len(cached.Matches), len(fresh.Matches))
	}
	for i, m := range cached.Matches {
		want := lineNumberFromText(t, *m.LineText)
		if m.AbsoluteLineNumber != want {
			t.Fatalf("match %d: line %d reported for text that says %d",
				i, m.AbsoluteLineNumber, want)
		}
		if *m.LineText != *fresh.Matches[i].LineText {
			t.Fatalf("match %d: patched cache returned %q, want %q",
				i, *m.LineText, *fresh.Matches[i].LineText)
		}
	}
}

// TestCacheFromAnOlderVersionIsDiscarded covers the version gate: a
// cache written before line numbers were file-absolute must be ignored,
// not read back.
func TestCacheFromAnOlderVersionIsDiscarded(t *testing.T) {
	path, cachePath, _ := cacheFixture(t, []string{"NEEDLE"})

	raw, err := os.ReadFile(cachePath) //nolint:gosec // path built by CachePath
	if err != nil {
		t.Fatalf("read cache: %v", err)
	}
	var data rxtypes.TraceCacheData
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("parse cache: %v", err)
	}
	data.Version = TraceCacheVersion - 1
	patched, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal cache: %v", err)
	}
	if err := os.WriteFile(cachePath, patched, 0o600); err != nil {
		t.Fatalf("write cache: %v", err)
	}

	if _, err := GetCachedScan(path, []string{"NEEDLE"}, nil); err == nil {
		t.Fatal("a cache from an older version was accepted")
	}

	// The scan that finds it stale rewrites it at the current version.
	if _, err := New().RunWithOptions(
		context.Background(), []string{path}, []string{"NEEDLE"}, Options{},
	); err != nil {
		t.Fatalf("scan over a stale cache: %v", err)
	}
	rewritten, err := LoadCache(cachePath)
	if err != nil {
		t.Fatalf("load rewritten cache: %v", err)
	}
	if rewritten.Version != TraceCacheVersion {
		t.Fatalf("rewritten cache is version %d, want %d", rewritten.Version, TraceCacheVersion)
	}
}

// TestCacheStoresFileLineNumbers checks what lands on disk, since
// rx-python reads these records by line number.
func TestCacheStoresFileLineNumbers(t *testing.T) {
	path, cachePath, fresh := cacheFixture(t, []string{"NEEDLE"})
	_ = path

	data, err := LoadCache(cachePath)
	if err != nil {
		t.Fatalf("LoadCache: %v", err)
	}
	if len(data.Matches) != len(fresh.Matches) {
		t.Fatalf("cache holds %d matches, scan found %d", len(data.Matches), len(fresh.Matches))
	}
	byOffset := map[int64]int{}
	for _, m := range fresh.Matches {
		byOffset[m.Offset] = m.AbsoluteLineNumber
	}
	for _, cm := range data.Matches {
		want, ok := byOffset[cm.Offset]
		if !ok {
			t.Fatalf("cache holds an offset the scan never reported: %d", cm.Offset)
		}
		if int(cm.LineNumber) != want {
			t.Fatalf("offset %d cached as line %d, scan reported %d", cm.Offset, cm.LineNumber, want)
		}
	}
}

// TestCacheHitRebuildsContextLines covers the context window a cache hit
// has to rebuild from the source: the hit answers as the scan did in
// every field, every window line's byte offset included.
func TestCacheHitRebuildsContextLines(t *testing.T) {
	requireRipgrep(t)
	t.Setenv("RX_LARGE_FILE_MB", "1")
	t.Setenv("RX_MIN_CHUNK_SIZE_MB", "1")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path, _ := writeChunkedFixture(t, "ctx.log", 2<<20)

	opts := Options{ContextBefore: 2, ContextAfter: 2}
	fresh := traceOnce(t, path, []string{"NEEDLE"}, opts)
	if len(fresh.ContextLines) == 0 {
		t.Fatal("the scan built no context windows")
	}
	scanned := false
	opts.afterScan = func(string) { scanned = true }
	cached := traceOnce(t, path, []string{"NEEDLE"}, opts)
	if scanned {
		t.Fatal("the second trace scanned the file instead of reading the cache")
	}
	traceanswer.RequireSame(t, "cache hit", cached, fresh)
}

// TestCacheHitRebuildsContextAcrossCheckpointGaps covers a cache hit on
// a log of long lines with an index: a checkpoint gap holds only a few
// lines there, so the leading context of a match reaches back across
// several gaps, and the hit still rebuilds all of it.
func TestCacheHitRebuildsContextAcrossCheckpointGaps(t *testing.T) {
	requireRipgrep(t)
	t.Setenv("RX_LARGE_FILE_MB", "1")
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	const lineWidth, context = 1000, 10

	// 1,200 lines of 1,000 bytes: over the 1 MB cache threshold, and a
	// 4 KB index step puts about 4 lines in each checkpoint gap.
	path := filepath.Join(t.TempDir(), "wide.log")
	var content []byte
	for n := 1; n <= 1200; n++ {
		head := "LINE " + itoa(n) + " "
		for len(head) < lineWidth-1 {
			head += "x"
		}
		content = append(content, head+"\n"...)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	idx, err := index.Build(path, index.BuildOptions{StepBytes: 4096})
	if err != nil {
		t.Fatalf("build index: %v", err)
	}
	if _, err := index.Save(idx); err != nil {
		t.Fatalf("save index: %v", err)
	}

	patterns := []string{"LINE [0-9]*00 "}
	opts := Options{ContextBefore: context}
	fresh := traceOnce(t, path, patterns, opts)
	if len(fresh.Matches) != 12 {
		t.Fatalf("the scan found %d matches, want 12", len(fresh.Matches))
	}
	cached := traceFromCacheWithPatterns(t, path, patterns, opts)
	traceanswer.RequireSame(t, "cache hit", cached, fresh)
}

// traceFromCacheWithPatterns runs a trace that must be answered from the
// cache, and fails the test when it scans the file instead.
func traceFromCacheWithPatterns(t *testing.T, path string, patterns []string, opts Options) *rxtypes.TraceResponse {
	t.Helper()
	scanned := false
	opts.afterScan = func(string) { scanned = true }
	resp := traceOnce(t, path, patterns, opts)
	if scanned {
		t.Fatal("the trace scanned the file instead of reading the cache")
	}
	return resp
}

// TestReconstructFromCacheReadsOnlyWhatItNeeds keeps the bounded-read
// contract on the reconstruction path: with an index in place the pass
// starts near the first match instead of at byte 0.
func TestReconstructFromCacheStartsFromTheIndex(t *testing.T) {
	requireRipgrep(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "indexed.log")

	// 200 lines, the only match at the end.
	var content []byte
	for i := 1; i <= 200; i++ {
		line := "line " + itoa(i) + " filler\n"
		if i == 200 {
			line = "line 200 NEEDLE\n"
		}
		content = append(content, line...)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	matches, _, err := ReconstructFromCache(ReconstructRequest{
		Source: pinForTest(t, path),
		Cached: []rxtypes.TraceCacheMatch{
			{
				PatternIndex: 0, Offset: int64(len(content)) - int64(len("line 200 NEEDLE\n")), LineNumber: 1,
				Submatches: [][2]int{{9, 15}},
			},
		},
		Patterns: []string{"NEEDLE"},
		FileID:   "f1",
	})
	if err != nil {
		t.Fatalf("ReconstructFromCache: %v", err)
	}
	if len(matches) != 1 {
		t.Fatalf("got %d matches, want 1", len(matches))
	}
	if matches[0].AbsoluteLineNumber != 200 {
		t.Fatalf("line number %d, want 200", matches[0].AbsoluteLineNumber)
	}
	if *matches[0].LineText != "line 200 NEEDLE" {
		t.Fatalf("line text %q", *matches[0].LineText)
	}
	if len(matches[0].Submatches) != 1 || matches[0].Submatches[0].Text != "NEEDLE" {
		t.Fatalf("submatches = %+v", matches[0].Submatches)
	}
}

// itoa keeps the fixture builder above free of an fmt import.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
