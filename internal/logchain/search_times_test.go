package logchain

import (
	"context"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wlame/rx-go/internal/samples"
	"github.com/wlame/rx-go/internal/testutil/compressedcopy"
	"github.com/wlame/rx-go/internal/trace"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// timedMatch is one match's line in its chain, its text and its time:
// the instant, the clock its stamped line writes, "null" for a line
// without one and "absent" for a search without times.
type timedMatch struct {
	chainLine int64
	text      string
	ms        string
	written   string
}

// shownInstant is a time of the answer as text, "null" for none.
func shownInstant(ms *int64) string {
	if ms == nil {
		return "null"
	}
	return fmt.Sprint(*ms)
}

// timedMatchOf is a match as the tests here compare it.
func timedMatchOf(chainLine int64, text *string, at rxtypes.MatchTime) timedMatch {
	m := timedMatch{chainLine: chainLine, text: strings.TrimSuffix(*text, "\n"), ms: "absent"}
	if at.Asked {
		m.ms, m.written = shownInstant(at.MS), shownInstant(at.Written)
	}
	return m
}

// chainTimesOf searches path for every line with times read up to lookback
// bytes back, and returns the matches with the state of the first chain.
func chainTimesOf(t *testing.T, path string, lookback int64) (found []timedMatch, state string) {
	t.Helper()
	res := searchFor(t, SearchRequest{Paths: []string{path}, Patterns: []string{"^"},
		Options: trace.Options{Times: &trace.MatchTimes{Lookback: lookback}}})
	for _, m := range res.Answer.Matches {
		found = append(found, timedMatchOf(m.ChainLine, m.LineText, m.TimeMS))
	}
	return found, res.Answer.Chains["c1"].State
}

// fileTimesOf is what a trace with times gives every line of the file at
// path, numbered as the file numbers them.
func fileTimesOf(t *testing.T, path string, lookback int64) []timedMatch {
	t.Helper()
	resp, err := trace.New().RunWithOptions(context.Background(), []string{path}, []string{"^"},
		trace.Options{Times: &trace.MatchTimes{Lookback: lookback}})
	if err != nil {
		t.Fatal(err)
	}
	var found []timedMatch
	for _, m := range resp.Matches {
		found = append(found, timedMatchOf(int64(m.AbsoluteLineNumber), m.LineText, m.TimeMS))
	}
	return found
}

// partsApart returns want with the time of every line that takes it from
// an earlier part turned to null: what a chain answers while its parts are
// not read as one text. Every part is traced on its own for it.
func partsApart(t *testing.T, c builtChain, lookback int64, want []timedMatch) []timedMatch {
	t.Helper()
	var out []timedMatch
	for _, name := range c.order {
		for _, m := range fileTimesOf(t, filepath.Join(c.dir, name), lookback) {
			m.chainLine = want[len(out)].chainLine
			out = append(out, m)
		}
	}
	if len(out) != len(want) {
		t.Fatalf("%d lines in the parts, %d in the concatenation", len(out), len(want))
	}
	return out
}

// requireTimedMatches compares two lists of matches; -1 of got stands for
// a chain line not known.
func requireTimedMatches(t *testing.T, label string, got, want []timedMatch) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %d matches, want %d", label, len(got), len(want))
	}
	for i := range want {
		g := got[i]
		if g.chainLine == -1 {
			g.chainLine = want[i].chainLine
		}
		if g != want[i] {
			t.Fatalf("%s: match %d is %+v, want %+v", label, i, got[i], want[i])
		}
	}
}

