package main

// `rx trace --rule=…` and `rx --rule=…` through the built binary: a rule
// id or a condition given on the command line, evaluated on every file
// the paths cover; the human block, the rules and rule_results members of
// --json, the exit codes, the refusals before any file is read, the
// findings cache a changed rule reuses, and the answer's cli_command.
//
// Every signature, rule and log line here is invented.

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/wlame/rx-go/pkg/rxtypes"
)

// ruleSignatures are three signatures of a team and three rules over
// them; the last rule's condition is refused when the file loads.
const ruleSignatures = `groups:
  - name: team
    description: Events of the team.
signatures:
  - id: job-failed
    name: Job failed
    group: team
    description: A job failed.
    regex: 'job failed'
  - id: job-retried
    name: Job retried
    group: team
    description: A job was retried.
    regex: 'job retried'
  - id: invented-token
    name: Invented token
    group: team
    level: high
    description: An invented token.
    redact: true
    regex: 'tok_[a-z]{8}'
rules:
  - id: failed-not-retried
    name: Failed and not retried
    level: high
    description: A job failed and no retry is logged.
    condition: job-failed AND NOT job-retried
  - id: retried-within-a-minute
    name: Retried within a minute
    description: A retry came within a minute of a failure.
    condition: '{job-failed, job-retried, 1m}'
  - id: broken
    name: Broken
    description: A rule whose condition is true for an empty file.
    condition: NOT job-failed
`

// ruleLogs are the logs of srv/, by name.
var ruleLogs = map[string]string{
	// A failure, its retry 35 seconds later, and a second failure.
	"app.log": "2026-03-02 09:00:00 INFO start\n" +
		"2026-03-02 09:00:05 job failed: id=7\n" +
		"2026-03-02 09:00:40 job retried: id=7\n" +
		"2026-03-02 09:30:00 job failed: id=8\n",
	// Two failures and no retry.
	"failed.log": "2026-03-02 10:00:00 INFO start\n" +
		"2026-03-02 10:00:02 job failed: id=9\n" +
		"2026-03-02 10:00:03 job failed: id=10\n",
	// A failure and its retry, without a timestamp.
	"notes.txt": "LINE 1 job failed: id=1\nLINE 2 job retried: id=1\n",
	// Nothing the signatures find.
	"quiet.log": "2026-03-02 11:00:00 INFO nothing to see\n",
}

// ruleHost is a directory with a signature file and the logs of srv/ (a
// name no command has, so `rx srv` is a search), and a cache of its own.
type ruleHost struct {
	t               *testing.T
	dir, signatures string
	cache           string
}

// ran is what one run of the binary gave.
type ran struct {
	code           int
	stdout, stderr string
}

func newRuleHost(t *testing.T, logs map[string]string) *ruleHost {
	t.Helper()
	h := &ruleHost{t: t, dir: t.TempDir(), signatures: writeSignatureDir(t, ruleSignatures), cache: t.TempDir()}
	if err := os.Mkdir(filepath.Join(h.dir, "srv"), 0o750); err != nil {
		t.Fatal(err)
	}
	for name, text := range logs {
		h.write(name, []byte(text))
	}
	return h
}

