package trace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wlame/rx-go/internal/index"
	"github.com/wlame/rx-go/internal/testutil/compressedcopy"
	"github.com/wlame/rx-go/internal/testutil/counting"
	"github.com/wlame/rx-go/internal/testutil/journalfixture"
	"github.com/wlame/rx-go/internal/testutil/seekablefile"
	"github.com/wlame/rx-go/internal/timestamps"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// matchTimeLog is an invented log of n lines: stamped lines in two
// zones, NEEDLE on stamped and on unstamped ones, and between them
// stretches of unstamped lines shorter and longer than a few hundred
// bytes.
func matchTimeLog(n int) []byte {
	r := rand.New(rand.NewPCG(uint64(n), 7))
	var b bytes.Buffer
	clock := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	for i := 0; i < n; {
		clock = clock.Add(time.Duration(r.IntN(5000)+1) * time.Millisecond)
		word, zone := "served", "+02:00"
		if r.IntN(3) == 0 {
			word = "NEEDLE"
		}
		if r.IntN(3) == 0 {
			zone = "-05:00"
		}
		fmt.Fprintf(&b, "%s%s INFO request %d %s %016x%016x\n", clock.Format("2006-01-02T15:04:05.000"), zone, i, word, r.Uint64(), r.Uint64())
		i++
		if i < 5 || r.IntN(4) > 0 {
			continue
		}
		for range r.IntN(40) {
			word = "call"
			if r.IntN(5) == 0 {
				word = "NEEDLE"
			}
			fmt.Fprintf(&b, "    at frame %d %s %s\n", i, word, strings.Repeat("x", r.IntN(60)))
			i++
		}
	}
	return b.Bytes()
}

// storedTime is what a match's time should be: the instant, and the clock
// its stamped line writes.
type storedTime struct {
	ms, written int64
	ok          bool
}

// timesByReadingEveryLine is the time of each line of text by its offset,
// found by parsing every line in order: the line's own timestamp, else
// the last one before it when that line starts at most lookback bytes
// before.
func timesByReadingEveryLine(t *testing.T, text []byte, lookback int64) map[int64]storedTime {
	t.Helper()
	format, ok := timestamps.Detect(text[:min(len(text), timestamps.SampleBytes)])
	if !ok {
		t.Fatal("no timestamp format")
	}
	parser, err := timestamps.NewParser(format, 0)
	if err != nil {
		t.Fatal(err)
	}
	times := map[int64]storedTime{}
	var last storedTime
	lastAt, at := int64(0), int64(0)
	for _, line := range bytes.SplitAfter(text, []byte{'\n'}) {
		if s, ok := index.LineStamp(parser, line); ok {
			last, lastAt = storedTime{s.Ms, s.Ms + int64(s.OffsetMinutes)*60_000, true}, at
		}
		if last.ok && at-lastAt <= lookback {
			times[at] = last
		} else {
			times[at] = storedTime{}
		}
		at += int64(len(line))
	}
	return times
}

// requireTimesOf fails the test unless every match of resp was asked for
// its time and has the one times gives its line.
func requireTimesOf(t *testing.T, name string, resp *rxtypes.TraceResponse, times map[int64]storedTime) {
	t.Helper()
	if len(resp.Matches) == 0 {
		t.Fatalf("%s: no match", name)
	}
	for _, m := range resp.Matches {
		got := storedTime{ok: m.TimeMS.MS != nil}
		if got.ok {
			got.ms = *m.TimeMS.MS
		}
		if m.TimeMS.Written != nil {
			got.written = *m.TimeMS.Written
		}
		if want := times[m.Offset]; !m.TimeMS.Asked || got != want {
			t.Fatalf("%s: the match at %d has the time %+v (asked %v), want %+v", name, m.Offset, got, m.TimeMS.Asked, want)
		}
	}
}

// copiesInEveryForm writes text as a plain file and in every compression rx
// reads, seekable zstd files with frames that end inside lines included,
// and returns the paths by what they are.
func copiesInEveryForm(t *testing.T, text []byte) map[string]string {
	t.Helper()
	forms := map[string]string{"plain": writeTextFile(t, "app.log", text)}
	for _, format := range []string{compressedcopy.Gzip, compressedcopy.Bzip2, compressedcopy.Xz, compressedcopy.Zstd, compressedcopy.SeekableZstd} {
		if data := compressedcopy.Encode(t, format, text); data != nil {
			forms[format] = writeTextFile(t, "app.log.copy", data)
		}
	}
	forms["seekable, cut inside lines"] = writeTextFile(t, "app.log.zst",
		seekablefile.Encode(t, seekablefile.SplitEvery(text, 700)))
	return forms
}

