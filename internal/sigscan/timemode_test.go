package sigscan

import (
	"context"
	"fmt"
	"maps"
	"math/rand/v2"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/wlame/rx-go/internal/signatures"
	"github.com/wlame/rx-go/internal/testutil/journalfixture"
)

// timedCatalogue has one signature of every kind that takes a finding's
// time, and none that needs every line's time.
var timedCatalogue = sigFile(
	regexSig("err", `ERROR code=\d+`),
	regexSig("retry", "retry scheduled"),
	kindSig("tb", "block", "start: '^Traceback'", `continue: '^\s'`),
	kindSig("blanks", "run", "blank: true", "min: 2"),
	kindSig("repeats", "run", "same: true", "min: 3"),
	kindSig("dump", "run", "match: '^    continuation'", "min: 4"),
	measureSig("json", "json-block", ""),
	measureSig("long", "long-line", "window: 3, factor: 2, min_bytes: 200"),
	measureSig("b64", "base64-run", "min_length: 16"),
	measureSig("raw", "binary", ""),
	measureSig("gaps", "time-gap", "min_gap: 5m"),
)

// timedIDs are the ids of timedCatalogue but "gaps", which needs every
// line's time.
var timedIDs = []string{"err", "retry", "tb", "blanks", "repeats", "dump", "json", "long", "b64", "raw"}

// timedLog is an invented log from seed: stamped lines in two zones,
// between them stretches of unstamped lines shorter and longer than a few
// hundred bytes, findings on stamped and on unstamped lines, blocks,
// runs, JSON blocks, long lines and lines of raw bytes, in about segments
// pieces of one to forty lines, some ending in "\r\n".
func timedLog(seed uint64, segments int) string {
	r := rand.New(rand.NewPCG(seed, seed*7919))
	clock := 9 * 3_600_000
	stamp := func() string {
		clock += r.IntN(5_000) + 1
		zone := "+02:00"
		if r.IntN(3) == 0 {
			zone = "-05:00"
		}
		return fmt.Sprintf("2026-03-02T%02d:%02d:%02d.%03d%s", clock/3_600_000, clock/60_000%60, clock/1000%60, clock%1000, zone)
	}
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	// The head is stamped, so the format is found.
	for i := range 4 {
		add("%s INFO service started part %d", stamp(), i)
	}
	for n := range segments {
		switch r.IntN(14) {
		case 0, 1:
			add("%s INFO request %d served", stamp(), n)
		case 2:
			add("%s ERROR code=%d request failed", stamp(), n)
		case 3:
			add("ERROR code=%d retry scheduled", n)
		case 4:
			for j := range 2 + r.IntN(4) {
				add("    at worker.step(%d) in pool", j)
			}
		case 5:
			errorAt := r.IntN(40)
			for j := range 12 + r.IntN(30) {
				add("    continuation %d of a long dump of state", j)
				if j == errorAt {
					add("    ERROR code=%d inside the dump", n)
				}
			}
		case 6:
			add("%s WARN job %d crashed", stamp(), n)
			add("Traceback (most recent call last):")
			for j := range 1 + r.IntN(4) {
				add("  File \"job.py\", line %d, in run", j)
			}
			add("ValueError: bad input %d", n)
		case 7:
			for range 2 + r.IntN(4) {
				add("")
			}
		case 8:
			for range 2 + r.IntN(5) {
				add("    heartbeat pending")
			}
		case 9:
			add("{")
			add("  \"job\": %d,", n)
			add("  \"state\": \"failed\"")
			add("}")
		case 10:
			add("    %s", strings.Repeat("x", 250+r.IntN(300)))
		case 11:
			add("    payload=QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo=")
		case 12:
			add("    raw \xff\xfe bytes %d", n)
		default:
			add("%s WARN queue depth %d\r", stamp(), n)
		}
	}
	return lines(out...)
}

// allFindings are the findings of every signature of res.
func allFindings(res *Result) []Finding {
	var out []Finding
	for _, r := range res.BySignature {
		out = append(out, r.Findings...)
	}
	return out
}

// requireVariedTimes fails when a generated log tests nothing: it must
// give findings with a time and without one (too far from a stamped
// line), times in both zones, and a finding of every signature.
func requireVariedTimes(t *testing.T, res *Result) {
	t.Helper()
	timed, untimed, offsets := 0, 0, map[int]bool{}
	for _, f := range allFindings(res) {
		if f.TimeMS == nil {
			untimed++
			continue
		}
		timed++
		offsets[f.TimeOffsetMinutes] = true
	}
	if timed <= 20 || untimed == 0 || !offsets[120] || !offsets[-300] {
		t.Fatalf("the log tests nothing: %d findings with a time, %d without, offsets %v", timed, untimed, offsets)
	}
	for id, r := range res.BySignature {
		if r.Count == 0 {
			t.Fatalf("the log tests nothing: %s found nothing", id)
		}
	}
}

