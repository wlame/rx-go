package clicommand

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/testutil/compressedcopy"
	"github.com/wlame/rx-go/internal/testutil/journalfixture"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// needleLog is an invented log of about a mebibyte, so that a search of
// the plain file writes a trace-cache entry: NEEDLE on stamped lines, on
// unstamped lines below one, and on unstamped lines more than a kibibyte
// below one.
func needleLog() string {
	var b strings.Builder
	for i := range 9_000 {
		word := "served"
		if i%50 == 7 {
			word = "NEEDLE"
		}
		fmt.Fprintf(&b, "2026-03-02 09:%02d:%02d.%03d INFO request %d %s %016x\n", i/60%60, i%60, i%4*250, i, word, uint64(i)*0x9E3779B97F4A7C15)
		if i%100 == 8 {
			b.WriteString("    at frame NEEDLE\n")
			for j := range 30 {
				fmt.Fprintf(&b, "    at frame %d of a deep call without a stamp\n", j)
			}
			b.WriteString("    at frame NEEDLE far below\n")
		}
	}
	b.WriteString(strings.Repeat("2026-03-02 12:00:00 INFO a line that fills the log up to its size\n", 4_000))
	return b.String()
}

// needleSignature is a user signature whose findings are the lines a
// search for NEEDLE matches.
const needleSignature = "signatures:\n" +
	"  - id: needle\n    name: Needle\n    description: A needle.\n    group: structure\n    level: low\n    regex: 'NEEDLE'\n" +
	"    examples:\n      match: [\"NEEDLE\"]\n      no_match: [\"nothing\"]\n"

// shownTime is a time of the wire as text, "null" for none.
func shownTime(ms *int64) string {
	if ms == nil {
		return "null"
	}
	return fmt.Sprint(*ms)
}

// timesOfMatches is the time of each match of resp by its line number;
// every match must carry the member.
func timesOfMatches(t *testing.T, resp rxtypes.TraceResponse) map[int]string {
	t.Helper()
	times := map[int]string{}
	for _, m := range resp.Matches {
		if !m.TimeMS.Asked {
			t.Fatalf("the match on line %d has no time_ms", m.AbsoluteLineNumber)
		}
		times[m.AbsoluteLineNumber] = shownTime(m.TimeMS.MS)
	}
	return times
}

// timesOfSamples is what `rx samples FILE --lines=N --context=0` gives
// each line of lines as its line_timestamps.
func timesOfSamples(t *testing.T, path string, lines []int) map[int]string {
	t.Helper()
	queries := make([]string, len(lines))
	for i, n := range lines {
		queries[i] = fmt.Sprint(n)
	}
	var out bytes.Buffer
	if err := runSamples(&out, samplesParams{path: path, lines: queries, ctxLines: 0, jsonOutput: true}); err != nil {
		t.Fatal(err)
	}
	var answer rxtypes.SamplesResponse
	if err := json.Unmarshal(out.Bytes(), &answer); err != nil {
		t.Fatal(err)
	}
	times := map[int]string{}
	for i, n := range lines {
		// A file without a timestamp format has no line_timestamps.
		stamps := answer.LineTimestamps[queries[i]]
		if len(stamps) == 0 {
			times[n] = "null"
			continue
		}
		times[n] = shownTime(stamps[0])
	}
	return times
}

// A match's time is the value `rx samples` gives its line and the time of
// a finding on the line: for a plain file, streams, a seekable copy and a
// journal, with and without a log zone, cold, from the trace cache, and
// after `rx index`; the matches a cap keeps included.
func TestTraceMatchTimes_AreThoseOfSamplesAndFindings(t *testing.T) {
	withBuiltinSignatures(t)
	t.Setenv("RX_SIGNATURES_PATH", filepath.Dir(writeText(t, t.TempDir(), "needle.yml", needleSignature)))
	t.Setenv("RX_TIMESTAMP_LOOKBACK_KB", "1")
	t.Setenv("RX_LARGE_FILE_MB", "1")
	t.Setenv("RX_TRACE_CACHE_MIN_SCAN_MS", "0")
	dir := t.TempDir()
	text := needleLog()
	type stored struct{ path, pattern string }
	files := map[string]stored{
		"plain":       {writeText(t, dir, "app.log", text), "NEEDLE"},
		"no stamps":   {writeText(t, dir, "notes.txt", "NEEDLE one\nnothing\nNEEDLE two\n"), "NEEDLE"},
		"own journal": {journalfixture.Journal(t, "stamps-zstd-compact"), `:0[2-4]\.[0-9]{6}`},
	}
	for _, format := range []string{compressedcopy.Gzip, compressedcopy.Bzip2, compressedcopy.Xz, compressedcopy.Zstd, compressedcopy.SeekableZstd} {
		if data := compressedcopy.Encode(t, format, []byte(text)); data != nil {
			name := strings.ReplaceAll(format, " ", "-")
			files[format] = stored{writeText(t, dir, "app."+name, string(data)), "NEEDLE"}
		}
	}

	for _, zone := range []string{"", "Europe/Berlin"} {
		t.Setenv("RX_LOG_TZ", zone)
		t.Setenv("RX_CACHE_DIR", t.TempDir())
		for name, file := range files {
			t.Run(name+" RX_LOG_TZ="+zone, func(t *testing.T) {
				search := []string{"-e", file.pattern, "--time", file.path}
				cold := timesOfMatches(t, traceSignaturesJSON(t, search...))
				lines := slices.Sorted(maps.Keys(cold))
				if len(lines) == 0 {
					t.Fatal("no match")
				}
				if want := timesOfSamples(t, file.path, lines); !maps.Equal(cold, want) {
					t.Errorf("times %v\nsamples %v", cold, want)
				}
				if warm := timesOfMatches(t, traceSignaturesJSON(t, search...)); !maps.Equal(warm, cold) {
					t.Errorf("the second run gives other times: %v\nfirst %v", warm, cold)
				}
				if file.pattern == "NEEDLE" {
					both := traceSignaturesJSON(t, append([]string{"--signatures=needle"}, search...)...)
					found := map[int]string{}
					for _, f := range both.Findings {
						found[int(f.StartLine)] = shownTime(f.TimeMS)
					}
					if got := timesOfMatches(t, both); !maps.Equal(got, cold) || !maps.Equal(found, cold) {
						t.Errorf("beside findings: times %v, findings %v\nalone %v", got, found, cold)
					}
				}
				capped := timesOfMatches(t, traceSignaturesJSON(t, append([]string{"--max-results=2", "--no-cache"}, search...)...))
				for line, got := range capped {
					if line > 0 && got != cold[line] {
						t.Errorf("under a cap line %d has the time %s, want %s", line, got, cold[line])
					}
				}
				var out bytes.Buffer
				index := NewIndexCommand(&out)
				index.SetArgs([]string{file.path, "--force", "--threshold=0"})
				if err := index.Execute(); err != nil {
					t.Fatalf("rx index: %v", err)
				}
				if indexed := timesOfMatches(t, traceSignaturesJSON(t, append(search, "--no-cache")...)); !maps.Equal(indexed, cold) {
					t.Errorf("after rx index: times %v\nbefore %v", indexed, cold)
				}
			})
		}
	}
}

