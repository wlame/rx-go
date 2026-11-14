package trace

import (
	"os"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/seekable"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// The trace cache weighs a hit against the scan it replaces. A hit costs
// about hitNsPerRecord a record; a search answers from an entry only
// when that costs less than the recorded scan (uncapped) or the share of
// it a capped search needs. A scan writes its entry only when an uncapped
// search would answer from it, it took at least
// RX_TRACE_CACHE_MIN_SCAN_MS and found at most RX_TRACE_CACHE_MAX_RECORDS
// matches; a search reads no entry above that bound. A minimum of 0 turns
// the weighing off. No test here measures a time: a scan is kept below
// the minimum by a minimum of a day, and the cost a hit weighs is set in
// the entry.

func ruleOf(minScanMs, maxRecords int64) cacheRule {
	return cacheRule{minScanMs: minScanMs, maxRecords: maxRecords}
}

func TestCacheRule_AScanWritesFromTheMinimumTimeUpToTheMostRecords(t *testing.T) {
	r := ruleOf(20, 1_000_000)
	cases := []struct {
		name    string
		rule    cacheRule
		scanMs  int64
		records int64
		want    bool
	}{
		{"at the minimum", r, 20, 10_000, true},
		{"no match, a long scan", r, 9_000, 0, true},
		{"below the minimum", r, 19, 10, false},
		{"above the most records", r, 5_000, 1_000_001, false},
		// 80,000 records cost 20 ms to read back; the scan took 15.
		{"an entry no uncapped search would read", ruleOf(10, 1_000_000), 15, 80_000, false},
		{"a minimum of 0", ruleOf(0, 1_000_000), 0, 40_000, true},
		{"a minimum of 0 above the most records", ruleOf(0, 1_000_000), 0, 1_000_001, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.rule.writes(tc.scanMs, tc.records); got != tc.want {
				t.Errorf("writes(%d ms, %d records) = %v, want %v", tc.scanMs, tc.records, got, tc.want)
			}
		})
	}
}

func uncapped(scanMs, records int64) weighed {
	return weighed{scanMs: scanMs, records: records, leastRead: noShare}
}

func capped(scanMs, records int64, maxResults int) weighed {
	return weighed{scanMs: scanMs, records: records, maxResults: &maxResults, leastRead: noShare}
}

func TestCacheRule_ASearchTakesTheHitWhenReadingCostsLessThanTheScanItReplaces(t *testing.T) {
	r := ruleOf(20, 1_000_000)
	seekable := capped(1_275, 1_846_255, 100)
	seekable.leastRead = share{part: 100, whole: 256}
	cases := []struct {
		name   string
		rule   cacheRule
		search weighed
		want   bool
	}{
		{"1,292 records against a 40 ms scan", r, uncapped(40, 1_292), true},
		{"a million records against 1 s", r, uncapped(1_000, 1_000_000), true},
		{"a million records against 100 ms", r, uncapped(100, 1_000_000), false},
		{"above the most records", r, uncapped(90_000, 1_000_001), false},
		{"no record", r, uncapped(0, 0), true},
		{"a minimum of 0", ruleOf(0, 1_000_000), capped(0, 1_000_000, 1), true},
		// 0.3 ms of parse against about 70 ms of scan.
		{"capped at 100 of 1,292 records of a 900 ms scan", r, capped(900, 1_292, 100), true},
		// 50 ms of parse against 0.15 ms of scan.
		{"capped at 100 of 200,000 records of a 300 ms scan", r, capped(300, 200_000, 100), false},
		{"a cap above the matches", r, capped(300, 1_000, 5_000), true},
		{"capped, no record", r, capped(0, 0, 1), true},
		// The capped scan decodes 100 of 256 frames, about 500 ms,
		// against 460 ms of parse.
		{"capped seekable, at least a batch of frames", ruleOf(20, 2_000_000), seekable, true},
		{"capped plain, the same entry", ruleOf(20, 2_000_000), capped(1_275, 1_846_255, 100), false},
		{"a negative record count", r, uncapped(40, -1), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.rule.takesHit(tc.search); got != tc.want {
				t.Errorf("takesHit(%+v) = %v, want %v", tc.search, got, tc.want)
			}
		})
	}
}

func TestCacheRule_AFreeHitIsAlwaysTaken(t *testing.T) {
	original := hitNsPerRecord
	hitNsPerRecord = 0
	t.Cleanup(func() { hitNsPerRecord = original })

	if !ruleOf(20, 1_000_000).takesHit(capped(0, 200_000, 1)) {
		t.Error("a hit that costs nothing was not taken")
	}
}

