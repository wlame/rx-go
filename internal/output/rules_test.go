package output

import (
	"testing"

	"github.com/wlame/rx-go/pkg/rxtypes"
)

// rulesAnswer is an answer with one rule over three files: a match with
// two bound terms, a no, and a file without timestamps.
func rulesAnswer() *rxtypes.TraceResponse {
	const key = "oom-then-disk"
	id, level := key, "high"
	first, second := int64(1), int64(2)
	return &rxtypes.TraceResponse{
		Files: map[string]string{"f1": "logs/app.log", "f2": "logs/db.log", "f3": "logs/notes.txt"},
		Rules: map[string]rxtypes.RuleRef{key: {ID: &id, Condition: "SEQUENCE(out-of-memory, ..1h, disk-full)", Level: &level}},
		RuleResults: []rxtypes.RuleResult{
			{Rule: key, File: "f1", Matched: true, Complete: true, Matches: []rxtypes.RuleMatch{{Terms: []rxtypes.RuleTerm{
				{Term: 1, Signature: "out-of-memory", StartLine: 812, EndLine: 812, StartOffset: 40112, TimeMS: &first},
				{Term: 2, Signature: "disk-full", StartLine: 1040, EndLine: 1042, StartOffset: 51877, TimeMS: &second},
			}}}},
			{Rule: key, File: "f2", Complete: true},
			{Rule: key, File: "f3", Complete: true, Error: &rxtypes.RuleFileError{
				Code: "no_timestamps", Message: "the file has no timestamps, and the rule compares times"}},
		},
	}
}

// A rule's block lists the files that matched or failed and counts the
// rest, the bound terms in columns with the time their log writes.
func TestFormatRules_ListsMatchesAndFailuresAndCountsTheRest(t *testing.T) {
	times := map[RuleTermKey]int64{
		{Rule: "oom-then-disk", File: "f1", Term: 1}: 1772442005000,
		{Rule: "oom-then-disk", File: "f1", Term: 2}: 1772444470250,
	}
	want := "\nRule oom-then-disk: 1 of 3 files (1 no, 1 error)\n\n" +
		"logs/app.log  yes\n" +
		"  1  out-of-memory  line 812         offset 40112  2026-03-02 09:00:05\n" +
		"  2  disk-full      lines 1040-1042  offset 51877  2026-03-02 09:41:10.250\n" +
		"logs/notes.txt  error: the file has no timestamps, and the rule compares times\n"
	if got := FormatRulesCLI(rulesAnswer(), RulesFormatOptions{Times: times}); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// An inline condition is quoted and has no level to color; a term without
// a time ends at its offset; the notes follow the answer.
func TestFormatRules_InlineConditionAndNotes(t *testing.T) {
	resp := rulesAnswer()
	resp.Rules = map[string]rxtypes.RuleRef{"a AND b": {}}
	resp.RuleResults = resp.RuleResults[:1]
	result := &resp.RuleResults[0]
	result.Rule, result.Complete, result.UntimedFindings = "a AND b", false, 1
	result.Matches[0].Terms[1].StartOffset = 7
	want := "\nRule 'a AND b': 1 of 1 file\n\n" +
		"\x1b[36mlogs/app.log\x1b[0m  yes  (may change: a signature reached the cap of kept findings)" +
		"  (1 finding without a time took no part)\n" +
		"  1  out-of-memory  \x1b[33mline 812\x1b[0m         offset 40112\n" +
		"  2  disk-full      \x1b[33mlines 1040-1042\x1b[0m  offset 7\n"
	if got := FormatRulesCLI(resp, RulesFormatOptions{Colorize: true}); got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}

// Rules come in the order of their results; a rule without one (no file
// was covered) follows by key. An answer without rules renders nothing.
func TestFormatRules_Order(t *testing.T) {
	z, a := "z-rule", "a-rule"
	resp := &rxtypes.TraceResponse{
		Files:       map[string]string{"f1": "x\x1b.log"},
		Rules:       map[string]rxtypes.RuleRef{a: {ID: &a}, z: {ID: &z}},
		RuleResults: []rxtypes.RuleResult{{Rule: z, File: "f1"}},
	}
	want := "\nRule z-rule: 0 of 1 file (1 no)\n\n" +
		"x\\x1b.log  no  (may change: a signature reached the cap of kept findings)\n" +
		"\nRule a-rule: 0 of 0 files\n"
	if got := FormatRulesCLI(resp, RulesFormatOptions{}); got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
	if got := FormatRulesCLI(&rxtypes.TraceResponse{}, RulesFormatOptions{}) + FormatRulesCLI(nil, RulesFormatOptions{}); got != "" {
		t.Errorf("an answer without rules prints %q", got)
	}
}
