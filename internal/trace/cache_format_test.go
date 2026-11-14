package trace

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/wlame/rx-go/pkg/rxtypes"
)

// A trace-cache entry is format 7: it records how long its scan took
// (scan_ms) and how many records it holds (record_count) after its chunk
// count. An entry whose record count is not its list's length, whose
// stored line numbers no text can have, or whose stored frame is not the
// frame of its offset is trace_cache_inconsistent, and the trace scans.

func TestBuildCache_WritesFormat7WithTheScanTimeAndRecordCountAfterTheChunkCount(t *testing.T) {
	scan := ScannedFile{
		Path:   "/logs/app.log",
		Chunks: 3,
		ScanMs: 41,
		Matches: []rxtypes.Match{
			{Pattern: "p1", Offset: 10, RelativeLineNumber: ptrIntT(2)},
			{Pattern: "p1", Offset: 90, RelativeLineNumber: ptrIntT(9)},
		},
	}

	body, err := json.Marshal(BuildCache(scan, []string{"NEEDLE"}, nil))
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{`{"version":7,`, `,"chunk_count":3,"scan_ms":41,"record_count":2,"matches":[`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("entry lacks %s:\n%s", want, body)
		}
	}
}

// rewriteEntry loads the entry at cachePath, lets edit change it and
// writes it back in the field order rx writes.
func rewriteEntry(t *testing.T, cachePath string, edit func(*rxtypes.TraceCacheData)) {
	t.Helper()
	raw, err := os.ReadFile(cachePath) //nolint:gosec // path built by CachePath
	if err != nil {
		t.Fatalf("read entry: %v", err)
	}
	var data rxtypes.TraceCacheData
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("parse entry: %v", err)
	}
	edit(&data)
	body, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("marshal entry: %v", err)
	}
	if err := os.WriteFile(cachePath, body, 0o600); err != nil {
		t.Fatalf("write entry: %v", err)
	}
}

// requireScanOverInconsistentEntry runs a trace of path, which must scan
// the file (and so write its entry at cachePath again), answer as fresh
// and log trace_cache_inconsistent with a reason holding why.
func requireScanOverInconsistentEntry(t *testing.T, path, cachePath string, patterns []string, fresh *rxtypes.TraceResponse, why string) {
	t.Helper()
	edited, err := os.ReadFile(cachePath) //nolint:gosec // path built by CachePath
	if err != nil {
		t.Fatal(err)
	}
	log := captureDefaultLog(t)
	got := traceOnce(t, path, patterns, Options{})
	if again, _ := os.ReadFile(cachePath); string(again) == string(edited) { //nolint:gosec // path built by CachePath
		t.Fatal("the trace answered from an inconsistent entry")
	}
	if len(got.Matches) != len(fresh.Matches) {
		t.Errorf("matches = %d, want the scan's %d", len(got.Matches), len(fresh.Matches))
	}
	if !strings.Contains(log.String(), "trace_cache_inconsistent") || !strings.Contains(log.String(), why) {
		t.Errorf("log lacks trace_cache_inconsistent with %q:\n%s", why, log)
	}
}

func TestCacheEntry_ARecordCountThatIsNotTheListsLengthIsInconsistent(t *testing.T) {
	patterns := []string{"NEEDLE"}
	path, cachePath, fresh := cacheFixture(t, patterns)
	rewriteEntry(t, cachePath, func(d *rxtypes.TraceCacheData) { d.RecordCount++ })

	requireScanOverInconsistentEntry(t, path, cachePath, patterns, fresh,
		"the entry counts "+itoa(len(fresh.Matches)+1)+" records and holds "+itoa(len(fresh.Matches)))
}

func TestCacheEntry_AStoredLineNumberNoTextCanHaveIsInconsistent(t *testing.T) {
	patterns := []string{"NEEDLE"}
	path, cachePath, fresh := cacheFixture(t, patterns)
	// Every stored line number the same: the second record names a line
	// no later than the first, at a later offset.
	rewriteEntry(t, cachePath, func(d *rxtypes.TraceCacheData) {
		for i := range d.Matches {
			d.Matches[i].LineNumber = 7
		}
	})

	requireScanOverInconsistentEntry(t, path, cachePath, patterns, fresh, "which no text can have there")
}

func TestCheckLineNumbers_RefusesWhatNoTextCanHave(t *testing.T) {
	rec := func(offset, line int64) rxtypes.TraceCacheMatch {
		return rxtypes.TraceCacheMatch{Offset: offset, LineNumber: line}
	}
	cases := []struct {
		name    string
		records []rxtypes.TraceCacheMatch
		bad     bool
	}{
		{"lines that fit their offsets", []rxtypes.TraceCacheMatch{rec(0, 1), rec(10, 2), rec(10, 2), rec(40, 5)}, false},
		{"a first line at the most its offset allows", []rxtypes.TraceCacheMatch{rec(9, 10)}, false},
		{"a first line 0", []rxtypes.TraceCacheMatch{rec(5, 0)}, true},
		{"a first line past its offset", []rxtypes.TraceCacheMatch{rec(9, 11)}, true},
		{"one offset under two lines", []rxtypes.TraceCacheMatch{rec(10, 2), rec(10, 3)}, true},
		{"a later offset on the same line", []rxtypes.TraceCacheMatch{rec(10, 2), rec(20, 2)}, true},
		{"more lines than bytes between two records", []rxtypes.TraceCacheMatch{rec(10, 2), rec(13, 6)}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkLineNumbers(tc.records)
			if (err != nil) != tc.bad {
				t.Fatalf("checkLineNumbers = %v, want an error: %v", err, tc.bad)
			}
		})
	}
}

func TestCacheEntry_AStoredFrameThatIsNotItsOffsetsIsInconsistent(t *testing.T) {
	largeFileCacheEnv(t)
	path := writeSeekableLog(t)
	patterns := []string{`^line (1|20000|40000) `}
	fresh := traceOnce(t, path, patterns, Options{})
	cachePath := CachePath(path, patterns, nil)
	rewriteEntry(t, cachePath, func(d *rxtypes.TraceCacheData) {
		last := &d.Matches[len(d.Matches)-1]
		wrong := *last.FrameIndex + 1
		last.FrameIndex = &wrong
	})

	requireScanOverInconsistentEntry(t, path, cachePath, patterns, fresh, "the seek table holds it in frame")
}

// An entry of format 6 (rx-go v0.9.1's) has no scan time to weigh a hit
// against: it is no entry, with no warning, and the scan writes format 7
// over it.
func TestCacheEntry_Format6IsNoEntryAndIsWrittenAgain(t *testing.T) {
	patterns := []string{"NEEDLE"}
	path, cachePath, _ := cacheFixture(t, patterns)
	rewriteEntry(t, cachePath, func(d *rxtypes.TraceCacheData) { d.Version = 6 })
	log := captureDefaultLog(t)

	scanned := false
	traceOnce(t, path, patterns, Options{afterScan: func(string) { scanned = true }})

	if !scanned {
		t.Fatal("a format 6 entry answered")
	}
	if log.Len() != 0 {
		t.Errorf("a format 6 entry was logged:\n%s", log)
	}
	if data, err := LoadCache(cachePath); err != nil || data.Version != 7 {
		t.Fatalf("entry after the scan: %+v, %v; want format 7", data, err)
	}
}
