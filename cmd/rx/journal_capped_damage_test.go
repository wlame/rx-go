package main

// A search of a damaged journal names the damage its read met, with the
// counts of the part read, also when a --max-results cap stopped it
// before the end of the text: the file in skipped_files and one
// journal_damaged warning. A capped search that stopped before the
// damage names none.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/wlame/rx-go/internal/testutil/journalfile"
)

// cappedJournalEntries is the entry count of the invented journal: far
// more text than a capped search reads.
const cappedJournalEntries = 5000

// cappedJournal writes sys.journal into a new directory: the entries,
// each a line holding "app" (the identifier demo-app), with the entries
// damaged (0-based) zeroed. It returns the directory.
func cappedJournal(t *testing.T, damaged []int) string {
	t.Helper()
	messages := make([]string, cappedJournalEntries)
	for i := range messages {
		messages[i] = fmt.Sprintf("request %d served in %dms", i, i%997)
	}
	j := journalfile.Write(t, journalfile.MessageEntries(messages...), journalfile.Options{})
	data := bytes.Clone(j.Bytes)
	for _, i := range damaged {
		j.ZeroEntry(data, i)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sys.journal"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// cappedAnswer is the part of a trace answer these tests read.
type cappedAnswer struct {
	Matches []struct {
		AbsoluteLineNumber int `json:"absolute_line_number"`
	} `json:"matches"`
	SkippedFiles []string `json:"skipped_files"`
	SkipReasons  []struct {
		Reason string `json:"reason"`
	} `json:"skip_reasons"`
}

// traceCapped runs `rx trace -e app [--max-results=N] sys.journal --json`
// in dir and returns the answer and stderr's lines without their date.
func traceCapped(t *testing.T, dir string, extra ...string) (cappedAnswer, []string) {
	t.Helper()
	args := append([]string{"trace", "-e", "app"}, extra...)
	args = append(args, "sys.journal", "--json")
	code, stdout, stderr := runRxIn(t, dir, nil, args...)
	var answer cappedAnswer
	if err := json.Unmarshal([]byte(stdout), &answer); err != nil || code != 0 {
		t.Fatalf("%v: exit %d, %v: %s", args, code, err, stderr)
	}
	return answer, undatedLines(stderr)
}

const threeLeftOutReason = "not searched in full: a damaged journal; 3 entries left out, 0 not reached; the other entries are searched"

var threeLeftOutWarning = []string{"WARN journal_damaged path=sys.journal left_out=3 not_reached=0"}

func TestJournalCappedDamage_ACappedSearchNamesTheDamageItReadPast(t *testing.T) {
	dir := cappedJournal(t, []int{2, 3, 4})

	answer, logged := traceCapped(t, dir, "--max-results=5")
	var lines []int
	for _, m := range answer.Matches {
		lines = append(lines, m.AbsoluteLineNumber)
	}
	if fmt.Sprint(lines) != "[1 2 3 4 5]" {
		t.Errorf("capped: lines %v, want [1 2 3 4 5]", lines)
	}
	if len(answer.SkippedFiles) != 1 || answer.SkippedFiles[0] != "sys.journal" ||
		len(answer.SkipReasons) != 1 || answer.SkipReasons[0].Reason != threeLeftOutReason {
		t.Errorf("capped: skipped %q, reasons %+v; want sys.journal with %q",
			answer.SkippedFiles, answer.SkipReasons, threeLeftOutReason)
	}
	if !equalLines(logged, threeLeftOutWarning) {
		t.Errorf("capped: stderr %q, want %q", logged, threeLeftOutWarning)
	}

	answer, logged = traceCapped(t, dir)
	if len(answer.Matches) != cappedJournalEntries-3 ||
		len(answer.SkipReasons) != 1 || answer.SkipReasons[0].Reason != threeLeftOutReason {
		t.Errorf("whole: %d matches, reasons %+v", len(answer.Matches), answer.SkipReasons)
	}
	if !equalLines(logged, threeLeftOutWarning) {
		t.Errorf("whole: stderr %q, want %q", logged, threeLeftOutWarning)
	}
}

func TestJournalCappedDamage_ACappedSearchThatStopsBeforeTheDamageNamesNone(t *testing.T) {
	dir := cappedJournal(t, []int{4990, 4991, 4992})
	answer, logged := traceCapped(t, dir, "--max-results=5")
	if len(answer.Matches) != 5 || len(answer.SkipReasons) != 0 || len(logged) != 0 {
		t.Errorf("%d matches, reasons %+v, stderr %q; want 5 matches, no reason, no record",
			len(answer.Matches), answer.SkipReasons, logged)
	}
}
