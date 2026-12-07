package main

import (
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// The server reads the times of findings and scans the whole default set,
// and every findings command it writes ends with --time, so the command
// gives from a terminal what the server gave. The server and a terminal
// share one findings cache: the server completes entries a terminal wrote
// without times, without a new scan, and its own entries answer a terminal
// without --time with no time.

// everyLineIDs are the built-in signatures whose measure needs every
// line's time, sorted: a terminal runs them in the default set only with
// --time, the server always.
var everyLineIDs = []string{"log-burst", "time-backwards", "time-gap", "unprefixed-run"}

// eventfulLog is an invented log stamped every second that holds what
// each of everyLineIDs looks for: a burst of 400 lines in two seconds, a
// line a minute before its neighbor, a dump of eight unstamped lines and a
// silence of twenty minutes; and error lines.
func eventfulLog() string {
	var b strings.Builder
	clock := time.Date(2026, 3, 2, 9, 0, 0, 0, time.UTC)
	n := 0
	line := func(at time.Time, text string) {
		n++
		fmt.Fprintf(&b, "%s %s n=%d\n", at.Format(time.DateTime), text, n)
	}
	steady := func(lines, errorEvery int) {
		for i := range lines {
			text := "INFO request served"
			if errorEvery > 0 && i%errorEvery == 0 {
				text = "ERROR request failed code=500"
			}
			line(clock, text)
			clock = clock.Add(time.Second)
		}
	}
	steady(600, 97)
	for i := range 400 {
		line(clock.Add(time.Duration(i/200)*time.Second), "INFO retry queued")
	}
	clock = clock.Add(2 * time.Second)
	steady(300, 0)
	line(clock.Add(-time.Minute), "WARN clock adjusted")
	line(clock, "ERROR worker crashed")
	for k := range 8 {
		fmt.Fprintf(&b, "    at frame_%d (worker.c:%d)\n", k, 100+k)
	}
	steady(200, 0)
	clock = clock.Add(20 * time.Minute)
	steady(300, 101)
	return b.String()
}

// eventfulFixture is the router fixture with eventfulLog at app.log, the
// path it returns, and a second stamped log at sub/other.log.
func eventfulFixture(t *testing.T) (routerFixture, string) {
	t.Helper()
	f := startRouterFixture(t)
	other := filepath.Join(f.root, "sub", "other.log")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, text := range map[string]string{f.logPath: eventfulLog(), other: "2026-03-02 09:00:00 ERROR elsewhere\n"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return f, f.logPath
}

// scanTask posts a findings scan of path with the default set and returns
// the task's last status.
func (f routerFixture) scanTask(t *testing.T, path string) map[string]any {
	t.Helper()
	return f.runTaskStatus(t, "/v1/findings", map[string]any{"path": path, "signatures": "default"})
}

// text is a member of an answer that must be a string.
func text(t *testing.T, answer map[string]any, member string) string {
	t.Helper()
	value, ok := answer[member].(string)
	if !ok {
		t.Fatalf("%s is %v, want a string", member, answer[member])
	}
	return value
}

// list is a member of an answer that must be an array.
func list(t *testing.T, answer map[string]any, member string) []any {
	t.Helper()
	value, ok := answer[member].([]any)
	if !ok {
		t.Fatalf("%s is %v, want an array", member, answer[member])
	}
	return value
}

// findingLines are the findings of a findings list or of a trace answer,
// each written with the members both carry, sorted.
func findingLines(t *testing.T, answer map[string]any) []string {
	t.Helper()
	var lines []string
	for _, item := range list(t, answer, "findings") {
		f := item.(map[string]any)
		var b strings.Builder
		for _, member := range []string{"signature", "start_line", "end_line", "start_offset", "end_offset", "time_ms", "excerpt"} {
			fmt.Fprintf(&b, "%s=%v ", member, f[member])
		}
		lines = append(lines, b.String())
	}
	if len(lines) == 0 {
		t.Fatal("no finding")
	}
	slices.Sort(lines)
	return lines
}

// foundCounts are the findings of each signature that found something,
// from the counts of a findings answer or of a file of `rx scan --json`.
func foundCounts(answer map[string]any) map[string]float64 {
	counts := map[string]float64{}
	for id, value := range answer["counts"].(map[string]any) {
		n, plain := value.(float64)
		if !plain {
			n = value.(map[string]any)["count"].(float64)
		}
		if n > 0 {
			counts[id] = n
		}
	}
	return counts
}

// entryFiles are the stats of the entry files of app.log in the fixture's
// findings cache, by signature id. A write renames a new file into place,
// so an entry written again is another file (os.SameFile).
func (f routerFixture) entryFiles(t *testing.T) map[string]os.FileInfo {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(f.cacheDir, "rx", "findings", "*app.log*", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]os.FileInfo{}
	for _, path := range paths {
		name := filepath.Base(path)
		// The meta files belong to the directory, not to one signature: a
		// scan writes them again.
		if strings.HasPrefix(name, "meta.") {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		files[strings.TrimSuffix(name, ".json")] = info
	}
	if len(files) == 0 {
		t.Fatalf("no findings entry of app.log under %s", f.cacheDir)
	}
	return files
}

// A server scan runs the four every-line signatures, gives every finding
// its time and is full, and its commands give that from a terminal: the
// task's rx scan in an empty cache finds the same and in the server's
// cache finds it current, and the rx trace of the result and of the list
// prints the same findings from both.
func TestServerFindings_TheCommandsOfAFileScanGiveItFromATerminal(t *testing.T) {
	f, log := eventfulFixture(t)
	task := f.scanTask(t, log)
	result := task["result"].(map[string]any)
	counts := foundCounts(result)
	if result["state"] != "full" || len(list(t, result, "missing")) != 0 {
		t.Fatalf("state %v, missing %v", result["state"], result["missing"])
	}
	for _, id := range everyLineIDs {
		if counts[id] == 0 {
			t.Errorf("the server found no %s: %v", id, counts)
		}
	}
	if got, want := text(t, task, "cli_command"), "rx scan "+log+" --signatures=default --time"; got != want {
		t.Fatalf("the task's command is %q, want %q", got, want)
	}
	words := requireRunnableCommand(t, text(t, task, "cli_command"))
	fresh := list(t, f.runRenderedFresh(t, text(t, task, "cli_command")), "files")[0].(map[string]any)
	if fresh["state"] != "full" || !maps.Equal(foundCounts(fresh), counts) {
		t.Errorf("rx scan in an empty cache: state %v, counts %v; the server's %v", fresh["state"], foundCounts(fresh), counts)
	}
	if again := list(t, f.runRenderedJSON(t, words), "files")[0].(map[string]any); again["outcome"] != "current" {
		t.Errorf("rx scan in the server's cache: %v, want current", again["outcome"])
	}

	listed := f.get(t, "/v1/findings", url.Values{"path": {log}})
	narrowed := f.get(t, "/v1/findings", url.Values{"path": {log}, "signature": {"time-gap"}})
	for _, tc := range []struct {
		answer    map[string]any
		selection string
	}{{result, "default"}, {listed, "default"}, {narrowed, "time-gap"}} {
		command := text(t, tc.answer, "cli_command")
		if want := "rx trace " + log + " --signatures=" + tc.selection + " --time"; command != want {
			t.Errorf("command %q, want %q", command, want)
		}
		want := findingLines(t, tc.answer)
		if slices.ContainsFunc(want, func(line string) bool { return strings.Contains(line, "time_ms=<nil>") }) {
			t.Errorf("the server gives a finding no time: %v", want)
		}
		for cache, printed := range map[string]map[string]any{
			"an empty cache": f.runRenderedFresh(t, command), "the server's cache": f.runRenderedJSON(t, requireRunnableCommand(t, command)),
		} {
			if got := findingLines(t, printed); !slices.Equal(got, want) {
				t.Errorf("%s in %s:\n%v\nthe server:\n%v", command, cache, got, want)
			}
		}
	}
}

// The command of a directory's scan task scans every file into the state
// and the counts the server's findings list gives.
func TestServerFindings_TheCommandOfADirectoryScanGivesItFromATerminal(t *testing.T) {
	f, _ := eventfulFixture(t)
	command := text(t, f.scanTask(t, f.root), "cli_command")
	if want := "rx scan " + f.root + " --recursive --signatures=default --time"; command != want {
		t.Fatalf("command %q, want %q", command, want)
	}
	files := list(t, f.runRenderedFresh(t, command), "files")
	if len(files) != 2 {
		t.Fatalf("%d files scanned, want 2", len(files))
	}
	for _, item := range files {
		file := item.(map[string]any)
		listed := f.get(t, "/v1/findings", url.Values{"path": {text(t, file, "path")}})
		if listed["state"] != "full" || file["state"] != "full" || !maps.Equal(foundCounts(file), foundCounts(listed)) {
			t.Errorf("%v: a terminal %v %v, the server %v %v", file["path"], file["state"], foundCounts(file), listed["state"], foundCounts(listed))
		}
	}
}

// The command of a trace with signatures, and of a trace with times, gives
// the server's answer. One case it does not repeat exactly: for a pattern
// beside signatures without time=true, the terminal's matches carry their
// times as well, and every other member is equal.
func TestServerFindings_TheCommandOfATraceWithSignaturesGivesItsAnswer(t *testing.T) {
	f, log := eventfulFixture(t)
	for _, tc := range []struct {
		query url.Values
		exact bool
	}{
		{url.Values{"signatures": {"default"}}, true},
		{url.Values{"signatures": {"default"}, "regexp": {"crashed"}, "time": {"true"}}, true},
		{url.Values{"regexp": {"crashed", "frame_"}, "time": {"true"}}, true},
		{url.Values{"signatures": {"default"}, "regexp": {"crashed"}}, false},
	} {
		tc.query.Set("path", log)
		answer := f.get(t, "/v1/trace", tc.query)
		command := text(t, answer, "cli_command")
		if !strings.HasSuffix(command, " --time") {
			t.Errorf("command %q does not end with --time", command)
		}
		printed := f.runRenderedFresh(t, command)
		if matches := list(t, printed, "matches"); !tc.exact {
			if len(matches) == 0 {
				t.Fatalf("%v: no match", tc.query)
			}
			for _, item := range matches {
				match := item.(map[string]any)
				if match["time_ms"] == nil {
					t.Errorf("%v: the terminal's match has no time: %v", tc.query, match)
				}
				delete(match, "time_ms")
			}
		}
		requireSameAnswer(t, answer, printed)
	}
}

// A file a terminal scanned without --time is partial on the server, the
// four every-line signatures missing. The findings the cache holds get
// their times from the file on the first read, so the timeline works at
// once, and a second read writes nothing. A server scan then scans the
// four alone.
func TestServerFindings_AScanWithoutTimesIsCompletedByTheServer(t *testing.T) {
	f, log := eventfulFixture(t)
	scanned := f.runRenderedJSON(t, []string{"scan", log})
	if state := list(t, scanned, "files")[0].(map[string]any)["state"]; state != "partial" {
		t.Fatalf("rx scan without --time: state %v, want partial", state)
	}
	written := f.entryFiles(t)

	listed := f.get(t, "/v1/findings", url.Values{"path": {log}, "ticks": {"120"}})
	var missing []string
	for _, id := range list(t, listed, "missing") {
		missing = append(missing, id.(string))
	}
	slices.Sort(missing)
	if listed["state"] != "partial" || !slices.Equal(missing, everyLineIDs) {
		t.Errorf("state %v, missing %v; want partial, %v", listed["state"], missing, everyLineIDs)
	}
	for _, line := range findingLines(t, listed) {
		if strings.Contains(line, "time_ms=<nil>") {
			t.Errorf("a finding without a time: %s", line)
		}
	}
	if ticks := listed["ticks"].(map[string]any); len(list(t, ticks, "columns")) == 0 {
		t.Errorf("no tick: %v", ticks)
	}
	filled := f.entryFiles(t)
	requireEntries(t, "the first read", filled, written, false)
	if again := f.get(t, "/v1/findings", url.Values{"path": {log}}); !slices.Equal(findingLines(t, again), findingLines(t, listed)) {
		t.Error("the second read gives other findings")
	}
	requireEntries(t, "the second read", f.entryFiles(t), filled, true)

	if state := f.scanTask(t, log)["result"].(map[string]any)["state"]; state != "full" {
		t.Errorf("after the server's scan: state %v, want full", state)
	}
	full := f.entryFiles(t)
	var added []string
	for id := range full {
		if filled[id] == nil {
			added = append(added, id)
		}
	}
	slices.Sort(added)
	if !slices.Equal(added, everyLineIDs) {
		t.Errorf("the server's scan wrote new entries for %v, want %v", added, everyLineIDs)
	}
	for id := range filled {
		if !os.SameFile(full[id], filled[id]) {
			t.Errorf("the server's scan wrote the entry of %s again", id)
		}
	}
}

// requireEntries fails the test unless got holds the entries of before,
// each the same file (same) or each written again.
func requireEntries(t *testing.T, name string, got, before map[string]os.FileInfo, same bool) {
	t.Helper()
	if len(got) != len(before) {
		t.Errorf("%s: %d entries, want %d", name, len(got), len(before))
	}
	for id, info := range before {
		if got[id] == nil || os.SameFile(got[id], info) != same {
			t.Errorf("%s: the entry of %s is the same file: %v, want %v", name, id, !same, same)
		}
	}
}

// A terminal without --time reads the entries the server wrote, writes
// none, and prints no time; its default set leaves out the four every-line
// signatures.
func TestServerFindings_ATerminalWithoutTimeReadsTheServersEntries(t *testing.T) {
	f, log := eventfulFixture(t)
	result := f.scanTask(t, log)["result"].(map[string]any)
	before := f.entryFiles(t)
	printed := f.runRenderedJSON(t, []string{"trace", "--signatures", log})

	var want []any
	for _, item := range list(t, result, "findings") {
		finding := maps.Clone(item.(map[string]any))
		if slices.Contains(everyLineIDs, finding["signature"].(string)) {
			continue
		}
		finding["time_ms"] = nil
		want = append(want, finding)
	}
	if got := findingLines(t, printed); !slices.Equal(got, findingLines(t, map[string]any{"findings": want})) {
		t.Errorf("findings %v, want the server's without times and without %v", got, everyLineIDs)
	}
	for _, id := range everyLineIDs {
		if _, selected := printed["signatures"].(map[string]any)[id]; selected {
			t.Errorf("the default set without --time holds %s", id)
		}
	}
	after := f.entryFiles(t)
	if !reflect.DeepEqual(slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(before))) {
		t.Errorf("the entries changed: %v, before %v", after, before)
	}
	requireEntries(t, "a terminal's read", after, before, true)
}