// write writes srv/<name>.
func (h *ruleHost) write(name string, body []byte) {
	h.t.Helper()
	if err := os.WriteFile(filepath.Join(h.dir, "srv", name), body, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

// run is `rx args…` in the host's directory, with its cache.
func (h *ruleHost) run(args ...string) ran {
	h.t.Helper()
	return h.runWith(nil, "", args...)
}

// runWith is run with the variables env and stdin.
func (h *ruleHost) runWith(env []string, stdin string, args ...string) ran {
	h.t.Helper()
	settings := append(signatureEnv(h.signatures), "RX_CACHE_DIR="+h.cache, "RX_MASK_SECRETS=", "RX_TIME=", "RX_LOG_TZ=")
	cmd := rxCommand(h.t, append(settings, env...), args...)
	cmd.Dir = h.dir
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// Run fails for every exit code but 0; the code is what the tests
	// look at, and -1 (the process did not run) matches none of them.
	_ = cmd.Run()
	return ran{cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()}
}

// json is `rx args… --json`, its exit code checked, decoded.
func (h *ruleHost) json(code int, args ...string) rxtypes.TraceResponse {
	h.t.Helper()
	return h.decode(code, h.run(append(args, "--json")...), args)
}

// decode checks the exit code of got and reads its document.
func (h *ruleHost) decode(code int, got ran, args []string) rxtypes.TraceResponse {
	h.t.Helper()
	if got.code != code {
		h.t.Fatalf("rx %q: exit %d, want %d\nstderr: %s", args, got.code, code, got.stderr)
	}
	var resp rxtypes.TraceResponse
	decoder := json.NewDecoder(strings.NewReader(got.stdout))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&resp); err != nil {
		h.t.Fatalf("rx %q: %v\n%s", args, err, got.stdout)
	}
	return resp
}

// outcomes is each rule result as `rule path yes|no|<error code>`, with
// the bound terms of a match as `term:signature:line`.
func outcomes(resp rxtypes.TraceResponse) []string {
	var out []string
	for _, r := range resp.RuleResults {
		answer := "no"
		switch {
		case r.Error != nil:
			answer = r.Error.Code
		case r.Matched:
			answer = "yes"
		}
		line := fmt.Sprintf("%s %s %s", r.Rule, resp.Files[r.File], answer)
		for _, match := range r.Matches {
			for _, term := range match.Terms {
				line += fmt.Sprintf(" %d:%s:%d", term.Term, term.Signature, term.StartLine)
			}
		}
		out = append(out, line)
	}
	return out
}

// requireOutcomes compares outcomes with want.
func requireOutcomes(t *testing.T, label string, resp rxtypes.TraceResponse, want ...string) {
	t.Helper()
	if got := outcomes(resp); !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", label, got, want)
	}
}

// ruleBlock is the human output from its first rule on.
func ruleBlock(t *testing.T, got ran) string {
	t.Helper()
	_, block, found := strings.Cut(got.stdout, "\nRule ")
	if !found {
		t.Fatalf("no rule block (exit %d):\n%s%s", got.code, got.stdout, got.stderr)
	}
	return "Rule " + block
}

// A condition with NOT: the first finding of its term, its place, no
// time without a time distance; and a file with a retry does not match.
func TestTraceRule_ConditionWithNotBindsTheFirstFinding(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	resp := h.json(0, "--rule=job-failed AND NOT job-retried", "srv/failed.log")
	requireOutcomes(t, "failed.log", resp, "job-failed AND NOT job-retried srv/failed.log yes 1:job-failed:2")
	term := resp.RuleResults[0].Matches[0].Terms[0]
	if term.Operand != "job-failed" || term.StartOffset != 31 || term.TimeMS != nil || !resp.RuleResults[0].Complete {
		t.Errorf("term %+v of %+v, want offset 31, no time, complete", term, resp.RuleResults[0])
	}
	got := h.run("--rule=job-failed AND NOT job-retried", "srv/app.log", "--json")
	requireOutcomes(t, "app.log", h.decode(8, got, nil), "job-failed AND NOT job-retried srv/app.log no")
	if !strings.Contains(got.stdout, `"matches": []`) {
		t.Errorf("a file that does not match has matches [], not null:\n%s", got.stdout)
	}
}