// requireTimesOfTheWhole searches the chain c for every line with each of
// lookbacks: before its parts are indexed each line has the time its part
// alone gives it, and once they are, in a chain that is then ready, the
// time the concatenation gives it; in one that is invalid, still its
// part's. A lookback of whole KiB is compared with the line_timestamps of
// the chain's samples too. It returns how many lines take their time from
// an earlier part.
func requireTimesOfTheWhole(t *testing.T, c builtChain, lastState string, lookbacks ...int64) (carried int) {
	t.Helper()
	handle := filepath.Join(c.dir, c.name)
	concatenated, apart := map[int64][]timedMatch{}, map[int64][]timedMatch{}
	for _, lookback := range lookbacks {
		whole := fileTimesOf(t, c.concat, lookback)
		concatenated[lookback], apart[lookback] = whole, partsApart(t, c, lookback, whole)
		cold, state := chainTimesOf(t, handle, lookback)
		if state == rxtypes.ChainStateReady {
			t.Fatalf("the chain is ready before its parts are indexed")
		}
		requireTimedMatches(t, fmt.Sprintf("%s, lookback %d", state, lookback), cold, apart[lookback])
	}
	storeIndexes(t, c.dir, c.order...)
	for _, lookback := range lookbacks {
		want := concatenated[lookback]
		if lastState != rxtypes.ChainStateReady {
			want = apart[lookback]
		}
		indexed, state := chainTimesOf(t, handle, lookback)
		if state != lastState {
			t.Fatalf("the indexed chain is %s, want %s", state, lastState)
		}
		requireTimedMatches(t, fmt.Sprintf("%s, lookback %d", state, lookback), indexed, want)
		for i := range want {
			if want[i] != apart[lookback][i] {
				carried++
			}
		}
		if state == rxtypes.ChainStateReady && lookback%1024 == 0 {
			requireTimesOfSamples(t, c, lookback, indexed)
		}
	}
	return carried
}

// requireTimesOfSamples compares each match's time with line_timestamps
// of the chain's samples for its chain line alone.
func requireTimesOfSamples(t *testing.T, c builtChain, lookback int64, matches []timedMatch) {
	t.Helper()
	t.Setenv("RX_TIMESTAMP_LOOKBACK_KB", fmt.Sprint(lookback/1024))
	asked := make([]samples.OffsetOrRange, len(matches))
	for i, m := range matches {
		asked[i] = samples.OffsetOrRange{Start: m.chainLine}
	}
	resp := chainSamples(t, c, SamplesRequest{Lines: asked}, false)
	for _, m := range matches {
		pieces := resp.Samples[fmt.Sprint(m.chainLine)]
		lines, stamps := flatten(pieces)
		if len(lines) != 1 || lines[0] != m.text || shownInstant(stamps[0]) != m.ms {
			t.Fatalf("lookback %d, chain line %d (%q): the match has %s, the samples %q %s", lookback, m.chainLine,
				m.text, m.ms, lines, stampsText(stamps, len(stamps)))
		}
	}
}

// randomChain is an invented chain of three to five parts in mixed
// storages: each starts with some lines without a timestamp, many with
// none between its stamped lines and after them, some without a line break
// at the end, so the stretches that cross a part's edge are shorter and
// longer than a small lookback.
func randomChain(t *testing.T, seed uint64) builtChain {
	t.Helper()
	r := rand.New(rand.NewPCG(seed, 11))
	codecs := []string{"", compressedcopy.Gzip, compressedcopy.SeekableZstd}
	clock := chainBase
	bare := func(b *strings.Builder, most int) {
		for range r.IntN(most + 1) {
			fmt.Fprintf(b, "    at frame %s\n", strings.Repeat("x", r.IntN(40)))
		}
	}
	count := 3 + r.IntN(3)
	files := make([]chainFile, 0, count)
	for k := count - 1; k >= 0; k-- {
		f := chainFile{name: "app.log", codec: codecs[r.IntN(len(codecs))]}
		if k > 0 {
			f.name = fmt.Sprintf("app.log.%d%s", k, map[string]string{"": "", compressedcopy.Gzip: ".gz", compressedcopy.SeekableZstd: ".zst"}[f.codec])
		} else {
			f.codec = ""
		}
		var b strings.Builder
		bare(&b, 12)
		for range 3 + r.IntN(5) {
			clock = clock.Add(time.Duration(1+r.IntN(90_000)) * time.Millisecond)
			fmt.Fprintf(&b, "%s request %d\n", clock.Format("2006-01-02 15:04:05.000"), r.IntN(1000))
			bare(&b, 5)
		}
		bare(&b, 12)
		text := b.String()
		if r.IntN(2) == 0 {
			text = strings.TrimSuffix(text, "\n")
		}
		f.text = []byte(text)
		files = append(files, f)
	}
	return buildChain(t, "app.log", files)
}