// Read on demand, every finding of every signature equals, field by
// field and its time and zone offset included, the finding a scan that
// reads every line gives: on every chunking (edges inside unstamped
// stretches, right after stamped lines, inside blocks and runs) and every
// storage, with stretches shorter and longer than the lookback.
func TestScan_OnDemandTimesEqualEveryLineTimes(t *testing.T) {
	sigs := loadSigs(t, timedCatalogue, timedIDs...)
	variants := append(chunkVariants(), storageVariants()...)
	for seed := uint64(1); seed <= 2; seed++ {
		text := []byte(timedLog(seed, 120))
		for _, lookback := range []int{0, 256, 1500} {
			everyLine := Options{LookbackBytes: lookback, TimeMode: TimesEveryLine}
			onDemand := Options{LookbackBytes: lookback, TimeMode: TimesOnDemand}
			want := scanVariant(t, variant{name: "reference", tune: defaultTuning(), workers: 1}, text, sigs, everyLine)
			if lookback > 0 { // at 0 only stamped lines have a time
				requireVariedTimes(t, want)
			}
			for _, v := range append(variants, variant{name: "one chunk", tune: defaultTuning(), workers: 1}) {
				t.Run(fmt.Sprintf("seed-%d/lookback-%d/%s", seed, lookback, v.name), func(t *testing.T) {
					requireSameFindings(t, want, scanVariant(t, v, text, sigs, onDemand))
				})
			}
		}
	}
}

// A findings cap keeps the first findings, and their times are the same
// on demand: the walks that only count past the cap read no time.
func TestScan_OnDemandTimesEqualEveryLineTimesUnderACap(t *testing.T) {
	sigs := loadSigs(t, timedCatalogue, timedIDs...)
	text := []byte(timedLog(5, 200))
	want := scanVariant(t, variant{name: "reference", tune: defaultTuning(), workers: 1}, text, sigs,
		Options{LookbackBytes: 1500, Cap: 3, TimeMode: TimesEveryLine})
	for _, v := range chunkVariants() {
		t.Run(v.name, func(t *testing.T) {
			requireSameFindings(t, want, scanVariant(t, v, text, sigs, Options{LookbackBytes: 1500, Cap: 3}))
		})
	}
}

// The text of a systemd journal is read as a stream: its findings have
// the same times on demand as with every line read, in batches of any
// size, and the times of the same text saved as a plain file.
func TestScan_OnDemandTimesOfAJournal(t *testing.T) {
	sigs := loadSigs(t, sigFile(
		regexSig("line", `[02468]$`),
		kindSig("pairs", "run", "match: '[a-m]$'", "min: 2"),
	), "line", "pairs")
	for _, set := range []string{"basic", "many", "stamps"} {
		file := classify(t, journalfixture.Journal(t, set+"-zstd-compact"))
		for _, lookback := range []int{0, 64, 1 << 20} {
			want, err := scanFile(context.Background(), file, sigs, Options{Workers: 1, LookbackBytes: lookback, TimeMode: TimesEveryLine}, defaultTuning())
			if err != nil {
				t.Fatal(err)
			}
			if set == "many" && allFindings(want)[0].TimeMS == nil {
				t.Fatal("the journal's findings have no time; the case tests nothing")
			}
			for _, batchLines := range []int{1, 3, 64} {
				t.Run(fmt.Sprintf("%s/lookback-%d/%d-lines", set, lookback, batchLines), func(t *testing.T) {
					tune := defaultTuning()
					tune.batchLines = batchLines
					got, err := scanFile(context.Background(), file, sigs, Options{Workers: 3, LookbackBytes: lookback}, tune)
					if err != nil {
						t.Fatal(err)
					}
					requireSameFindings(t, want, got)
				})
			}
			plain := scanOne(t, string(journalfixture.SetText(t, set)), sigs, Options{LookbackBytes: lookback})
			requireSameFindings(t, want, plain)
		}
	}
}

// With times off, every finding equals the one a scan that reads every
// line gives, but for its time: none, and no zone offset.
func TestScan_TimesOffGivesTheSameFindingsWithoutTimes(t *testing.T) {
	sigs := loadSigs(t, timedCatalogue, timedIDs...)
	text := []byte(timedLog(3, 120))
	want := scanVariant(t, variant{name: "reference", tune: defaultTuning(), workers: 1}, text, sigs,
		Options{LookbackBytes: 1500, TimeMode: TimesEveryLine})
	requireVariedTimes(t, want)
	for _, r := range want.BySignature {
		for i := range r.Findings {
			r.Findings[i].TimeMS, r.Findings[i].TimeOffsetMinutes = nil, 0
		}
	}
	for _, v := range append(chunkVariants(), storageVariants()...) {
		t.Run(v.name, func(t *testing.T) {
			requireSameFindings(t, want, scanVariant(t, v, text, sigs, Options{LookbackBytes: 1500, TimeMode: TimesOff}))
		})
	}
}

