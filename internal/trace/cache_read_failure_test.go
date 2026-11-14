package trace

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	sandbox "github.com/wlame/rx-go/internal/paths"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// A trace-cache hit never answers without a match its entry holds. When
// the read of the file fails, or the text ends, at the start of a line
// while records are still wanted, the file fails with the read's error;
// a failure after the last wanted record ends the answer there.

// failingReadFile is a file whose reads fail with EIO from failAt on, as
// a device that cannot read a sector does.
type failingReadFile struct {
	*os.File
	failAt int64
}

// Read reads up to failAt and fails at or past it.
func (f *failingReadFile) Read(p []byte) (int, error) {
	pos, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if pos >= f.failAt {
		return 0, &os.PathError{Op: "read", Path: f.Name(), Err: syscall.EIO}
	}
	if room := f.failAt - pos; int64(len(p)) > room {
		p = p[:room]
	}
	return f.File.Read(p)
}

// ReadAt reads below failAt and fails at or past it.
func (f *failingReadFile) ReadAt(p []byte, off int64) (int, error) {
	if off >= f.failAt {
		return 0, &os.PathError{Op: "read", Path: f.Name(), Err: syscall.EIO}
	}
	if room := f.failAt - off; int64(len(p)) > room {
		p = p[:room]
	}
	return f.File.ReadAt(p, off)
}

// failReconstructReadsAt makes every reconstruction pass of the test read
// its source through a failingReadFile that fails at failAt.
func failReconstructReadsAt(t *testing.T, failAt int64) {
	t.Helper()
	original := openForReconstruct
	openForReconstruct = func(src sandbox.Pinned) (reconstructFile, error) {
		f, err := os.Open(src.Path())
		if err != nil {
			return nil, err
		}
		return &failingReadFile{File: f, failAt: failAt}, nil
	}
	t.Cleanup(func() { openForReconstruct = original })
}

// tenLineFile writes "LINE 1 text" .. "LINE 10 text" and returns its path
// and the offset of each line's first byte, by line number.
func tenLineFile(t *testing.T) (string, map[int]int64) {
	t.Helper()
	var b strings.Builder
	starts := map[int]int64{}
	for n := 1; n <= 10; n++ {
		starts[n] = int64(b.Len())
		b.WriteString("LINE " + itoa(n) + " text\n")
	}
	path := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, starts
}

// recordsAt is one record of pattern 0 at the start of each line given.
func recordsAt(starts map[int]int64, lines ...int) []rxtypes.TraceCacheMatch {
	out := make([]rxtypes.TraceCacheMatch, 0, len(lines))
	for _, n := range lines {
		out = append(out, rxtypes.TraceCacheMatch{
			Offset: starts[n], LineNumber: int64(n), Submatches: [][2]int{{0, 4}},
		})
	}
	return out
}

func TestReconstruct_ReadFailingAtAWantedRecordsLineFailsThePass(t *testing.T) {
	path, starts := tenLineFile(t)
	failReconstructReadsAt(t, starts[8])

	matches, _, _, err := reconstructLines(ReconstructRequest{
		Source: pinForTest(t, path), Cached: recordsAt(starts, 2, 4, 6, 8, 10),
		Patterns: []string{"LINE"}, FileID: "f1",
	})

	if err == nil {
		t.Fatalf("no error; the pass answered %d of 5 records", len(matches))
	}
	if !strings.Contains(err.Error(), "input/output error") || !strings.Contains(err.Error(), "reconstruct ") {
		t.Errorf("error = %q, want the read's error under reconstruct", err)
	}
}

func TestReconstruct_TextEndingBeforeAWantedRecordFailsThePass(t *testing.T) {
	path, starts := tenLineFile(t)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	records := recordsAt(starts, 2, 4)
	records = append(records, rxtypes.TraceCacheMatch{Offset: info.Size() + 40, LineNumber: 12, Submatches: [][2]int{}})

	_, _, _, err = reconstructLines(ReconstructRequest{
		Source: pinForTest(t, path), Cached: records, Patterns: []string{"LINE"}, FileID: "f1",
	})

	want := "the record at offset " + itoa(int(info.Size()+40)) + " lies past the end of the text at offset " + itoa(int(info.Size()))
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want one naming %q", err, want)
	}
}

func TestReconstruct_ReadFailingAfterTheLastRecordEndsTheContext(t *testing.T) {
	path, starts := tenLineFile(t)
	failReconstructReadsAt(t, starts[6])

	matches, contexts, _, err := reconstructLines(ReconstructRequest{
		Source: pinForTest(t, path), Cached: recordsAt(starts, 2, 4),
		Patterns: []string{"LINE"}, FileID: "f1", ContextAfter: 3,
	})

	if err != nil {
		t.Fatalf("error %v; a failure after the last record ends the context lines", err)
	}
	if len(matches) != 2 {
		t.Errorf("matches = %d, want 2", len(matches))
	}
	if got := contextNumbers(contexts); got != "3 4 5" {
		t.Errorf("context lines = %q, want %q (none at or past the failed line 6)", got, "3 4 5")
	}
}

func TestReconstruct_ReadFailingOnceTheCapsMatchesAreHeldEndsThePass(t *testing.T) {
	path, starts := tenLineFile(t)
	failReconstructReadsAt(t, starts[6])

	matches, contexts, _, err := reconstructLines(ReconstructRequest{
		Source: pinForTest(t, path), Cached: recordsAt(starts, 2, 4, 6, 8, 10),
		Patterns: []string{"LINE"}, FileID: "f1", ContextAfter: 2, MaxMatches: 2,
	})

	if err != nil {
		t.Fatalf("error %v; no record is wanted once the cap's matches are held", err)
	}
	if len(matches) != 2 {
		t.Errorf("matches = %d, want 2", len(matches))
	}
	if got := contextNumbers(contexts); got != "3 4 5" {
		t.Errorf("context lines = %q, want %q", got, "3 4 5")
	}
}

// A trace answered from the cache whose read fails at a record's line
// lists the file as skipped and answers none of its matches.
func TestCacheHit_ReadFailingAtAStoredMatchSkipsTheFile(t *testing.T) {
	patterns := []string{"NEEDLE"}
	path, _, fresh := cacheFixture(t, patterns)
	offsets := fixtureLineOffsets(t, path)
	middle := fresh.Matches[len(fresh.Matches)/2].AbsoluteLineNumber
	failReconstructReadsAt(t, offsets[middle])

	resp := traceFromCache(t, path, patterns)

	if len(resp.Matches) != 0 {
		t.Errorf("matches = %d, want none from a file that failed", len(resp.Matches))
	}
	if len(resp.SkippedFiles) != 1 || resp.SkippedFiles[0] != path {
		t.Fatalf("skipped_files = %v, want [%s]", resp.SkippedFiles, path)
	}
	if len(resp.SkipReasons) != 1 || resp.SkipReasons[0].Reason == "" {
		t.Errorf("skip_reasons = %v, want the read's reason", resp.SkipReasons)
	}
}

// contextNumbers is the line numbers of lines, space separated.
func contextNumbers(lines []rxtypes.ContextLine) string {
	parts := make([]string, 0, len(lines))
	for _, l := range lines {
		parts = append(parts, itoa(l.AbsoluteLineNumber))
	}
	return strings.Join(parts, " ")
}
