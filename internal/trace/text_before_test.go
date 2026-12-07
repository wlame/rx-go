package trace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/testutil/compressedcopy"
	"github.com/wlame/rx-go/internal/testutil/counting"
	"github.com/wlame/rx-go/pkg/rxtypes"

	sandbox "github.com/wlame/rx-go/internal/paths"
)

// stampBefore is a text before each file that holds one stamped line,
// distance bytes before every file's first byte, and records what it was
// asked; fails lists the starts it answers with an error.
type stampBefore struct {
	distance    int64
	ms, written int64
	fails       map[int64]bool
	asked       []string
}

var errTextBefore = errors.New("the text before cannot be read")

func (s *stampBefore) TimeBefore(_ context.Context, file string, start, lookback int64) (rxtypes.MatchTime, error) {
	s.asked = append(s.asked, fmt.Sprintf("%s:%d", file, start))
	switch {
	case s.fails[start]:
		return rxtypes.MatchTime{}, errTextBefore
	case start+s.distance > lookback:
		return rxtypes.MatchTime{}, nil
	}
	return rxtypes.MatchTime{MS: &s.ms, Written: &s.written}, nil
}

// searchAfter searches files for pattern as one plan whose files are read
// after the text before.
func searchAfter(t *testing.T, before TextBefore, pattern string, opts Options, files ...string) *rxtypes.TraceResponse {
	t.Helper()
	resp, err := New().RunResolved(context.Background(), func(context.Context) (*SearchPlan, error) {
		plan := &SearchPlan{Paths: files, Before: before}
		for _, file := range files {
			src, err := sandbox.Pin(file)
			if err != nil {
				return nil, err
			}
			classified, err := ClassifyForSearch(src)
			if err != nil {
				return nil, err
			}
			plan.Files = append(plan.Files, classified)
		}
		return plan, nil
	}, []string{pattern}, opts)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// shownTimes is the time of each match of file as `offset=ms`, or
// `offset=ms/written` when the clock the line writes is another one.
func shownTimes(resp *rxtypes.TraceResponse, file string) string {
	var words []string
	for _, m := range resp.Matches {
		if m.File != file {
			continue
		}
		word := fmt.Sprintf("%d=null", m.Offset)
		if !m.TimeMS.Asked {
			word = fmt.Sprintf("%d=absent", m.Offset)
		} else if m.TimeMS.MS != nil {
			word = fmt.Sprintf("%d=%d", m.Offset, *m.TimeMS.MS)
			if m.TimeMS.Written != nil && *m.TimeMS.Written != *m.TimeMS.MS {
				word += fmt.Sprintf("/%d", *m.TimeMS.Written)
			}
		}
		words = append(words, word)
	}
	return strings.Join(words, " ")
}

// steadyLog is n stamped lines, the first at 2026-03-02 09:00:00.
func steadyLog(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "2026-03-02 09:%02d:%02d.000 INFO request %d %016x\n", i/60%60, i%60, i, uint64(i)*0x9E3779B97F4A7C15)
	}
	return b.String()
}