// Every refusal comes before any file is read (the path does not exist)
// with exit 2, nothing on stdout and the sentence on stderr.
func TestTraceRule_RefusalsComeBeforeAnyFileIsRead(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	const pure = "the condition is true for a file with no findings at all"
	for _, tc := range []struct {
		args   []string
		stderr string // the whole of it when it ends with a line break, else its start
	}{
		{[]string{"--rule=NOT job-failed"}, "Error: --rule=NOT job-failed: " + pure},
		{[]string{"--rule=job-failed OR NOT job-retried"}, "Error: --rule=job-failed OR NOT job-retried: " + pure},
		{[]string{"--rule=job-failed", "--rule=job-retried", "--rule=1m"},
			"Error: --rule=1m: 1m is a distance: was the condition quoted?\n"},
		{[]string{"--rule=job-failed AND"},
			"Error: --rule=job-failed AND: expected a name, NOT, a bracket or a function, found the end of the condition\n" +
				"  job-failed AND\n                ^\n"},
		{[]string{"--rule=\xff"}, "Error: --rule=\\xff: a condition is UTF-8 text\n"},
		{[]string{"--rule"}, "Error: --rule takes a value: write --rule=ID or --rule='CONDITION'\n"},
		{[]string{"--rule="}, "Error: --rule takes a value: write --rule=ID or --rule='CONDITION'\n"},
		{[]string{"--rule=  "}, "Error: --rule takes a value: write --rule=ID or --rule='CONDITION'\n"},
		{[]string{"--rule", "failed-not-retried"}, "Error: --rule takes a value: write --rule=ID or --rule='CONDITION'\n"},
		{[]string{"--rule=broken"}, "Error: --rule=broken: rule broken was not loaded; " + filepath.Join(h.signatures, "team.yml") + ":"},
		{[]string{"--rule=job-failed", "--signatures=nope"}, `Error: --signatures=nope: unknown signature, group or tag "nope"`},
		{[]string{"--signatures=failed-not-retried"},
			`Error: --signatures=failed-not-retried: "failed-not-retried" is a rule, not a signature, group or tag; ` +
				"write --rule=failed-not-retried\n"},
	} {
		for _, command := range [][]string{nil, {"trace"}} {
			args := append(append(slices.Clone(command), tc.args...), "srv/missing.log")
			got := h.run(args...)
			whole := strings.HasSuffix(tc.stderr, "\n")
			if got.code != 2 || got.stdout != "" || !strings.HasPrefix(got.stderr, tc.stderr) || whole && got.stderr != tc.stderr {
				t.Errorf("rx %q: exit %d\nstdout: %s\nstderr: %s\nwant: %s", args, got.code, got.stdout, got.stderr, tc.stderr)
			}
		}
	}
}

// The value of a condition error is shown printable, its caret lines too.
func TestTraceRule_ARefusedConditionWritesNoControlBytes(t *testing.T) {
	h := newRuleHost(t, nil)
	got := h.run("--rule=job-failed \x1b[31m\r", "srv")
	if got.code != 2 || strings.ContainsAny(got.stderr, "\x1b\r") || strings.Count(got.stderr, "\n") != 3 {
		t.Errorf("exit %d, stderr %q", got.code, got.stderr)
	}
}

// A time rule over a directory evaluates every file: the one without
// timestamps is an error and exit 1, the others are answered and printed.
func TestTraceRule_TimeRuleOverADirectory(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	got := h.run("--rule=retried-within-a-minute", "srv")
	want := "Rule retried-within-a-minute: 1 of 4 files (2 no, 1 error)\n\n" +
		"srv/app.log  yes\n" +
		"  1  job-failed   line 2  offset 31  2026-03-02 09:00:05\n" +
		"  2  job-retried  line 3  offset 68  2026-03-02 09:00:40\n" +
		"srv/notes.txt  error: the file has no timestamps, and the rule compares times\n"
	if block := ruleBlock(t, got); got.code != 1 || block != want {
		t.Errorf("exit %d, want 1\n%s\nwant\n%s", got.code, block, want)
	}

	resp := h.json(1, "--rule=retried-within-a-minute", "srv")
	requireOutcomes(t, "srv", resp,
		"retried-within-a-minute srv/app.log yes 1:job-failed:2 2:job-retried:3",
		"retried-within-a-minute srv/failed.log no",
		"retried-within-a-minute srv/notes.txt no_timestamps",
		"retried-within-a-minute srv/quiet.log no")
	terms := resp.RuleResults[0].Matches[0].Terms
	if terms[0].TimeMS == nil || *terms[0].TimeMS != 1772442005000 || terms[1].TimeMS == nil || *terms[1].TimeMS != 1772442040000 {
		t.Errorf("times of %+v", terms)
	}
	failed := resp.RuleResults[2]
	if !failed.Complete || failed.Matched || failed.Matches == nil || len(failed.Matches) != 0 || failed.UntimedFindings != 0 {
		t.Errorf("a file that was not evaluated: %+v, want complete, no match and empty matches", failed)
	}
	if !strings.HasSuffix(*resp.CLICommand, " --time") {
		t.Errorf("cli_command %q, want --time last: the rule reads times", *resp.CLICommand)
	}
}

