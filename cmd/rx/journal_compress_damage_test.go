package main

// rx compress of a damaged journal writes the copy of the entries it can
// read, as before, and then logs the journal_damaged record trace writes
// for the journal; a whole journal logs nothing.

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/wlame/rx-go/internal/testutil/journalfile"
)

// compressJournal writes name into a new directory, a journal of eight
// invented entries with the entries damaged (0-based) zeroed, runs
// `rx compress name --json` there and returns the exit code and stderr's
// lines without their date.
func compressJournal(t *testing.T, name string, damaged []int) (int, []string) {
	t.Helper()
	messages := []string{"LINE 1 a", "LINE 2 b", "LINE 3 c", "LINE 4 d", "LINE 5 e", "LINE 6 f", "LINE 7 g", "LINE 8 h"}
	j := journalfile.Write(t, journalfile.MessageEntries(messages...), journalfile.Options{})
	data := bytes.Clone(j.Bytes)
	for _, i := range damaged {
		j.ZeroEntry(data, i)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runRxIn(t, dir, nil, "compress", name, "--json")
	if _, err := os.Stat(filepath.Join(dir, name+".zst")); err != nil {
		t.Errorf("%s: no copy written: %v", name, err)
	}
	return code, undatedLines(stderr)
}

func TestCompressJournal_ADamagedJournalLogsJournalDamagedOnce(t *testing.T) {
	code, logged := compressJournal(t, "damaged.journal", []int{2, 3, 4})
	want := []string{"WARN journal_damaged path=damaged.journal left_out=3 not_reached=0"}
	if code != 0 || !equalLines(logged, want) {
		t.Errorf("exit %d, stderr %q; want 0 and %q", code, logged, want)
	}
	code, logged = compressJournal(t, "whole.journal", nil)
	if code != 0 || len(logged) != 0 {
		t.Errorf("whole journal: exit %d, stderr %q; want 0 and nothing", code, logged)
	}
}