// A line at the top of a file with no stamped line of its file at or
// before it asks the text before the file, which decides by the lookback;
// every other line has the time its own file gives it and asks nothing,
// and neither does a file without a timestamp format or a search without
// times.
func TestTextBefore_IsAskedOnlyForALineWithNoStampedLineBeforeIt(t *testing.T) {
	chunkedTraceEnv(t)
	first := writeTextFile(t, "a.log", []byte(steadyLog(50)))
	top := "    at TOP one\n    at TOP two\n2026-03-02 10:00:00.000 INFO TOP own\n    at TOP after\n"
	second := writeTextFile(t, "b.log", []byte(top+steadyLog(60)))
	bare := writeTextFile(t, "c.log", []byte("plain TOP\nno stamp TOP\n"))
	before := &stampBefore{distance: 290, ms: 1_000, written: 4_600_000}
	withTimes := Options{Times: &MatchTimes{Lookback: 300}}

	resp := searchAfter(t, before, "TOP", withTimes, first, second, bare)
	if got, want := shownTimes(resp, "f2"), "0=1000/4600000 15=null 30=1772445600000 67=1772445600000"; got != want {
		t.Errorf("times %s\nwant %s", got, want)
	}
	if got := shownTimes(resp, "f3"); got != "0=null 10=null" {
		t.Errorf("a file without timestamps: %s", got)
	}
	if got := strings.Join(before.asked, " "); got != "f2:0 f2:15" {
		t.Errorf("asked for %s, want the two lines above the first stamp", got)
	}

	// Below a lookback of 15 only the first line can reach past the top.
	before.asked = nil
	searchAfter(t, before, "TOP", Options{Times: &MatchTimes{Lookback: 15}}, second)
	searchAfter(t, before, "TOP", Options{Times: &MatchTimes{}}, second)
	if got := strings.Join(before.asked, " "); got != "f1:0" {
		t.Errorf("small lookbacks asked for %s", got)
	}
	before.asked = nil
	if got := shownTimes(searchAfter(t, before, "TOP", Options{}, second), "f1"); strings.Contains(got, "=1") || len(before.asked) != 0 {
		t.Errorf("without times: %s, asked %v", got, before.asked)
	}
}

// A text before a file that cannot be read costs the time of the lines it
// was asked for alone, and is logged once for the file.
func TestTextBefore_AFailureLeavesOnlyItsLineWithoutATime(t *testing.T) {
	chunkedTraceEnv(t)
	var log bytes.Buffer
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	path := writeTextFile(t, "a.log", []byte("    at TOP\n    at TOP\n    at TOP\n"+steadyLog(5)+"TOP\n"))
	before := &stampBefore{distance: 1, ms: 7, written: 7, fails: map[int64]bool{0: true, 22: true}}
	resp := searchAfter(t, before, "TOP", Options{Times: &MatchTimes{Lookback: 4096}}, path)
	end := int64(33 + len(steadyLog(5)))
	if got, want := shownTimes(resp, "f1"), fmt.Sprintf("0=null 11=7 22=null %d=1772442004000", end); got != want {
		t.Errorf("times %s, want %s", got, want)
	}
	if n := strings.Count(log.String(), "trace_match_times_unreadable"); n != 1 || !strings.Contains(log.String(), errTextBefore.Error()) {
		t.Errorf("%d records: %s", n, log.String())
	}
}

// The text before a file adds no read of the file itself, plain or
// seekable.
func TestTextBefore_AddsNoReadOfTheFile(t *testing.T) {
	chunkedTraceEnv(t)
	text := []byte("    at RARE top\n" + steadyLog(60_000) + "2026-03-02 10:00:00.000 INFO RARE end\n")
	files := map[string][]byte{"plain": text, "seekable": compressedcopy.Encode(t, compressedcopy.SeekableZstd, text)}
	for name := range maps.Keys(files) {
		path := writeTextFile(t, "big.log", files[name])
		readFor := func(before TextBefore) (int64, string) {
			var read *counting.ReaderAt
			resp := searchAfter(t, before, "RARE", Options{Times: &MatchTimes{Lookback: 65536},
				wrapTimesReader: func(r io.ReaderAt) io.ReaderAt { read = counting.NewReaderAt(r); return read }}, path)
			return read.Load(), shownTimes(resp, "f1")
		}
		alone, _ := readFor(nil)
		with, times := readFor(&stampBefore{distance: 10, ms: 7, written: 7})
		if !strings.HasPrefix(times, "0=7 ") || strings.Contains(times, "null") {
			t.Fatalf("%s: times %s", name, times)
		}
		if with != alone || with == 0 {
			t.Errorf("%s: %d bytes read with a text before the file, %d without one", name, with, alone)
		}
	}
}