// The time printed is the clock the log writes; time_ms is the instant
// read in RX_LOG_TZ, as for a finding.
func TestTraceRule_TimesAreReadInTheLogZone(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	env := []string{"RX_LOG_TZ=Europe/Berlin"}
	args := []string{"--rule=retried-within-a-minute", "--signatures=job-retried", "srv/app.log"}
	resp := h.decode(0, h.runWith(env, "", append(args, "--json")...), args)
	term := resp.RuleResults[0].Matches[0].Terms[1]
	if term.TimeMS == nil || *term.TimeMS != 1772442040000-3_600_000 || *term.TimeMS != *resp.Findings[0].TimeMS {
		t.Errorf("term %+v, finding %+v: want the instant an hour before the UTC one", term, resp.Findings[0])
	}
	if block := ruleBlock(t, h.runWith(env, "", args...)); !strings.Contains(block, "2026-03-02 09:00:40\n") {
		t.Errorf("the written clock is missing:\n%s", block)
	}
}

// Exit 0 when a file matched, 8 when every file was evaluated and none
// did, also when there is no file at all.
func TestTraceRule_ExitZeroAndEight(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	if got := h.run("--rule=failed-not-retried", "srv/failed.log"); got.code != 0 {
		t.Errorf("a match: exit %d, want 0\n%s", got.code, got.stderr)
	}
	none := h.run("--rule=failed-not-retried", "srv/app.log", "srv/quiet.log")
	if none.code != 8 || none.stderr != "" || ruleBlock(t, none) != "Rule failed-not-retried: 0 of 2 files (2 no)\n" {
		t.Errorf("no match: exit %d, want 8\n%s%s", none.code, none.stdout, none.stderr)
	}
	if err := os.Mkdir(filepath.Join(h.dir, "empty"), 0o750); err != nil {
		t.Fatal(err)
	}
	empty := h.run("--rule=failed-not-retried", "empty")
	if empty.code != 8 || ruleBlock(t, empty) != "Rule failed-not-retried: 0 of 0 files\n" {
		t.Errorf("no file: exit %d, want 8\n%s%s", empty.code, empty.stdout, empty.stderr)
	}
	if got := h.run("--rule=failed-not-retried", "empty", "--json"); got.code != 8 || !strings.Contains(got.stdout, `"rule_results": []`) {
		t.Errorf("no file: exit %d, want 8 and an empty rule_results\n%s", got.code, got.stdout)
	}
}

// A file whose scan fails is not_scanned for every rule with the reason
// skip_reasons gives; the other files are evaluated, and the run exits 1
// though one matched.
func TestTraceRule_AFileThatCannotBeScannedIsAnError(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	// A gzip file cut in its middle: its head reads as text, its end does
	// not.
	body := gzipped(t, []byte(strings.Repeat(ruleLogs["failed.log"]+ruleLogs["app.log"], 3000)))
	h.write("cut.log.gz", body[:len(body)/2])
	resp := h.json(1, "--rule=job-failed", "srv/cut.log.gz", "srv/failed.log")
	requireOutcomes(t, "one damaged file", resp, "job-failed srv/cut.log.gz not_scanned", "job-failed srv/failed.log yes 1:job-failed:2")
	if len(resp.SkipReasons) != 1 || resp.RuleResults[0].Error.Message != resp.SkipReasons[0].Reason {
		t.Errorf("message %q, want the reason of %+v", resp.RuleResults[0].Error.Message, resp.SkipReasons)
	}
}

