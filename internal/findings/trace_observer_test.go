package findings

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/wlame/rx-go/internal/signatures"
	"github.com/wlame/rx-go/internal/trace"
)

// noteTaker is a FileObserver that writes down every call in one line.
type noteTaker struct{ notes []string }

func (n *noteTaker) FileScanned(_ context.Context, file ScannedFile) {
	note := fmt.Sprintf("%s scanned %v", file.ID, slices.Sorted(maps.Keys(file.Answer.BySignature)))
	for _, f := range file.Findings {
		at := "no time"
		if f.TimeMS != nil {
			at = fmt.Sprint(*f.TimeMS)
		}
		note += fmt.Sprintf("; %s line %d, %s, %d lines of text", f.Signature, f.StartLine, at, len(f.Lines))
	}
	n.notes = append(n.notes, fmt.Sprintf("%s; %d written times", note, len(file.FileTimes)))
}

func (n *noteTaker) FileSkipped(fileID, reason string) {
	n.notes = append(n.notes, fileID+" skipped: "+reason)
}

// A trace that scans more signatures than it shows: its answer holds the
// shown ones alone, and the observer gets the findings of all of them,
// with the times the answer gives and without their text.
func TestTraceEach_ShowsItsSelectionAndHandsEveryFindingOn(t *testing.T) {
	cat := loadCatalogue(t, defErrLine, defWarnLine)
	path := writeLog(t, t.TempDir(), "app.log",
		"2026-01-15 10:00:00 INFO start\n2026-01-15 10:00:05 WARN slow\n2026-01-15 10:00:09 ERROR boom\n")
	opts := traceOptions(t)
	opts.Scan.Times = signatures.TimesWanted
	seen := &noteTaker{}
	ans, err := TraceEach(t.Context(), traceFiles(t, path), cat, TraceSelection{
		Shown: pick(t, cat, "err-line"), Scanned: pick(t, cat, "err-line", "warn-line"), Observer: seen,
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(ans.Signatures) != 1 || len(ans.Findings) != 1 || ans.Findings[0].Signature != "err-line" ||
		!slices.Equal(ans.Findings[0].Lines, []string{"2026-01-15 10:00:09 ERROR boom"}) {
		t.Errorf("the answer holds %v and %+v, want err-line alone with its text", ans.Signatures, ans.Findings)
	}
	if counts := ans.FindingSummary["f1"].Signatures; len(counts) != 1 || counts["err-line"].Count != 1 {
		t.Errorf("summary %v, want err-line alone", counts)
	}
	if len(ans.Marks.FileTimes) != 1 {
		t.Errorf("written times %v, want err-line's alone", ans.Marks.FileTimes)
	}
	want := []string{"f1 scanned [err-line warn-line]; warn-line line 2, 1768471205000, 0 lines of text; " +
		"err-line line 3, 1768471209000, 0 lines of text; 2 written times"}
	if !slices.Equal(seen.notes, want) {
		t.Errorf("the observer saw %q\nwant %q", seen.notes, want)
	}
}

// A trace that shows nothing scans and hands every file on, in order; a
// file whose scan fails reaches the observer with the reason the answer
// lists it under.
func TestTraceEach_ShowsNothingAndReportsAFileItCannotScan(t *testing.T) {
	cat := loadCatalogue(t, defErrLine)
	dir := t.TempDir()
	files := traceFiles(t, writeLog(t, dir, "gone.log", "ERROR one\n"), writeLog(t, dir, "app.log", "INFO\nERROR two\n"))
	if err := os.Remove(filepath.Join(dir, "gone.log")); err != nil {
		t.Fatal(err)
	}
	seen := &noteTaker{}
	ans, err := TraceEach(t.Context(), files, cat, TraceSelection{Scanned: pick(t, cat, "err-line"), Observer: seen}, traceOptions(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(ans.Signatures)+len(ans.Findings) != 0 || len(ans.Skipped) != 1 {
		t.Fatalf("answer %+v", ans)
	}
	want := []string{
		"f1 skipped: " + ans.Skipped[0].Reason,
		"f2 scanned [err-line]; err-line line 2, no time, 0 lines of text; 0 written times",
	}
	if !slices.Equal(seen.notes, want) {
		t.Errorf("the observer saw %q\nwant %q", seen.notes, want)
	}
}

// Without a selection the answer has no findings members, though files
// were scanned; with one it has them.
func TestSearch_WithoutASelectionHasNoFindingsMembers(t *testing.T) {
	cat := loadCatalogue(t, defErrLine)
	path := writeLog(t, t.TempDir(), "app.log", "ERROR one\n")
	for _, shown := range []bool{false, true} {
		req := SearchRequest{Paths: []string{path}, Catalogue: cat, Scanned: pick(t, cat, "err-line"), Findings: traceOptions(t)}
		if shown {
			req.Selection = pick(t, cat, "err-line")
		}
		resp, err := Search(t.Context(), trace.New(), req)
		if err != nil {
			t.Fatal(err)
		}
		if has := resp.Signatures != nil || resp.Findings != nil || resp.FindingSummary != nil; has != shown {
			t.Errorf("with a selection %v: signatures %v, findings %v, summary %v", shown, resp.Signatures, resp.Findings, resp.FindingSummary)
		}
	}
}
