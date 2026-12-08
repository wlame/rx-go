package main

// START and END in the condition of `rx --rule=…`, through the built
// binary: the distances from the start and to the end of a file in lines,
// bytes and time, for every storage, with an index and without one.

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/testutil/seekablefile"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// timedRun starts at 09:00 and ends at 10:25; the second failure comes 75
// minutes after the start and 10 minutes before the end.
const timedRun = "2026-03-02 09:00:00 INFO start\n" +
	"2026-03-02 09:30:00 job failed: id=1\n" +
	"2026-03-02 10:15:00 job failed: id=2\n" +
	"2026-03-02 10:20:00 job retried: id=2\n" +
	"2026-03-02 10:25:00 INFO done\n"

// tracebackAfter is before lines of `LINE n ok`, then a Python traceback
// (a block of four lines), then one more line.
func tracebackAfter(before int) string {
	var text strings.Builder
	for n := 1; n <= before; n++ {
		fmt.Fprintf(&text, "LINE %d ok\n", n)
	}
	text.WriteString("Traceback (most recent call last):\n" +
		"  File \"/srv/app/worker.py\", line 41, in handle\n" +
		"    total = parse(payload)\n" +
		"ValueError: invalid literal for int() with base 10: 'x'\n" +
		"LINE end ok\n")
	return text.String()
}

func newMarkerHost(t *testing.T) *ruleHost {
	t.Helper()
	return newRuleHost(t, map[string]string{"timed.log": timedRun, "worker.log": tracebackAfter(50)})
}

// Distances from START and to END, with the exit code each gives and the
// line of the first term bound.
func TestTraceRuleMarkers_Distances(t *testing.T) {
	h := newMarkerHost(t)
	for _, tc := range []struct {
		rule, file string
		line       int64 // of the first bound term; 0 for no match
	}{
		// The traceback starts on line 51, which is 50 lines from START:
		// the first 50 lines are ..49.
		{"[START, ..50, python-traceback]", "worker.log", 51},
		{"[START, ..49, python-traceback]", "worker.log", 0},
		// The retry is on the line before the last, which is 30 bytes long.
		{"[job-retried, 1..1, END]", "timed.log", 4},
		{"[job-retried, 0, END]", "timed.log", 0},
		{"[job-retried, 30B.., END]", "timed.log", 4},
		{"[job-retried, 31B.., END]", "timed.log", 0},
		{"[job-failed, 100MB.., END]", "timed.log", 0},
		{"[START, 1h.., job-failed]", "timed.log", 3},
		{"[START, 76m.., job-failed]", "timed.log", 0},
		{"[START, 1h.., job-failed, ..10m, END]", "timed.log", 3},
		{"[START, 1h.., job-failed, ..9m, END]", "timed.log", 0},
		{"[START, job-failed, END, 85m..]", "timed.log", 2},
		{"[START, job-failed, END, 86m..]", "timed.log", 0},
	} {
		code := 0
		if tc.line == 0 {
			code = 8
		}
		resp := h.json(code, "--rule="+tc.rule, "srv/"+tc.file)
		var got int64
		if matches := resp.RuleResults[0].Matches; len(matches) == 1 {
			got = matches[0].Terms[0].StartLine
			// A marker is no finding: the terms keep their numbers.
			if len(matches[0].Terms) != 1 || matches[0].Terms[0].Term != 1 {
				t.Errorf("%s: terms %+v, want the one signature term", tc.rule, matches[0].Terms)
			}
		}
		if got != tc.line {
			t.Errorf("%s binds line %d, want %d", tc.rule, got, tc.line)
		}
	}
}