// Every match has the time a reading of every line gives its line, for
// every stored form, for one pattern and for several (two matches on one
// line have one time), with and without a lookback that reaches the
// nearest stamp.
func TestMatchTimes_EqualTheTimesOfEveryLineOnEveryStorage(t *testing.T) {
	chunkedTraceEnv(t)
	text := matchTimeLog(3000)
	forms := copiesInEveryForm(t, text)
	for _, lookback := range []int64{0, 60, 700, 65536} {
		times := timesByReadingEveryLine(t, text, lookback)
		for name, path := range forms {
			for _, patterns := range [][]string{{"NEEDLE"}, {"NEEDLE", "frame"}} {
				resp := traceOnce(t, path, patterns, Options{Times: &MatchTimes{Lookback: lookback}})
				requireTimesOf(t, fmt.Sprintf("%s, lookback %d, %v", name, lookback, patterns), resp, times)
			}
		}
	}
}

// A search that asks for no times answers as it did before: no match is
// marked as asked for, so none has the member, and nothing is read for
// one.
func TestMatchTimes_ASearchWithoutTimesReadsNone(t *testing.T) {
	chunkedTraceEnv(t)
	path := writeTextFile(t, "app.log", matchTimeLog(500))
	resp := traceOnce(t, path, []string{"NEEDLE"}, Options{wrapTimesReader: func(io.ReaderAt) io.ReaderAt {
		t.Error("the times were read")
		return nil
	}})
	for _, m := range resp.Matches {
		if !reflect.DeepEqual(m.TimeMS, rxtypes.MatchTime{}) {
			t.Fatalf("the match at %d has the time %+v", m.Offset, m.TimeMS)
		}
	}
}