// Words, symbols and short brackets give one canonical form, one key and
// one answer.
func TestTraceRule_SpellingsGiveOneAnswer(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	for _, group := range [][]string{
		{"job-failed AND NOT job-retried", "job-failed & !job-retried", "job-failed ∧ ¬job-retried"},
		{"WITHIN(job-failed, job-retried, 1m)", "{job-failed, job-retried, 1m}", "within(job-failed, job-retried, ..1m)"},
		{"SEQUENCE(job-failed, ..1m, job-retried)", "[job-failed, ..1m, job-retried]"},
	} {
		first := h.json(0, "--rule="+group[0], "srv/app.log", "srv/failed.log")
		for _, spelling := range group[1:] {
			other := h.json(0, "--rule="+spelling, "srv/app.log", "srv/failed.log")
			if !reflect.DeepEqual(other.Rules, first.Rules) || !reflect.DeepEqual(other.RuleResults, first.RuleResults) {
				t.Errorf("%q and %q give other answers", spelling, group[0])
			}
		}
		// Given together they are one rule, evaluated once.
		both := h.json(0, "--rule="+group[0], "--rule="+group[1], "srv/app.log", "srv/failed.log")
		if !reflect.DeepEqual(both.RuleResults, first.RuleResults) {
			t.Errorf("%q given twice: %q", group[0], outcomes(both))
		}
	}
}

// A signature that reached the cap: a no that may change is listed in the
// human output, and complete is false.
func TestTraceRule_OverACappedSignatureIsNotComplete(t *testing.T) {
	h := newRuleHost(t, nil)
	// A hundred failures (the least cap the setting takes), a retry, and
	// one more failure past the cap: only that one follows the retry.
	var text strings.Builder
	for n := 1; n <= 100; n++ {
		fmt.Fprintf(&text, "LINE %d job failed\n", n)
	}
	h.write("capped.log", []byte(text.String()+"LINE 101 job retried\nLINE 102 job failed\n"))
	args := []string{"--rule=[job-retried, job-failed]", "srv/capped.log"}
	cap100 := []string{"RX_FINDINGS_MAX_PER_SIGNATURE=100"}
	resp := h.decode(8, h.runWith(cap100, "", append(args, "--json")...), args)
	if r := resp.RuleResults[0]; r.Matched || r.Complete {
		t.Errorf("%+v, want no match and not complete", r)
	}
	want := "Rule 'SEQUENCE(job-retried, job-failed)': 0 of 1 file (1 no)\n\n" +
		"srv/capped.log  no  (may change: a signature reached the cap of kept findings)\n"
	if block := ruleBlock(t, h.runWith(cap100, "", args...)); block != want {
		t.Errorf("%s\nwant\n%s", block, want)
	}
}

// Findings without a stamped line before them take no part in a time
// distance, and the human output counts them.
func TestTraceRule_CountsFindingsWithoutATime(t *testing.T) {
	h := newRuleHost(t, nil)
	h.write("head.log", []byte("job failed: id=1\njob failed: id=2\n"+ruleLogs["app.log"]))
	args := []string{"--rule={job-failed, job-retried, 1m}", "srv/head.log"}
	if resp := h.json(0, args...); resp.RuleResults[0].UntimedFindings != 2 {
		t.Errorf("%+v, want 2 untimed findings", resp.RuleResults[0])
	}
	if block := ruleBlock(t, h.run(args...)); !strings.Contains(block, "srv/head.log  yes  (2 findings without a time took no part)\n") {
		t.Errorf("no note about the findings without a time:\n%s", block)
	}
}