// The human block of a marker rule: the canonical condition and the bound
// terms, without a line for a marker.
func TestTraceRuleMarkers_HumanOutput(t *testing.T) {
	h := newMarkerHost(t)
	want := fmt.Sprintf("Rule 'SEQUENCE(START, 1h.., job-failed)': 1 of 1 file\n\nsrv/timed.log  yes\n"+
		"  1  job-failed  line 3  offset %d  2026-03-02 10:15:00\n", strings.Index(timedRun, "2026-03-02 10:15:00"))
	if block := ruleBlock(t, h.run("--rule=[START, 1h.., job-failed]", "srv/timed.log")); block != want {
		t.Errorf("%s\nwant\n%s", block, want)
	}
	block := ruleBlock(t, h.run("--rule=[START, ..50, python-traceback]", "srv/worker.log"))
	if !strings.Contains(block, "\nsrv/worker.log  yes\n  1  python-traceback  lines 51-54  offset ") {
		t.Errorf("a block of lines:\n%s", block)
	}
}

// The last byte of a text without a final line break is its end.
func TestTraceRuleMarkers_ATextWithoutAFinalLineBreak(t *testing.T) {
	h := newRuleHost(t, map[string]string{
		"cut.log": "LINE 1 ok\nLINE 2 job failed: id=3", "whole.log": "LINE 1 ok\nLINE 2 job failed: id=3\n"})
	for _, file := range []string{"srv/cut.log", "srv/whole.log"} {
		for _, rule := range []string{"[job-failed, 0B, END]", "[job-failed, 0, END]"} {
			h.json(0, "--rule="+rule, file)
		}
	}
}

// A marker out of its place is refused before any file is read.
func TestTraceRuleMarkers_Refusals(t *testing.T) {
	h := newMarkerHost(t)
	const (
		start = "START marks the start of the file and stands only first in SEQUENCE, as [START, ..1h, a]"
		end   = "END marks the end of the file and stands only last in SEQUENCE, as [a, 100MB.., END]"
	)
	for rule, sentence := range map[string]string{
		"[job-failed, START]":           start,
		"START":                         start,
		"{END, job-failed, 5}":          end,
		"[START, END]":                  "SEQUENCE needs a signature term besides START and END, as [START, ..1h, a]",
		"NOT [START, ..10, job-failed]": "the condition is true for a file with no findings at all",
	} {
		got := h.run("--rule="+rule, "srv/missing.log")
		if got.code != 2 || !strings.HasPrefix(got.stderr, "Error: --rule="+rule+": "+sentence) {
			t.Errorf("%s: exit %d\n%s", rule, got.code, got.stderr)
		}
	}
}

// Plain, gzip and seekable zstd copies give one answer with an index and
// without one. Only a gzip copy without an index has no last time, which
// is that file's error; --no-index reads around an index there is.
func TestTraceRuleMarkers_EveryStorage(t *testing.T) {
	h := newMarkerHost(t)
	h.write("timed.log.gz", gzipped(t, []byte(timedRun)))
	seekablefile.Write(t, filepath.Join(h.dir, "srv", "timed.log.zst"), seekablefile.SplitEvery([]byte(timedRun), 40))
	copies := []string{"srv/timed.log", "srv/timed.log.gz", "srv/timed.log.zst"}
	const lineAndByte, fromStart, toEnd = "[START, ..2, job-failed, ..1, job-retried, 30B.., END]",
		"[START, 1h.., job-failed]", "[job-failed, ..10m, END]"
	want := map[string][]rxtypes.RuleResult{}
	for _, rule := range []string{lineAndByte, fromStart, toEnd} {
		want[rule] = h.json(0, "--rule="+rule, copies[0]).RuleResults
	}
	requireCopies := func(when string, rule string, files ...string) {
		t.Helper()
		for _, file := range files {
			if got := h.json(0, "--rule="+rule, file).RuleResults; !reflect.DeepEqual(got, want[rule]) {
				t.Errorf("%s, %s over %s: %+v\nwant %+v", when, rule, file, got, want[rule])
			}
		}
	}
	requireNoLastTime := func(args ...string) {
		t.Helper()
		resp := h.json(1, append([]string{"--rule=" + toEnd, copies[1]}, args...)...)
		if e := resp.RuleResults[0].Error; e == nil || e.Code != "no_last_time" ||
			!strings.Contains(e.Message, "rx index --threshold=0 FILE builds one") {
			t.Errorf("a gzip copy %v: %+v", args, resp.RuleResults[0])
		}
	}
	requireCopies("without an index", lineAndByte, copies...)
	requireCopies("without an index", fromStart, copies...)
	requireCopies("without an index", toEnd, copies[0], copies[2])
	requireNoLastTime()
	if block := ruleBlock(t, h.run("--rule="+toEnd, copies[1])); !strings.Contains(block,
		"\nsrv/timed.log.gz  error: the rule compares times up to END, and the file's last time is not known without an index: "+
			"rx index --threshold=0 FILE builds one\n") {
		t.Errorf("the human output of the gzip copy:\n%s", block)
	}
	for _, file := range copies {
		if got := h.run("index", "--threshold=0", file); got.code != 0 {
			t.Fatalf("rx index %s: %s", file, got.stderr)
		}
	}
	for rule := range want {
		requireCopies("with an index", rule, copies...)
	}
	requireNoLastTime("--no-index")
}