// A match of a ready chain has the time the concatenation of the parts
// gives its line, and the time the chain's samples give it: over gzip,
// seekable and plain parts that start with lines without a timestamp, end
// with them, and end without a line break, for lookbacks that reach past a
// part's edge and that do not. Before the parts are indexed only the lines
// that need an earlier part differ, and have no time.
func TestSearchTimes_AreThoseOfTheConcatenationAndOfTheSamples(t *testing.T) {
	carried := 0
	for seed := range uint64(12) {
		t.Run(fmt.Sprint("chain ", seed), func(t *testing.T) {
			carried += requireTimesOfTheWhole(t, randomChain(t, seed), rxtypes.ChainStateReady, 0, 60, 300, 1024, 65536)
		})
	}
	if carried < 100 {
		t.Errorf("%d lines took their time from an earlier part: the chains test too little", carried)
	}
}

// The distance to a stamped line of an earlier part is counted in the
// chain's text: the line break the chain adds after a part that ends
// without one counts, so at each lookback at, below and above the distance of each line
// the answer is the concatenation's. The end of the part is read only for
// the line whose distance it decides.
func TestSearchTimes_TheAddedLineBreakCounts(t *testing.T) {
	for _, tc := range []struct {
		name      string
		withBreak bool
		codec     string
	}{
		{"app.log.1", true, ""}, {"app.log.1", false, ""},
		{"app.log.1.gz", true, compressedcopy.Gzip}, {"app.log.1.gz", false, compressedcopy.Gzip},
		{"app.log.1.zst", false, compressedcopy.SeekableZstd},
	} {
		t.Run(fmt.Sprintf("%s ends with a line break %v", tc.name, tc.withBreak), func(t *testing.T) {
			c := buildChain(t, "app.log", []chainFile{
				{name: tc.name, text: append(timedLines(chainBase.Add(-time.Minute), time.Second, 1, 2, tc.name), stamped(chainBase, 80, "last", tc.withBreak)...), codec: tc.codec},
				{name: "app.log", text: append(traceback(3, 40, "active"), timedLines(chainBase.Add(time.Minute), time.Second, 7, 3, "app.log")...)},
			})
			whole := map[int64][]timedMatch{}
			for _, lookback := range []int64{79, 80, 81, 119, 120, 121, 159, 160, 161} {
				whole[lookback] = fileTimesOf(t, c.concat, lookback)
			}
			storeIndexes(t, c.dir, c.order...)
			handle := filepath.Join(c.dir, c.name)
			for lookback, want := range whole {
				counts, _ := countPartReads(t)
				got, _ := chainTimesOf(t, handle, lookback)
				requireTimedMatches(t, fmt.Sprintf("lookback %d", lookback), got, want)
				// The three lines start 80, 120 and 160 bytes after the stamp
				// when the part ends with its line break.
				reads := 0
				if lookback == 80 || lookback == 120 || lookback == 160 {
					reads = 1
				}
				if counts.ends[tc.name] != reads {
					t.Errorf("lookback %d: the end of %s was read %d times, want %d", lookback, tc.name, counts.ends[tc.name], reads)
				}
			}
		})
	}
}

// No earlier part is read for the times of a later part's lines: the
// stamp before a part comes from what its index holds, and the one stretch
// a compressed part is decoded is the last byte, and only when a line's
// distance decides on it.
func TestSearchTimes_NoEarlierPartIsReadForThem(t *testing.T) {
	c := tracebackChain(t)
	storeIndexes(t, c.dir, c.order...)
	counts, _ := countPartReads(t)
	builds := buildPartIndex
	t.Cleanup(func() { buildPartIndex = builds })
	buildPartIndex = func(path string) (*rxtypes.UnifiedFileIndex, error) {
		t.Errorf("an index of %s was built for a search", path)
		return builds(path)
	}
	got, state := chainTimesOf(t, filepath.Join(c.dir, c.name), 65536)
	if state != rxtypes.ChainStateReady {
		t.Fatalf("the chain is %s", state)
	}
	for _, m := range got {
		if m.ms == "null" {
			t.Errorf("chain line %d has no time", m.chainLine)
		}
	}
	if len(counts.ends) != 0 {
		t.Errorf("ends of parts read: %v", counts.ends)
	}
}

// A part without any timestamp makes its chain invalid, and an invalid
// chain is not one text: the lines at the top of the parts after it have
// the times their own part gives them, like the parts of a pending chain,
// and the part itself has none.
func TestSearchTimes_OfAnInvalidChainStayInTheirPart(t *testing.T) {
	c := buildChain(t, "app.log", []chainFile{
		{name: "app.log.2", text: timedLines(chainBase, time.Second, 1, 4, "app.log.2")},
		{name: "app.log.1", text: traceback(4, 50, "bare")},
		{name: "app.log", text: append(traceback(2, 50, "active"), timedLines(chainBase.Add(time.Hour), time.Second, 11, 3, "app.log")...)},
	})
	requireTimesOfTheWhole(t, c, rxtypes.ChainStateInvalid, 1024, 65536)
}