// seekableTable is a seek table of the given number of empty frames.
func seekableTable(frames int) *seekable.SeekTable {
	return &seekable.SeekTable{NumFrames: frames, Frames: make([]seekable.FrameInfo, frames)}
}

func TestCacheRule_ASeekableFileReadsAtLeastABatchOfFrames(t *testing.T) {
	cases := []struct {
		frames int
		want   share
	}{
		{0, noShare},
		{40, share{part: 40, whole: 40}},
		{256, share{part: framesPerBatch, whole: 256}},
	}
	for _, tc := range cases {
		if got := leastReadOf(seekableTable(tc.frames)); got != tc.want {
			t.Errorf("%d frames: least read %+v, want %+v", tc.frames, got, tc.want)
		}
	}
	if got := leastReadOf(nil); got != noShare {
		t.Errorf("a plain file: least read %+v, want none", got)
	}
}

// A complete scan below RX_TRACE_CACHE_MIN_SCAN_MS writes no entry; one
// at or above it, within RX_TRACE_CACHE_MAX_RECORDS, writes one with its
// scan time and record count.
func TestCacheWrite_AScanBelowTheMinimumTimeWritesNoEntry(t *testing.T) {
	largeFileCacheEnv(t)
	path, _ := writeChunkedFixture(t, "rule.log", 4<<20)
	patterns := []string{"NEEDLE"}

	t.Setenv("RX_TRACE_CACHE_MIN_SCAN_MS", "86400000")
	traceOnce(t, path, patterns, Options{})
	if _, err := os.Stat(CachePath(path, patterns, nil)); !os.IsNotExist(err) {
		t.Fatalf("a scan below the minimum wrote an entry (%v)", err)
	}

	t.Setenv("RX_TRACE_CACHE_MIN_SCAN_MS", "0")
	fresh := traceOnce(t, path, patterns, Options{})
	data, err := LoadCache(CachePath(path, patterns, nil))
	if err != nil {
		t.Fatalf("a scan with a minimum of 0 wrote no entry: %v", err)
	}
	if data.RecordCount != int64(len(fresh.Matches)) || data.ScanMs < 0 {
		t.Errorf("entry records %d matches over %d ms, want %d matches", data.RecordCount, data.ScanMs, len(fresh.Matches))
	}
}

func TestCacheWrite_AScanAboveTheMostRecordsWritesNoEntry(t *testing.T) {
	largeFileCacheEnv(t)
	path, _ := writeChunkedFixture(t, "rule.log", 4<<20)
	patterns := []string{"NEEDLE"}
	fresh := traceOnce(t, path, patterns, Options{NoCache: true})

	t.Setenv("RX_TRACE_CACHE_MAX_RECORDS", itoa(len(fresh.Matches)-1))
	traceOnce(t, path, patterns, Options{})
	if _, err := os.Stat(CachePath(path, patterns, nil)); !os.IsNotExist(err) {
		t.Fatalf("a scan above the most records wrote an entry (%v)", err)
	}

	t.Setenv("RX_TRACE_CACHE_MAX_RECORDS", itoa(len(fresh.Matches)))
	traceOnce(t, path, patterns, Options{})
	if _, err := LoadCache(CachePath(path, patterns, nil)); err != nil {
		t.Fatalf("a scan at the most records wrote no entry: %v", err)
	}
}

// A search does not read an entry above RX_TRACE_CACHE_MAX_RECORDS,
// whoever wrote it.
func TestCacheRead_AnEntryAboveTheMostRecordsIsNotRead(t *testing.T) {
	patterns := []string{"NEEDLE"}
	path, _, fresh := cacheFixture(t, patterns)

	t.Setenv("RX_TRACE_CACHE_MAX_RECORDS", itoa(len(fresh.Matches)-1))
	scanned := false
	traceOnce(t, path, patterns, Options{afterScan: func(string) { scanned = true }})
	if !scanned {
		t.Fatal("a search read an entry above its most records")
	}
}

// entryWithScanMs writes a cached fixture whose entry records a scan of
// scanMs, and turns the weighing on with a minimum of 1 ms.
func entryWithScanMs(t *testing.T, patterns []string, scanMs int64) (string, *rxtypes.TraceResponse) {
	t.Helper()
	path, cachePath, fresh := cacheFixture(t, patterns)
	rewriteEntry(t, cachePath, func(d *rxtypes.TraceCacheData) { d.ScanMs = scanMs })
	t.Setenv("RX_TRACE_CACHE_MIN_SCAN_MS", "1")
	return path, fresh
}

