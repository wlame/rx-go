package sigscan

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/signatures"
)

// loadRuleExamples loads two invented signatures, job-failed and
// job-retried, and the rule entries after them, with their examples run by
// this engine. It returns the ids of the rules that loaded and the errors
// as "id: message".
func loadRuleExamples(t *testing.T, entries ...string) (loaded, refused []string) {
	t.Helper()
	body := sigFile(regexSig("job-failed", "job failed"), regexSig("job-retried", "job retried")) +
		"rules:\n" + strings.Join(entries, "")
	path := filepath.Join(t.TempDir(), "team.yml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cat := signatures.Load(signatures.LoadOptions{Paths: []string{path}, Examples: Examples})
	for _, r := range cat.Rules() {
		loaded = append(loaded, r.ID)
	}
	for _, e := range cat.Errors() {
		if e.File != path || e.Line == 0 {
			t.Errorf("the error %v names no line of %s", e, path)
		}
		refused = append(refused, e.ID+": "+e.Message)
	}
	return loaded, refused
}

// ruleWith is a rule entry with a condition and its example texts, each
// one or more lines.
func ruleWith(id, condition string, match, noMatch []string) string {
	entry := fmt.Sprintf("  - id: %s\n    name: N\n    description: D.\n    condition: '%s'\n    examples:\n", id, condition)
	for _, list := range []struct {
		key   string
		texts []string
	}{{"match", match}, {"no_match", noMatch}} {
		entry += "      " + list.key + ":\n"
		for _, text := range list.texts {
			entry += fmt.Sprintf("        - %q\n", text)
		}
		if len(list.texts) == 0 {
			entry += "        []\n"
		}
	}
	return entry
}

// A rule whose examples hold loads; one whose match text is not matched,
// or whose no_match text is, is refused with the example and, for a match,
// its first line. The rules beside it load.
func TestCheckRuleExamples_RefusesAFailingExample(t *testing.T) {
	loaded, refused := loadRuleExamples(t,
		ruleWith("good", "job-failed AND job-retried", []string{"job failed\njob retried"}, []string{"job failed"}),
		ruleWith("not-matched", "job-failed AND job-retried", []string{"job failed\njob retried", "job failed only"}, nil),
		ruleWith("matched", "[job-failed, ..5, job-retried]", nil, []string{"ok", "ok\nok\njob failed\njob retried"}),
	)
	if !slices.Equal(loaded, []string{"good"}) {
		t.Errorf("loaded %v", loaded)
	}
	want := []string{
		"not-matched: examples: match example 2 is not matched",
		"matched: examples: no_match example 2 is matched, its first finding on line 3",
	}
	if !slices.Equal(refused, want) {
		t.Errorf("refused\n  %s\nwant\n  %s", strings.Join(refused, "\n  "), strings.Join(want, "\n  "))
	}
}

// A condition that compares times reads the times of an example; a text
// without timestamps fails with that reason, in either list. A line
// without a stamp takes the time of the one before it.
func TestCheckRuleExamples_Times(t *testing.T) {
	const within = "[job-failed, ..1h, job-retried]"
	loaded, refused := loadRuleExamples(t,
		ruleWith("timed", within,
			[]string{"2026-03-02T10:00:00Z job failed\n2026-03-02T10:20:00Z job retried", "2026-03-02T10:00:00Z start\njob failed\njob retried\n2026-03-02T10:00:01Z end"},
			[]string{"2026-03-02T10:00:00Z job failed\n2026-03-02T12:00:00Z job retried"}),
		ruleWith("no-times", within, []string{"job failed\njob retried"}, nil),
		ruleWith("no-times-in-no-match", within, nil, []string{"ok"}),
		ruleWith("lines-only", "[job-failed, ..1, job-retried]", []string{"job failed\njob retried"}, nil),
	)
	if !slices.Equal(loaded, []string{"timed", "lines-only"}) {
		t.Errorf("loaded %v", loaded)
	}
	want := []string{
		"no-times: examples: match example 1: the file has no timestamps, and the rule compares times",
		"no-times-in-no-match: examples: no_match example 1: the file has no timestamps, and the rule compares times",
	}
	if !slices.Equal(refused, want) {
		t.Errorf("refused\n  %s\nwant\n  %s", strings.Join(refused, "\n  "), strings.Join(want, "\n  "))
	}
}

// The example text is the file that START and END stand for: its first
// line, its end with or without a last line break, and the times of its
// first and last stamped line.
func TestCheckRuleExamples_StartAndEndAreTheTexts(t *testing.T) {
	loaded, refused := loadRuleExamples(t,
		ruleWith("early", "[START, ..1, job-failed]", []string{"ok\njob failed\nok"}, []string{"ok\nok\njob failed"}),
		ruleWith("at-the-end", "[job-retried, ..0B, END]", []string{"ok\njob retried", "ok\njob retried\n"}, []string{"job retried\nok"}),
		ruleWith("late", "[START, 1h.., job-retried, ..10m, END]",
			[]string{"no stamp\n2026-03-02T10:00:00Z start\r\n2026-03-02T11:30:00Z job retried\n2026-03-02T11:35:00Z done\nno stamp\n"},
			[]string{
				"2026-03-02T10:00:00Z start\n2026-03-02T10:30:00Z job retried\n2026-03-02T10:35:00Z done",
				"2026-03-02T10:00:00Z start\n2026-03-02T11:30:00Z job retried\n2026-03-02T12:00:00Z done",
			}),
	)
	if len(refused) != 0 || !slices.Equal(loaded, []string{"early", "at-the-end", "late"}) {
		t.Errorf("loaded %v, refused %v", loaded, refused)
	}
}

// The times of a text are those of its first and last stamped line, not
// the lowest and the highest.
func TestTextTimes_Ends(t *testing.T) {
	const ten = 1772445600000 // 2026-03-02T10:00:00Z
	text := []byte("x\n2026-03-02T10:00:00Z a\n2026-03-02T09:00:00Z b\n2026-03-02T11:00:00Z c\n2026-03-02T10:00:05Z d\nx\n")
	times, err := textTimes(text)
	if err != nil || times == nil {
		t.Fatalf("no times: %v, %v", times, err)
	}
	first, last := times.ends(text)
	if first == nil || last == nil || *first != ten || *last != ten+5000 {
		t.Errorf("got %v, %v", first, last)
	}
	if times, err := textTimes([]byte("no stamp\nat all\n")); err != nil || times != nil {
		t.Errorf("a text without timestamps: %v, %v", times, err)
	}
}