// Each part is read in its own frame: a line that takes the stamp of a
// part whose lines write a zone has that instant and shows that clock, and
// a part without zones is read in RX_LOG_TZ. A part named by its own path
// is a file on its own, as a trace reads it.
func TestSearchTimes_EachPartKeepsItsOwnFrame(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("RX_LOG_TZ", "Europe/Berlin")
	dir := writeChainFiles(t, t.TempDir(), []chainFile{
		{name: "app.log.2", text: []byte("2026-10-01 08:59:58 zero\n2026-10-01 09:00:00 one\n2026-10-01 09:00:01 two\n")},
		{name: "app.log.1", text: []byte("  below two\n2026-10-01T13:00:00+05:00 three\n2026-10-01T13:00:01+05:00 three\n2026-10-01T04:30:00-05:00 four\n")},
		{name: "app.log", text: []byte("  below four\n2026-10-01 23:00:00 five\n2026-10-01 23:00:00 five\n2026-10-01 23:00:00 five\n")},
	})
	storeIndexes(t, dir, "app.log.2", "app.log.1", "app.log")
	search := func(path string) []string {
		res := searchFor(t, SearchRequest{Paths: []string{path}, Patterns: []string{"^  "},
			Options: trace.Options{Times: &trace.MatchTimes{Lookback: 1024, LogZone: berlin}}})
		var got []string
		for _, m := range res.Answer.Matches {
			at := timedMatchOf(m.ChainLine, m.LineText, m.TimeMS)
			got = append(got, fmt.Sprintf("%d %s %s", at.chainLine, at.ms, at.written))
		}
		return got
	}
	ms := func(text string) int64 {
		at, err := time.Parse(time.RFC3339, text)
		if err != nil {
			t.Fatal(err)
		}
		return at.UnixMilli()
	}
	want := []string{
		fmt.Sprintf("4 %d %d", ms("2026-10-01T07:00:01Z"), ms("2026-10-01T09:00:01Z")),
		fmt.Sprintf("8 %d %d", ms("2026-10-01T09:30:00Z"), ms("2026-10-01T04:30:00Z")),
	}
	if got := search(filepath.Join(dir, "app.log")); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("times %q\nwant %q", got, want)
	}
	if got := search(filepath.Join(dir, "app.log.1")); fmt.Sprint(got) != "[-1 null null]" {
		t.Errorf("a part on its own: %q", got)
	}
}

// Without times no match has the member.
func TestSearchTimes_ASearchWithoutThemReadsNone(t *testing.T) {
	c := tracebackChain(t)
	storeIndexes(t, c.dir, c.order...)
	res := searchFor(t, SearchRequest{Paths: []string{filepath.Join(c.dir, c.name)}, Patterns: []string{"^"}})
	for _, m := range res.Answer.Matches {
		if !m.TimeMS.IsZero() {
			t.Fatalf("chain line %d has a time: %+v", m.ChainLine, m.TimeMS)
		}
	}
}

// The zone offset a line writes comes from the index's list of where it
// changes: 0 for timestamps without a zone, not known when the index gave
// the list up.
func TestWrittenOffset(t *testing.T) {
	changes := []rxtypes.ZoneOffset{{Line: 3, OffsetMinutes: 60}, {Line: 7, OffsetMinutes: -300}}
	for _, tc := range []struct {
		name string
		ti   rxtypes.TimeIndex
		line int64
		want string
	}{
		{"no zone", rxtypes.TimeIndex{}, 5, "0"},
		{"the first run", rxtypes.TimeIndex{HasZone: true, ZoneOffsets: changes}, 6, "60"},
		{"the line of a change", rxtypes.TimeIndex{HasZone: true, ZoneOffsets: changes}, 7, "-300"},
		{"past the last change", rxtypes.TimeIndex{HasZone: true, ZoneOffsets: changes}, 90, "-300"},
		{"too many changes", rxtypes.TimeIndex{HasZone: true}, 7, "unknown"},
	} {
		got := "unknown"
		if offset := writtenOffset(&tc.ti, tc.line); offset != nil {
			got = fmt.Sprint(*offset)
		}
		if got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
}