// A capped search weighs the share of the scan its cap needs: with the
// entry's matches read back at hitNsPerRecord each, an entry of a 1 ms
// scan answers an uncapped search and not one capped at 10 of its
// matches.
func TestCacheRead_ACappedSearchScansWhenReadingTheEntryCostsMore(t *testing.T) {
	patterns := []string{"NEEDLE"}
	path, fresh := entryWithScanMs(t, patterns, 1)
	if reading := int64(len(fresh.Matches)) * hitNsPerRecord; reading > 1_000_000 || reading*int64(len(fresh.Matches)) <= 10*1_000_000 {
		t.Fatalf("the fixture's %d matches do not split the two searches", len(fresh.Matches))
	}

	traceFromCache(t, path, patterns)

	limit := 10
	scanned := false
	traceOnce(t, path, patterns, Options{MaxResults: &limit, afterScan: func(string) { scanned = true }})
	if !scanned {
		t.Error("a capped search read an entry that costs more than its share of the scan")
	}

	original := hitNsPerRecord
	hitNsPerRecord = 0
	t.Cleanup(func() { hitNsPerRecord = original })
	cappedTraceFromCache(t, path, patterns, Options{MaxResults: &limit})
}

// An entry not worth reading is a miss on its first bytes: its records
// are not read, so a damaged tail goes unnoticed. The same entry worth
// reading is read whole and its damage logged.
func TestCacheRead_AnEntryNotWorthReadingIsAMissBeforeItsRecordsAreRead(t *testing.T) {
	patterns := []string{"NEEDLE"}
	path, cachePath, _ := cacheFixture(t, patterns)
	rewriteEntry(t, cachePath, func(d *rxtypes.TraceCacheData) { d.ScanMs = 0 })
	body, err := os.ReadFile(cachePath) //nolint:gosec // path built by CachePath
	if err != nil {
		t.Fatal(err)
	}
	if len(body) <= entryHeadBytes+100 {
		t.Fatalf("the entry has %d bytes; the test needs more than its head", len(body))
	}
	if err := os.WriteFile(cachePath, body[:len(body)-20], 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("RX_TRACE_CACHE_MIN_SCAN_MS", "1")
	log := captureDefaultLog(t)
	traceOnce(t, path, patterns, Options{})
	if strings.Contains(log.String(), "trace_cache_unreadable") {
		t.Errorf("an entry not worth reading was parsed:\n%s", log)
	}

	if err := os.WriteFile(cachePath, body[:len(body)-20], 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RX_TRACE_CACHE_MIN_SCAN_MS", "0")
	log.Reset()
	traceOnce(t, path, patterns, Options{})
	if !strings.Contains(log.String(), "trace_cache_unreadable") {
		t.Errorf("an entry worth reading was not parsed:\n%s", log)
	}
}

// Every trace reads the two thresholds, with the integer rule's
// invalid_setting record for a bad value, --no-cache included. The values
// are this test's own, so no other test has had them warned already.
func TestTrace_ReadsTheTwoTraceCacheThresholds(t *testing.T) {
	requireRipgrep(t)
	path, _ := tenLineFile(t)
	t.Setenv("RX_TRACE_CACHE_MIN_SCAN_MS", "thresholds-test")
	t.Setenv("RX_TRACE_CACHE_MAX_RECORDS", "-7")
	log := captureDefaultLog(t)

	traceOnce(t, path, []string{"LINE"}, Options{NoCache: true})

	for _, want := range []string{
		"invalid_setting name=RX_TRACE_CACHE_MIN_SCAN_MS value=thresholds-test",
		"invalid_setting name=RX_TRACE_CACHE_MAX_RECORDS value=-7",
	} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
}

func TestReadEntryHead_ReadsTheFieldsBeforeTheRecords(t *testing.T) {
	cases := []struct {
		name string
		text string
		want entryHead
		ok   bool
	}{
		{"format 7", `{"version":7,"patterns":["a,\"matches\":b"],"chunk_count":1,"scan_ms":312,"record_count":2,"matches":[{"off`,
			entryHead{Version: 7, ScanMs: 312, RecordCount: 2}, true},
		{"format 6 reads 0", `{"version":6,"chunk_count":1,"matches":[]}`, entryHead{Version: 6}, true},
		{"no records key in the bytes", `{"version":7,"source_pa`, entryHead{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := readEntryHead([]byte(tc.text))
			if ok != tc.ok || got != tc.want {
				t.Errorf("readEntryHead = %+v, %v; want %+v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}