// A selection with a signature that needs every line's time is scanned
// reading every line whatever mode was asked, and the result says so; any
// other keeps the mode asked.
func TestScan_ASelectionThatNeedsEveryLineRaisesTheMode(t *testing.T) {
	text := timedLog(4, 60)
	plain := loadSigs(t, timedCatalogue, "err", "tb")
	withGaps := loadSigs(t, timedCatalogue, "err", "gaps")
	for _, asked := range []TimeMode{TimesOnDemand, TimesOff, TimesEveryLine} {
		if got := scanOne(t, text, plain, Options{LookbackBytes: 1500, TimeMode: asked}); got.TimeMode != asked {
			t.Errorf("mode %d asked: the scan ran in mode %d", asked, got.TimeMode)
		}
		raised := scanOne(t, text, withGaps, Options{LookbackBytes: 1500, TimeMode: asked})
		if raised.TimeMode != TimesEveryLine {
			t.Errorf("mode %d asked with a time-gap measure: the scan ran in mode %d", asked, raised.TimeMode)
		}
		want := scanOne(t, text, plain, Options{LookbackBytes: 1500})
		if !reflect.DeepEqual(raised.BySignature["err"], want.BySignature["err"]) {
			t.Errorf("mode %d asked with a time-gap measure: err's findings have other times", asked)
		}
	}
}

// A request with times reads them on demand, one without reads none; the
// zero Options read on demand.
func TestTimeModeFor(t *testing.T) {
	if got := TimeModeFor(signatures.TimesWanted); got != TimesOnDemand || got != (Options{}).TimeMode {
		t.Errorf("times wanted: mode %d", got)
	}
	if got := TimeModeFor(signatures.TimesNotWanted); got != TimesOff {
		t.Errorf("times not wanted: mode %d", got)
	}
}

// scanCounting scans text as a plain file in one chunk and returns how
// often the timestamp parser read each line, by the bytes it was given.
func scanCounting(t *testing.T, text string, sigs []*signatures.Signature, opts Options) (*Result, map[string]int) {
	t.Helper()
	var mu sync.Mutex
	parses := map[string]int{}
	tune := defaultTuning()
	tune.stampParsed = func(window []byte) {
		mu.Lock()
		defer mu.Unlock()
		parses[string(window)]++
	}
	opts.Workers = 1
	res, err := scanFile(context.Background(), writeFile(t, "app.log", []byte(text)), sigs, opts, tune)
	if err != nil {
		t.Fatal(err)
	}
	return res, parses
}

// stampedLog is n distinct stamped lines with an ERROR on every every-th.
func stampedLog(n, every int) string {
	var b strings.Builder
	for i := range n {
		level := "INFO"
		if i%every == every-1 {
			level = "ERROR code=7"
		}
		fmt.Fprintf(&b, "2026-03-02T10:%02d:%02d.000Z %s line %d\n", i/60%60, i%60, level, i)
	}
	return b.String()
}

// With times off the parser reads no line; reading every line, it reads
// each once; on demand, about one per finding, though a value measure
// tests every line and a `same` run begins on every line.
func TestScan_LinesTheParserReadsInEachMode(t *testing.T) {
	sigs := loadSigs(t, timedCatalogue, timedIDs...)
	text := stampedLog(2_000, 100)
	res, off := scanCounting(t, text, sigs, Options{LookbackBytes: 1 << 20, TimeMode: TimesOff})
	if res.BySignature["err"].Count != 20 || len(off) != 0 {
		t.Errorf("times off: %d findings, %d lines parsed, want 20 and 0", res.BySignature["err"].Count, len(off))
	}
	_, every := scanCounting(t, text, sigs, Options{LookbackBytes: 1 << 20, TimeMode: TimesEveryLine})
	if len(every) != 2_000 {
		t.Errorf("every line: %d lines parsed, want 2000", len(every))
	}
	for window, n := range every {
		if n != 1 {
			t.Errorf("every line: %q parsed %d times", window, n)
		}
	}
	res, lazy := scanCounting(t, text, sigs, Options{LookbackBytes: 1 << 20})
	findings := len(allFindings(res))
	if findings != 20 {
		t.Fatalf("%d findings, want 20", findings)
	}
	// Besides a line for each finding: the chunk's last line (its last
	// stamp, for the chunks after it) and the run on its first line,
	// which may continue a run of the chunk before.
	parsed := 0
	for n := range maps.Values(lazy) {
		parsed += n
	}
	if parsed > findings+2 {
		t.Errorf("on demand: %d lines parsed for %d findings", parsed, findings)
	}
}