// The matches of a file without a timestamp format have no time, and the
// times of one file are not taken for another: a directory's files are
// each read on their own.
func TestMatchTimes_EachFileIsReadOnItsOwn(t *testing.T) {
	chunkedTraceEnv(t)
	dir := t.TempDir()
	for name, text := range map[string]string{
		"a.log": "2026-03-02 09:00:00 INFO start\n2026-03-02 09:00:01 INFO NEEDLE\n",
		"b.txt": "NEEDLE one\nNEEDLE two\n",
		"c.log": "2026-04-05 10:00:00 INFO NEEDLE\n    NEEDLE below\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	resp := traceOnce(t, dir, []string{"NEEDLE", "INFO"}, Options{Times: &MatchTimes{Lookback: 1024}})
	got := map[string][]string{}
	for _, m := range resp.Matches {
		if !m.TimeMS.Asked {
			t.Errorf("a match of %s was not asked for its time", resp.Files[m.File])
		}
		shown := "null"
		if m.TimeMS.MS != nil {
			shown = time.UnixMilli(*m.TimeMS.MS).UTC().Format(time.DateTime)
		}
		if m.Pattern == "p1" {
			name := filepath.Base(resp.Files[m.File])
			got[name] = append(got[name], shown)
		}
	}
	want := map[string][]string{
		"a.log": {"2026-03-02 09:00:01"},
		"b.txt": {"null", "null"},
		"c.log": {"2026-04-05 10:00:00", "2026-04-05 10:00:00"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("times %v, want %v", got, want)
	}
}

// With a log zone other than UTC a time without a zone is read as a wall
// clock there and a time with one stays the instant it is; the written
// clock is the line's own either way. UTC changes nothing.
func TestMatchTimes_TheLogZoneReadsTimesWithoutAZone(t *testing.T) {
	chunkedTraceEnv(t)
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	bare := writeTextFile(t, "bare.log", []byte("2026-01-15 10:00:05 ERROR NEEDLE\n"))
	zoned := writeTextFile(t, "zoned.log", []byte("2026-01-15T10:00:05+01:00 ERROR NEEDLE\n"))
	clock := time.Date(2026, 1, 15, 10, 0, 5, 0, time.UTC).UnixMilli()
	const hour = int64(3_600_000)
	for _, tc := range []struct {
		path string
		zone *time.Location
		ms   int64
	}{
		{bare, nil, clock}, {bare, time.UTC, clock}, {bare, berlin, clock - hour},
		{zoned, nil, clock - hour}, {zoned, time.UTC, clock - hour}, {zoned, berlin, clock - hour},
	} {
		resp := traceOnce(t, tc.path, []string{"NEEDLE"}, Options{Times: &MatchTimes{LogZone: tc.zone}})
		requireTimesOf(t, fmt.Sprintf("%s in %v", filepath.Base(tc.path), tc.zone), resp,
			map[int64]storedTime{0: {ms: tc.ms, written: clock, ok: true}})
	}
}

// A trace-cache hit gives the times a fresh scan gives, whichever run
// wrote the entry: the entry holds none, so one written by a run with
// times is the one a run without them writes.
func TestMatchTimes_ACacheHitHasTheTimesOfAScan(t *testing.T) {
	chunkedTraceEnv(t)
	t.Setenv("RX_LARGE_FILE_MB", "1")
	t.Setenv("RX_TRACE_CACHE_MIN_SCAN_MS", "0")
	text := matchTimeLog(150_000)
	times := timesByReadingEveryLine(t, text, 700)
	withTimes := Options{Times: &MatchTimes{Lookback: 700}}
	for name, path := range map[string]string{
		"plain": writeTextFile(t, "app.log", text),
		"seekable": writeTextFile(t, "app.log.zst",
			seekablefile.Encode(t, seekablefile.SplitEvery(text, 64<<10))),
	} {
		var entries []string
		for _, first := range []Options{{}, withTimes} {
			t.Setenv("RX_CACHE_DIR", t.TempDir())
			traceOnce(t, path, []string{"NEEDLE"}, first)
			requireTraceCache(t, path)
			entry, err := os.ReadFile(CachePath(path, []string{"NEEDLE"}, nil))
			if err != nil {
				t.Fatal(err)
			}
			entries = append(entries, string(entry))
			requireTimesOf(t, name+" from the cache", cappedTraceFromCache(t, path, []string{"NEEDLE"}, withTimes), times)
		}
		if strings.Contains(entries[0], "time_ms") || strings.Contains(entries[1], "time_ms") {
			t.Errorf("%s: the trace cache holds times", name)
		}
	}
}

// A capped search gives each match it keeps its time, and the calls of
// Settled carry the times the answer has.
func TestMatchTimes_OfACappedSearchAndInSettled(t *testing.T) {
	chunkedTraceEnv(t)
	text := matchTimeLog(3000)
	times := timesByReadingEveryLine(t, text, 700)
	for name, path := range copiesInEveryForm(t, text) {
		for _, limit := range []int{1, 7, 100} {
			var settled []rxtypes.Match
			resp := traceOnce(t, path, []string{"NEEDLE", "frame"}, Options{
				MaxResults: &limit, Times: &MatchTimes{Lookback: 700},
				Settled: func(_ AnswerHead, matches []rxtypes.Match) { settled = append(settled, slices.Clone(matches)...) },
			})
			if len(resp.Matches) != limit {
				t.Fatalf("%s: %d matches under a cap of %d", name, len(resp.Matches), limit)
			}
			requireTimesOf(t, name, resp, times)
			if !reflect.DeepEqual(settled, resp.Matches) {
				t.Errorf("%s: the matches handed on while the search ran are not the answer's", name)
			}
		}
	}
}

// The times of a few matches in a large plain file cost the head read for
// the format and the bytes around each match, not a pass over the file; a
// stream is decoded up to its last match, not to its end.
func TestMatchTimes_ReadOnlyAroundTheMatches(t *testing.T) {
	chunkedTraceEnv(t)
	var b bytes.Buffer
	for i := range 200_000 {
		word := "served"
		if i == 30_000 || i == 30_001 || i == 60_000 {
			word = "NEEDLE"
		}
		fmt.Fprintf(&b, "2026-03-02 09:%02d:%02d INFO request %d %s %016x\n", i/60%60, i%60, i, word, uint64(i)*0x9E3779B97F4A7C15)
	}
	text := b.Bytes()
	budget := func(path string) int64 {
		t.Helper()
		var read *counting.ReaderAt
		resp := traceOnce(t, path, []string{"NEEDLE"}, Options{Times: &MatchTimes{Lookback: 65536},
			wrapTimesReader: func(r io.ReaderAt) io.ReaderAt { read = counting.NewReaderAt(r); return read }})
		if len(resp.Matches) != 3 || resp.Matches[2].TimeMS.MS == nil {
			t.Fatalf("matches %+v", resp.Matches)
		}
		return read.Load()
	}
	if got, most := budget(writeTextFile(t, "app.log", text)), int64(timestamps.SampleBytes+3*512); got > most {
		t.Errorf("a plain file: %d bytes read for three times, at most %d expected", got, most)
	}
	gz := compressedcopy.Encode(t, compressedcopy.Gzip, text)
	if got, most := budget(writeTextFile(t, "app.log.gz", gz)), int64(len(gz))*2/3; got > most {
		t.Errorf("a gzip file of %d bytes: %d read for matches in its first third, at most %d expected", len(gz), got, most)
	}
}

// A journal's matches have the times its text's lines have.
func TestMatchTimes_OfAJournalAreThoseOfItsText(t *testing.T) {
	chunkedTraceEnv(t)
	journal := journalfixture.Journal(t, "stamps-zstd-compact")
	times := timesByReadingEveryLine(t, journalfixture.SetText(t, "stamps"), 65536)
	resp := traceOnce(t, journal, []string{`\[[0-9]+\]: `}, Options{Times: &MatchTimes{Lookback: 65536}})
	requireTimesOf(t, "journal", resp, times)
}

// failingReaderAt fails every read past the first allowed bytes.
type failingReaderAt struct {
	r       io.ReaderAt
	allowed int64
}

var errReadFailed = errors.New("input/output error")

func (f failingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off+int64(len(p)) > f.allowed {
		return 0, errReadFailed
	}
	return f.r.ReadAt(p, off)
}

// A read that fails costs only times: the match it was for and the later
// ones have none, the answer keeps every match, and the file is no
// skipped file.
func TestMatchTimes_AFailedReadLeavesTheRestWithoutATime(t *testing.T) {
	chunkedTraceEnv(t)
	text := []byte(strings.Repeat("2026-03-02 09:00:01 INFO NEEDLE of the invented log\n", 60_000))
	path := writeTextFile(t, "app.log", text)
	allowed := int64(2 << 20)
	resp := traceOnce(t, path, []string{"NEEDLE"}, Options{Times: &MatchTimes{},
		wrapTimesReader: func(r io.ReaderAt) io.ReaderAt { return failingReaderAt{r: r, allowed: allowed} }})
	if len(resp.Matches) != 60_000 || len(resp.SkippedFiles) != 0 {
		t.Fatalf("%d matches, skipped %v", len(resp.Matches), resp.SkippedFiles)
	}
	for _, m := range resp.Matches {
		if readable := m.Offset+512 <= allowed; !m.TimeMS.Asked || (m.TimeMS.MS != nil) != readable {
			t.Fatalf("the match at %d: time %+v, readable %v", m.Offset, m.TimeMS, readable)
		}
	}
}

// A cancel while the times are read ends the search with the context's
// error: no answer with part of its times is given.
func TestMatchTimes_ACancelWhileTheyAreReadEndsTheSearch(t *testing.T) {
	chunkedTraceEnv(t)
	path := writeTextFile(t, "app.log", matchTimeLog(500))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resp, err := New().RunWithOptions(ctx, []string{path}, []string{"NEEDLE"}, Options{Times: &MatchTimes{},
		wrapTimesReader: func(r io.ReaderAt) io.ReaderAt { cancel(); return r }})
	if !errors.Is(err, context.Canceled) || resp != nil {
		t.Errorf("answer %v, error %v; want the cancel", resp, err)
	}
}

// No time is read for a match the cap cuts. A line two patterns match is
// two matches but counts once toward the cap while the files are read, so
// the second file here is searched before its matches turn out to be past
// the cap: it is not opened for times.
func TestMatchTimes_NoneIsReadForMatchesPastTheCap(t *testing.T) {
	chunkedTraceEnv(t)
	line := []byte("2026-03-02 09:00:01 ERROR NEEDLE\n")
	first := writeTextFile(t, "a.log", bytes.Repeat(line, 2))
	second := writeTextFile(t, "b.log", line)
	limit, opened := 3, 0
	resp, err := New().RunWithOptions(context.Background(), []string{first, second}, []string{"ERROR", "NEEDLE"}, Options{
		MaxResults: &limit, Times: &MatchTimes{},
		wrapTimesReader: func(r io.ReaderAt) io.ReaderAt { opened++; return r },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Matches) != limit || resp.FileChunks["f2"] != 1 {
		t.Fatalf("%d matches, chunks %v; want %d and both files searched", len(resp.Matches), resp.FileChunks, limit)
	}
	if opened != 1 {
		t.Errorf("%d files opened for times, want the first alone", opened)
	}
}