// cacheFiles is every file below dir with its inode and modification
// time: a run that writes nothing leaves the map as it was.
func cacheFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		files[path] = fmt.Sprint(info.Sys().(*syscall.Stat_t).Ino, info.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// A changed rule over the same signatures reads its findings from the
// cache, writes nothing, and answers as on an empty cache.
func TestTraceRule_AChangedRuleReadsTheCache(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	h.json(0, "--rule=failed-not-retried", "srv")
	written := cacheFiles(t, h.cache)
	if len(written) == 0 {
		t.Fatal("the first run wrote no findings")
	}
	warm := h.json(0, "--rule=job-retried OR job-failed", "srv")
	if now := cacheFiles(t, h.cache); !reflect.DeepEqual(now, written) {
		t.Errorf("the second run changed the cache:\n%v\n%v", written, now)
	}
	h.cache = t.TempDir()
	cold := h.json(0, "--rule=job-retried OR job-failed", "srv")
	if !reflect.DeepEqual(warm.RuleResults, cold.RuleResults) || !reflect.DeepEqual(warm.Rules, cold.Rules) {
		t.Errorf("warm %q\ncold %q", outcomes(warm), outcomes(cold))
	}
}

// Entries written by a run without times are filled in for a time rule,
// which then answers as on an empty cache.
func TestTraceRule_ATimeRuleOverEntriesWithoutTimes(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	h.json(0, "--rule=job-failed & job-retried", "srv")
	warm := h.json(1, "--rule=retried-within-a-minute", "srv")
	h.cache = t.TempDir()
	cold := h.json(1, "--rule=retried-within-a-minute", "srv")
	if !reflect.DeepEqual(warm.RuleResults, cold.RuleResults) {
		t.Errorf("warm %q\ncold %q", outcomes(warm), outcomes(cold))
	}
}

// A rule of a file and its condition given inline give the same answer;
// the rule has its id, level and name, the inline condition null ones.
func TestTraceRule_NamedAndInlineGiveTheSameAnswer(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	const id, key = "retried-within-a-minute", "WITHIN(job-failed, job-retried, ..1m)"
	named := h.json(1, "--rule="+id, "srv")
	inline := h.json(1, "--rule={job-failed, job-retried, 1m}", "srv")
	level, name, ruleID := "medium", "Retried within a minute", id
	signatures := []string{"job-failed", "job-retried"}
	wantNamed := map[string]rxtypes.RuleRef{id: {
		ID: &ruleID, Condition: key, Signatures: signatures, NeedsTimes: true, Level: &level, Name: &name}}
	wantInline := map[string]rxtypes.RuleRef{key: {Condition: key, Signatures: signatures, NeedsTimes: true}}
	if !reflect.DeepEqual(named.Rules, wantNamed) || !reflect.DeepEqual(inline.Rules, wantInline) {
		t.Errorf("rules %+v and %+v", named.Rules, inline.Rules)
	}
	for i := range named.RuleResults {
		named.RuleResults[i].Rule = key
	}
	if !reflect.DeepEqual(named.RuleResults, inline.RuleResults) {
		t.Errorf("named %q\ninline %q", outcomes(named), outcomes(inline))
	}
}

// Results come by rule in command-line order, then by file in the run's
// order, f10 after f9; the human blocks in the same order.
func TestTraceRule_ResultsComeByRuleThenByFile(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	args := []string{"--rule=job-retried AND NOT job-failed", "--rule=failed-not-retried", "srv/quiet.log", "srv/failed.log"}
	requireOutcomes(t, "two rules", h.json(0, args...),
		"job-retried AND NOT job-failed srv/quiet.log no",
		"job-retried AND NOT job-failed srv/failed.log no",
		"failed-not-retried srv/quiet.log no",
		"failed-not-retried srv/failed.log yes 1:job-failed:2")
	block := ruleBlock(t, h.run(args...))
	if !strings.HasPrefix(block, "Rule 'job-retried AND NOT job-failed': 0 of 2 files (2 no)\n\nRule failed-not-retried: 1 of 2 files (1 no)\n\n") {
		t.Errorf("the blocks:\n%s", block)
	}

	many := []string{"--rule=job-failed"}
	var want []string
	for n := 1; n <= 11; n++ {
		name := fmt.Sprintf("part%02d.log", n)
		h.write(name, []byte("job failed\n"))
		many = append(many, "srv/"+name)
		want = append(want, "job-failed srv/"+name+" yes 1:job-failed:1")
	}
	requireOutcomes(t, "eleven files", h.json(0, many...), want...)
}

// The answer shows the findings of --signatures alone, while a rule scans
// its own signatures; without --signatures it has no findings members.
func TestTraceRule_FindingsAreShownForTheSelectionOnly(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	resp := h.json(0, "--signatures=job-failed", "--rule=job-retried", "srv/app.log")
	requireOutcomes(t, "beside a selection", resp, "job-retried srv/app.log yes 1:job-retried:3")
	if len(resp.Signatures) != 1 || len(resp.Findings) != 2 || len(resp.FindingSummary["f1"].Signatures) != 1 {
		t.Errorf("signatures %v, %d findings, summary %v; want job-failed alone", resp.Signatures, len(resp.Findings), resp.FindingSummary)
	}
	alone := h.run("--rule=job-retried", "srv/app.log", "--json")
	for _, member := range []string{`"signatures": {`, `"findings"`, `"finding_summary"`} {
		if strings.Contains(alone.stdout, member) {
			t.Errorf("%s without --signatures:\n%s", member, alone.stdout)
		}
	}
	human := h.run("--signatures=job-failed", "--rule=job-retried", "srv/app.log")
	findings, rule := strings.Index(human.stdout, "\nFindings: 2 in 1 file (job-failed 2)\n"), strings.Index(human.stdout, "\nRule job-retried: ")
	if findings < 0 {
		t.Errorf("no findings part:\n%s", human.stdout)
	}
	// An inline condition is quoted, also one that is a single operand.
	if rule >= 0 || !strings.Contains(human.stdout[max(findings, 0):], "\nRule 'job-retried': 1 of 1 file\n") {
		t.Errorf("no rule block after the findings part:\n%s", human.stdout)
	}
}

// With --rule every positional is a path and a pattern goes with -e; its
// matches come first, and a time rule gives them their times.
func TestTraceRule_APatternGoesWithE(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	resp := h.json(0, "-e", "INFO", "--rule=failed-not-retried", "srv/failed.log")
	if len(resp.Matches) != 1 || !resp.RuleResults[0].Matched {
		t.Errorf("%d matches, results %q", len(resp.Matches), outcomes(resp))
	}
	human := h.run("-e", "INFO", "--rule=failed-not-retried", "srv/failed.log")
	match, rule := strings.Index(human.stdout, "srv/failed.log:1"), strings.Index(human.stdout, "Rule failed-not-retried")
	if match < 0 || rule < match {
		t.Errorf("the match at %d, the rule at %d:\n%s", match, rule, human.stdout)
	}
	if paths := h.json(0, "--rule=failed-not-retried", "srv/failed.log", "srv/quiet.log"); len(paths.Files) != 2 {
		t.Errorf("files %v, want both positionals", paths.Files)
	}
}

// Piped input is evaluated, written as "-" in cli_command, and leaves no
// findings entry.
func TestTraceRule_PipedInput(t *testing.T) {
	h := newRuleHost(t, nil)
	args := []string{"--rule=failed-not-retried", "-", "--json"}
	resp := h.decode(0, h.runWith(nil, ruleLogs["failed.log"], args...), args)
	if r := resp.RuleResults; len(r) != 1 || !r[0].Matched || r[0].Matches[0].Terms[0].StartLine != 2 {
		t.Errorf("results %+v", r)
	}
	if want := "rx trace - --rule=failed-not-retried"; *resp.CLICommand != want {
		t.Errorf("cli_command %q, want %q", *resp.CLICommand, want)
	}
	for path := range cacheFiles(t, h.cache) {
		if strings.Contains(path, "findings") {
			t.Errorf("a findings entry for piped input: %s", path)
		}
	}
}

// The printed command, run again, gives the same rules, results and
// match times: a time rule's run names --time.
func TestTraceRule_TheCLICommandGivesTheSameAnswer(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	first := h.json(1, "-e", "INFO", "--rule={job-failed, job-retried, 1m}", "--rule=failed-not-retried", "srv")
	want := "rx trace srv --regexp=INFO --rule='WITHIN(job-failed, job-retried, ..1m)' --rule=failed-not-retried --time"
	if *first.CLICommand != want {
		t.Fatalf("cli_command %q\nwant        %q", *first.CLICommand, want)
	}
	again := h.json(1, requireRunnableCommand(t, want)...)
	if !reflect.DeepEqual(again.Rules, first.Rules) || !reflect.DeepEqual(again.RuleResults, first.RuleResults) ||
		!reflect.DeepEqual(again.Matches, first.Matches) || *again.CLICommand != want {
		t.Errorf("the printed command gives another answer:\n%q\n%q", outcomes(again), outcomes(first))
	}
	if at, err := json.Marshal(first.Matches[0].TimeMS); err != nil || string(at) != "1772442000000" {
		t.Errorf("the first match has the time %s (%v), want 1772442000000", at, err)
	}
}

// A time rule makes the default set of --signatures the one of a run with
// times, which holds the signatures that need every line's time.
func TestTraceRule_ATimeRuleWidensTheDefaultSet(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	selected := func(args ...string) bool {
		_, has := h.json(0, append(args, "--signatures", "srv/app.log")...).Signatures["time-gap"]
		return has
	}
	if selected("--rule=job-failed") || !selected("--rule=retried-within-a-minute") || !selected("--rule=job-failed", "--time") {
		t.Error("time-gap belongs to the default set of a run with times and of no other")
	}
}

// Masking changes the text of the findings and nothing of a rule's
// answer.
func TestTraceRule_MaskingLeavesTheAnswerAsItIs(t *testing.T) {
	h := newRuleHost(t, nil)
	h.write("token.log", []byte("LINE 1 job failed with tok_abcdefgh\n"))
	args := []string{"--signatures=invented-token", "--rule=invented-token AND job-failed", "srv/token.log"}
	plain, masked := h.json(0, args...), h.json(0, append(args, "--mask-secrets")...)
	if !reflect.DeepEqual(plain.RuleResults, masked.RuleResults) {
		t.Errorf("plain %q, masked %q", outcomes(plain), outcomes(masked))
	}
	if !strings.Contains(plain.Findings[0].Lines[0], "tok_abcdefgh") || strings.Contains(masked.Findings[0].Lines[0], "tok_abcdefgh") {
		t.Errorf("plain %q, masked %q", plain.Findings[0].Lines, masked.Findings[0].Lines)
	}
	if !strings.Contains(*masked.CLICommand, "--mask-secrets --rule=") {
		t.Errorf("cli_command %q", *masked.CLICommand)
	}
}

// The codes decided before any file is read win: a missing path among
// others is 3 and nothing is evaluated, one outside the roots is 4.
func TestTraceRule_PathErrorsWin(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	if got := h.run("--rule=failed-not-retried", "srv/failed.log", "srv/missing.log"); got.code != 3 || got.stdout != "" {
		t.Errorf("a missing path: exit %d, want 3\n%s", got.code, got.stdout)
	}
	if got := h.run("--search-root=srv", "--rule=failed-not-retried", "srv/failed.log", h.signatures); got.code != 4 || got.stdout != "" {
		t.Errorf("a path outside the roots: exit %d, want 4\n%s%s", got.code, got.stdout, got.stderr)
	}
}

// --color=always colors the rule's level, the places and the paths.
func TestTraceRule_Color(t *testing.T) {
	h := newRuleHost(t, ruleLogs)
	got := h.run("--rule=failed-not-retried", "--color=always", "srv/failed.log")
	const reset = "\x1b[0m"
	want := "Rule \x1b[31mfailed-not-retried" + reset + ": 1 of 1 file\n\n" +
		"\x1b[36msrv/failed.log" + reset + "  yes\n" +
		"  1  job-failed  \x1b[33mline 2" + reset + "  offset 31\n"
	if block := ruleBlock(t, got); block != want {
		t.Errorf("%q\nwant %q", block, want)
	}
}

// The help and the completion of rx trace offer the flag, with the exit
// code and the quoting; the other commands do not take it.
func TestTraceRule_HelpAndCompletion(t *testing.T) {
	h := newRuleHost(t, nil)
	help := h.run("trace", "--help").stdout
	listed := ""
	for line := range strings.Lines(help) {
		if strings.Contains(line, "--rule stringArray  ") {
			listed = line
		}
	}
	if !strings.Contains(listed, "Exit 8 when no file matched") || !strings.Contains(listed, "single quotes") {
		t.Errorf("--rule in the help: %q", listed)
	}
	if again := h.run("help", "trace").stdout; again != help {
		t.Error("rx help trace and rx trace --help differ")
	}
	if offered := h.run("__complete", "trace", "--ru").stdout; !strings.HasPrefix(offered, "--rule\t") {
		t.Errorf("the completion offers %q", offered)
	}
	for _, command := range [][]string{{"scan"}, {"logs", "trace", "x"}, {"samples"}} {
		got := h.run(append(command, "--rule=job-failed", "srv")...)
		if got.code != 2 || !strings.Contains(got.stderr, "nknown flag: --rule") {
			t.Errorf("rx %v --rule: exit %d, %s", command, got.code, got.stderr)
		}
	}
}