// On demand, a finding deep in a stretch of unstamped lines walks back to
// the last stamped line, and stops where the finding before it looked: no
// line is parsed twice. With a short lookback it walks back no farther
// than the lookback.
func TestScan_OnDemandParsesALineAtMostOnce(t *testing.T) {
	sigs := loadSigs(t, timedCatalogue, "err")
	var b strings.Builder
	b.WriteString(stampedLog(30, 1_000))
	for i := range 6_000 {
		level := "detail"
		if i%400 == 399 {
			level = "ERROR code=9"
		}
		fmt.Fprintf(&b, "    %s of entry %d\n", level, i)
	}
	for _, lookback := range []int{1 << 20, 4096} {
		t.Run(fmt.Sprintf("lookback-%d", lookback), func(t *testing.T) {
			res, parses := scanCounting(t, b.String(), sigs, Options{LookbackBytes: lookback})
			want, _ := scanCounting(t, b.String(), sigs, Options{LookbackBytes: lookback, TimeMode: TimesEveryLine})
			requireSameFindings(t, want, res)
			findings := res.BySignature["err"].Findings
			if len(findings) != 15 {
				t.Fatalf("%d findings, want 15", len(findings))
			}
			for window, n := range parses {
				if n != 1 {
					t.Errorf("%q parsed %d times", window, n)
				}
			}
			for _, f := range findings {
				if (f.TimeMS != nil) != (lookback == 1<<20) {
					t.Errorf("line %d: time %d", f.StartLine, derefTime(f.TimeMS))
				}
			}
			// Each finding reads only the lines that start within the
			// lookback before it, at least 22 bytes a line.
			if bound := len(findings)*(4096/22+2) + 2; lookback == 4096 && len(parses) > bound {
				t.Errorf("%d lines parsed, want at most %d", len(parses), bound)
			}
		})
	}
}

// trackerFor returns a tracker of a text's own walk with the format of a
// log stamped as stampedLog's lines are.
func trackerFor(t *testing.T, lookback int, mode TimeMode) timeTracker {
	t.Helper()
	head := stampedLog(10, 100)
	src, err := detectTimes(strings.NewReader(head), int64(len(head)), classify(t, writeFile(t, "head.log", []byte(head)).Path()).Kind(), 0, lookback)
	if err != nil || src == nil {
		t.Fatalf("no timestamp format: %v, %v", src, err)
	}
	return newTimeTracker(src, mode)
}

// The current line asked for before the previous one, the previous line
// after a stamped current one, an empty line, a line pending before the
// first stamp, and a line too far past one: the same answers in both
// modes, and from a replay that starts with a stamp.
func TestTimeTracker_TheSameAnswersInBothModes(t *testing.T) {
	text := []string{
		"    before any stamp", "", "2026-03-02T10:00:01.000Z one", "    a", "", "2026-03-02T10:00:02.000Z two",
		"    " + strings.Repeat("b", 60), "    c", "\r", "    d", "2026-03-02T10:00:03.000Z three\r",
	}
	// The answers of a tracker at each line: the line's own time, then the
	// time of the line before it, then the last stamp.
	answers := func(tr *timeTracker) []string {
		var out []string
		start, prev := int64(100), int64(100)
		for _, view := range text {
			l := &line{view: []byte(view), length: int64(len(view)), start: start, next: start + int64(len(view)) + 1}
			tr.observe(l)
			out = append(out, fmt.Sprintf("at %+v, previous %+v", tr.at(start), tr.atPrevious(prev)))
			prev, start = start, l.next
		}
		return out
	}
	carried := stampRef{ms: 7, start: 70, off: 60, ok: true}
	for _, lookback := range []int{0, 40, 70, 1 << 20} {
		every, lazy := trackerFor(t, lookback, TimesEveryLine), trackerFor(t, lookback, TimesOnDemand)
		if want, got := answers(&every), answers(&lazy); !reflect.DeepEqual(want, got) {
			t.Errorf("lookback %d, a chunk's walk:\nevery line %v\non demand  %v", lookback, want, got)
		}
		for _, carry := range []stampRef{carried, {}} {
			everyReplay, lazyReplay := newReplayTracker(every.src, TimesEveryLine, carry), newReplayTracker(every.src, TimesOnDemand, carry)
			if want, got := answers(everyReplay), answers(lazyReplay); !reflect.DeepEqual(want, got) {
				t.Errorf("lookback %d, a replay after %+v:\nevery line %v\non demand  %v", lookback, carry, want, got)
			}
		}
	}
}