// The document `rx trace --json` writes while it searches holds time_ms
// last in each match with times, and no such member without: --time=false
// beats RX_TIME=1, and the rest of a match is the same. A plain trace
// writes no cli_command either way.
func TestTraceMatchTimes_TheMemberIsInTheJSONOnlyOnRequest(t *testing.T) {
	withBuiltinSignatures(t)
	log := writeText(t, t.TempDir(), "app.log", "no stamp NEEDLE\n"+stampedLog)
	matches := func(args ...string) string {
		t.Helper()
		out, err := runTraceCmd(t, append([]string{"-e", "boom|NEEDLE", "--json", log}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, `"cli_command": null`) {
			t.Errorf("%v: a plain trace names a command:\n%s", args, out)
		}
		_, rest, _ := strings.Cut(out, `"matches": [`)
		list, _, _ := strings.Cut(rest, "\n  ]")
		return list
	}
	without := matches()
	if strings.Contains(without, "time_ms") || strings.Count(without, `"submatches_truncated": false`) != 3 {
		t.Fatalf("without --time: %s", without)
	}
	with := matches("--time")
	want := []string{"null", "1772442001000", "1772442005000"}
	for _, ms := range want {
		member := "\"submatches_truncated\": false,\n      \"time_ms\": " + ms + "\n    }"
		if !strings.Contains(with, member) {
			t.Errorf("no match ends with time_ms %s:\n%s", ms, with)
		}
		with = strings.Replace(with, ",\n      \"time_ms\": "+ms, "", 1)
	}
	if with != without {
		t.Errorf("but for time_ms the matches differ:\n%s\nwithout times:\n%s", with, without)
	}
	t.Setenv("RX_TIME", "1")
	if got := matches("--time=false"); got != without {
		t.Errorf("--time=false with RX_TIME=1: %s", got)
	}
	if got := matches(); strings.Count(got, `"time_ms": `) != 3 {
		t.Errorf("RX_TIME=1: %s", got)
	}
}

// The human list ends the line of each match with the time of its line,
// as the log writes its clock whatever RX_LOG_TZ is, the milliseconds
// only when they are not zero; a match without a time prints the line it
// prints without --time.
func TestTraceMatchTimes_TheHumanListPrintsTheLogsClock(t *testing.T) {
	withBuiltinSignatures(t)
	t.Setenv("RX_LOG_TZ", "Europe/Berlin")
	dir := t.TempDir()
	log := writeText(t, dir, "app.log", "2026-03-02 09:00:01 ERROR boom\n2026-03-02 09:00:07.250 ERROR boom\n")
	zoned := writeText(t, dir, "zoned.log", "2026-01-15T10:00:05+01:00 ERROR boom\n")
	bare := writeText(t, dir, "notes.txt", "boom\n")
	list := func(args ...string) []string {
		t.Helper()
		out, err := runTraceCmd(t, append([]string{"-e", "boom", "--no-color", log, zoned, bare}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for line := range strings.Lines(out) {
			if strings.Contains(line, "[boom]") {
				got = append(got, strings.TrimPrefix(strings.TrimSuffix(line, "\n"), "  "+dir+string(os.PathSeparator)))
			}
		}
		return got
	}
	want := []string{
		"app.log:1:0 [boom]  2026-03-02 09:00:01",
		"app.log:2:31 [boom]  2026-03-02 09:00:07.250",
		"zoned.log:1:0 [boom]  2026-01-15 10:00:05",
		"notes.txt:1:0 [boom]",
	}
	if got := list("--time"); !slices.Equal(got, want) {
		t.Errorf("with --time: %q\nwant %q", got, want)
	}
	for i, line := range want {
		want[i], _, _ = strings.Cut(line, "  ")
	}
	if got := list(); !slices.Equal(got, want) {
		t.Errorf("without --time: %q\nwant %q", got, want)
	}
}