// A file whose last stamped line lies further back from its end than rx
// reads has no last time until it is indexed.
func TestTraceRuleMarkers_ALastTimeOutOfReach(t *testing.T) {
	h := newRuleHost(t, nil)
	head := strings.Repeat("2026-03-02 09:00:00 job failed: id=1\n", 100)
	filler := strings.Repeat(strings.Repeat("x", 127)+"\n", 8*17*1024) // 17 MiB
	h.write("far.log", []byte(head+filler))
	const rule = "--rule=[job-failed, ..1h, END]"
	requireOutcomes(t, "without an index", h.json(1, rule, "srv/far.log"),
		"SEQUENCE(job-failed, ..1h, END) srv/far.log no_last_time")
	if got := h.run("index", "--threshold=0", "srv/far.log"); got.code != 0 {
		t.Fatal(got.stderr)
	}
	requireOutcomes(t, "with an index", h.json(0, rule, "srv/far.log"),
		"SEQUENCE(job-failed, ..1h, END) srv/far.log yes 1:job-failed:1")
}

// Cold and warm answers are equal, a warm run writes nothing, and no run
// builds an index.
func TestTraceRuleMarkers_ColdAndWarm(t *testing.T) {
	h := newMarkerHost(t)
	rules := []string{"[START, ..2, job-failed]", "[job-failed, ..2, END]", "[START, 1h.., job-failed, ..10m, END]"}
	var cold []rxtypes.RuleResult
	for _, rule := range rules {
		cold = append(cold, h.json(0, "--rule="+rule, "srv/timed.log").RuleResults...)
	}
	written := cacheFiles(t, h.cache)
	var warm []rxtypes.RuleResult
	for _, rule := range rules {
		warm = append(warm, h.json(0, "--rule="+rule, "srv/timed.log").RuleResults...)
	}
	if !reflect.DeepEqual(cold, warm) || !reflect.DeepEqual(cacheFiles(t, h.cache), written) {
		t.Errorf("warm runs differ, or wrote to the cache:\n%+v\n%+v", cold, warm)
	}
	for path := range written {
		if slices.Contains(strings.Split(path, string(filepath.Separator)), "indexes") {
			t.Errorf("a rule built the index %s", path)
		}
	}
}

// END moves with a file that grows.
func TestTraceRuleMarkers_AFileThatGrows(t *testing.T) {
	h := newRuleHost(t, map[string]string{"grow.log": "2026-03-02 09:00:00 job failed: id=1\n"})
	h.json(0, "--rule=[job-failed, 0, END]", "srv/grow.log")
	h.json(0, "--rule=[job-failed, ..10s, END]", "srv/grow.log")
	f, err := os.OpenFile(filepath.Join(h.dir, "srv", "grow.log"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("2026-03-02 09:01:00 INFO later\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	h.json(8, "--rule=[job-failed, 0, END]", "srv/grow.log")
	h.json(0, "--rule=[job-failed, 1..1, END]", "srv/grow.log")
	h.json(8, "--rule=[job-failed, ..10s, END]", "srv/grow.log")
	h.json(0, "--rule=[job-failed, 1m.., END]", "srv/grow.log")
}
