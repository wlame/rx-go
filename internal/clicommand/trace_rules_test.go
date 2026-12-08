package clicommand

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/findings"
	"github.com/wlame/rx-go/internal/paths"
	"github.com/wlame/rx-go/internal/rules"
	"github.com/wlame/rx-go/internal/samples"
	"github.com/wlame/rx-go/internal/trace"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// The command line's behavior is tested through the built binary
// (cmd/rx/trace_rules_test.go); these tests hold the parts below it.

// exitOf is the code err makes the process exit with, and whether its
// message was printed already.
func exitOf(t *testing.T, err error) (code int, reported bool) {
	t.Helper()
	if err == nil {
		return ExitSuccess, true
	}
	var exitErr *ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("%v carries no exit code", err)
	}
	return exitErr.Code, exitErr.Reported
}

// The answer is printed whole before the rules' exit code ends the run,
// in both outputs, and the code prints no error line of its own.
func TestTraceRules_TheAnswerIsPrintedBeforeTheExitCode(t *testing.T) {
	withTraceSignatures(t)
	dir := t.TempDir()
	hit := writeText(t, dir, "hit.log", "2026-03-02 09:00:00 ERROR one\n2026-03-02 09:00:30 ERROR two\n")
	quiet := writeText(t, dir, "quiet.log", "2026-03-02 09:00:00 INFO\n")
	plain := writeText(t, dir, "plain.log", "ERROR one\nERROR two\n")
	const timed = "--rule=COUNT(error-line, 2, 1m)"
	for _, tc := range []struct {
		label string
		files []string
		code  int
		human string
	}{
		{"a match", []string{hit, quiet}, ExitSuccess, "1 of 2 files (1 no)"},
		{"no match", []string{quiet}, ExitNoRuleMatch, "0 of 1 file (1 no)"},
		{"a failure beside a match", []string{hit, plain}, ExitGenericError, "1 of 2 files (1 error)"},
	} {
		out, err := runTraceCmd(t, append([]string{timed}, tc.files...)...)
		if code, reported := exitOf(t, err); code != tc.code || !reported || !strings.Contains(out, tc.human) {
			t.Errorf("%s: exit %d (reported %v), want %d with %q\n%s", tc.label, code, reported, tc.code, tc.human, out)
		}
		out, err = runTraceCmd(t, append([]string{timed, "--json"}, tc.files...)...)
		var resp rxtypes.TraceResponse
		if jsonErr := json.Unmarshal([]byte(out), &resp); jsonErr != nil || len(resp.RuleResults) != len(tc.files) {
			t.Errorf("%s: %v, %d results\n%s", tc.label, jsonErr, len(resp.RuleResults), out)
		}
		if code, _ := exitOf(t, err); code != tc.code {
			t.Errorf("%s with --json: exit %d, want %d", tc.label, code, tc.code)
		}
	}
}

// A trace without --rule has no rule members, whatever else it scans.
func TestTraceRules_AbsentWithoutTheFlag(t *testing.T) {
	withTraceSignatures(t)
	log := writeText(t, t.TempDir(), "app.log", "ERROR one\n")
	out, err := runTraceCmd(t, "--signatures", "--json", log)
	if err != nil || strings.Contains(out, `"rules"`) || strings.Contains(out, `"rule_results"`) {
		t.Errorf("%v\n%s", err, out)
	}
}

// ruleRunOver is the run of one inline condition whose index loader is
// the given one, over the catalogue of withTraceSignatures.
func ruleRunOver(t *testing.T, condition string, index samples.IndexLoader) *ruleRun {
	t.Helper()
	compiled, err := compileRules(loadSearchCatalogue(), []string{condition})
	if err != nil {
		t.Fatal(err)
	}
	return newRuleRun(compiled, index)
}

// searchFileAt writes a log of one stamped error line and gives it as a
// search classifies it.
func searchFileAt(t *testing.T) (string, trace.SearchFile) {
	t.Helper()
	path := writeText(t, t.TempDir(), "app.log", "2026-03-02 09:00:00 ERROR one\n")
	pin, err := paths.Pin(path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := trace.ClassifyForSearch(pin)
	if err != nil {
		t.Fatal(err)
	}
	return path, file
}

// What a run reads of a file's times follows its conditions: nothing when
// none compares times, the text's head without the line index when no
// marker needs a time, and the last time only for END.
func TestRuleRun_ReadsNoMoreThanItsConditionAsks(t *testing.T) {
	withTraceSignatures(t)
	_, file := searchFileAt(t)
	for _, tc := range []struct {
		condition string
		has       bool // the file's timestamps were looked for
		loads     int  // of the index
		last      bool
	}{
		{"error-line", false, 0, false},
		{"[START, ..5, error-line, 0B, END]", false, 0, false},
		{"COUNT(error-line, 2, 1m)", true, 0, false},
		{"[START, ..1h, error-line]", true, 1, false},
		{"[error-line, ..1h, END]", true, 1, true},
	} {
		loads := 0
		run := ruleRunOver(t, tc.condition, func(string) (*rxtypes.UnifiedFileIndex, error) { loads++; return nil, nil })
		ends, err := run.timeEnds(t.Context(), findings.ScannedFile{ID: "f1", File: file})
		if err != nil {
			t.Fatal(err)
		}
		if ends.HasTimestamps != tc.has || loads != tc.loads || (ends.LastMS != nil) != tc.last {
			t.Errorf("%s: %+v with %d index loads", tc.condition, ends, loads)
		}
	}
}

// A file whose first and last time cannot be read any more (it was
// removed after its scan) is that file's error for every rule; an error
// that is not the evaluator's keeps its text.
func TestRuleRun_AFailedReadOfTheTimesIsTheFilesError(t *testing.T) {
	withTraceSignatures(t)
	path, file := searchFileAt(t)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	run := ruleRunOver(t, "COUNT(error-line, 2, 1m)", samples.NoIndex)
	run.FileScanned(context.Background(), findings.ScannedFile{ID: "f1", File: file, Answer: &findings.Answer{}})
	var resp rxtypes.TraceResponse
	run.finish(&resp)
	if len(resp.RuleResults) != 1 || resp.RuleResults[0].Error == nil || resp.RuleResults[0].Error.Code != "not_scanned" ||
		ruleExitCode(&resp) != ExitGenericError {
		t.Errorf("results %+v", resp.RuleResults)
	}
	if got := fileErrorOf(errors.New("other")); got.Code != "not_scanned" || got.Message != "other" {
		t.Errorf("an unknown error becomes %+v", got)
	}
	if got := fileErrorOf(rules.ErrNoLastTime); got.Code != "no_last_time" {
		t.Errorf("the evaluator's error becomes %+v", got)
	}
}
