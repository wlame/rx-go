package trace

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/wlame/rx-go/internal/config"
	sandbox "github.com/wlame/rx-go/internal/paths"
	"github.com/wlame/rx-go/internal/seekable"
	"github.com/wlame/rx-go/internal/testutil/seekablefile"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// A file whose read fails after some of its chunks were searched keeps
// the matches of those chunks, numbered as a whole read numbers them,
// and is listed as not searched in full with the failure's own reason.
// A failure in the file's first chunk keeps nothing.

// chunkReadFailingFrom is a chunk's file whose reads fail with EIO from
// failFrom on: a read that reaches past it gives the bytes before it
// and the error, as io.ReaderAt asks of a short read.
type chunkReadFailingFrom struct {
	*os.File
	failFrom int64
}

// ReadAt reads below failFrom and fails at or past it.
func (f *chunkReadFailingFrom) ReadAt(p []byte, off int64) (int, error) {
	eio := &os.PathError{Op: "read", Path: f.Name(), Err: syscall.EIO}
	if off >= f.failFrom {
		return 0, eio
	}
	if room := f.failFrom - off; int64(len(p)) > room {
		n, err := f.File.ReadAt(p[:room], off)
		if err != nil {
			return n, err
		}
		return n, eio
	}
	return f.File.ReadAt(p, off)
}

// failChunkReadsFrom makes every chunk read of the test go through a
// chunkReadFailingFrom that fails from failFrom on.
func failChunkReadsFrom(t *testing.T, failFrom int64) {
	t.Helper()
	original := openChunkFile
	openChunkFile = func(src sandbox.Pinned) (chunkFile, error) {
		f, err := src.Open()
		if err != nil {
			return nil, err
		}
		return &chunkReadFailingFrom{File: f, failFrom: failFrom}, nil
	}
	t.Cleanup(func() { openChunkFile = original })
}

// chunkedLinesFile writes a "line <n> …" file of about four chunks of
// 1 MiB (every tenth line holds NEEDLE) and returns its path, its text
// and its chunks.
func chunkedLinesFile(t *testing.T) (string, []byte, []FileTask) {
	t.Helper()
	t.Setenv("RX_MIN_CHUNK_SIZE_MB", "1")
	t.Setenv("RX_MAX_SUBPROCESSES", "4")
	path, _ := writeChunkedFixture(t, "app.log", 4<<20)
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tasks, err := CreateFileTasks(path)
	if err != nil {
		t.Fatalf("CreateFileTasks: %v", err)
	}
	if len(tasks) < 4 {
		t.Fatalf("fixture produced %d chunks; the test needs at least 4", len(tasks))
	}
	return path, text, tasks
}

// needleLinesBefore returns the offset and line number of every NEEDLE
// line of text that starts before end.
func needleLinesBefore(text []byte, end int64) map[int64]int {
	want := map[int64]int{}
	var at int64
	for n, line := range bytes.SplitAfter(text, []byte("\n")) {
		if at >= end || len(line) == 0 {
			break
		}
		if bytes.Contains(line, []byte("NEEDLE")) {
			want[at] = n + 1
		}
		at += int64(len(line))
	}
	return want
}

// requireMatchesAt fails unless resp's matches are exactly want (offset
// to line number), each numbered in both fields by the number its own
// text names.
func requireMatchesAt(t *testing.T, resp *rxtypes.TraceResponse, want map[int64]int) {
	t.Helper()
	if len(resp.Matches) != len(want) {
		t.Fatalf("%d matches, want %d", len(resp.Matches), len(want))
	}
	for _, m := range resp.Matches {
		line, ok := want[m.Offset]
		if !ok {
			t.Fatalf("match at offset %d is not a line before the failure", m.Offset)
		}
		if m.AbsoluteLineNumber != line || lineNumberFromText(t, *m.LineText) != line {
			t.Fatalf("offset %d: absolute_line_number %d, text %q, want line %d",
				m.Offset, m.AbsoluteLineNumber, *m.LineText, line)
		}
		if m.RelativeLineNumber == nil || *m.RelativeLineNumber != line {
			t.Fatalf("offset %d: relative_line_number %v, want %d", m.Offset, m.RelativeLineNumber, line)
		}
	}
}

func TestPartWay_ReadFailingInTheThirdChunkKeepsTheChunksBefore(t *testing.T) {
	requireRipgrep(t)
	path, text, tasks := chunkedLinesFile(t)
	third := tasks[2]
	failChunkReadsFrom(t, third.Offset+third.Count/2)

	for _, window := range []int{0, 2} {
		resp, err := New().RunWithOptions(context.Background(), []string{path}, []string{"NEEDLE"},
			Options{NoCache: true, ContextBefore: window, ContextAfter: window})
		if err != nil {
			t.Fatalf("window %d: %v", window, err)
		}
		requireMatchesAt(t, resp, needleLinesBefore(text, third.Offset))
		wantReason := "not searched in full: cannot be read; the matches before the failure are kept"
		if len(resp.SkipReasons) != 1 || resp.SkipReasons[0].Path != path || resp.SkipReasons[0].Reason != wantReason {
			t.Fatalf("window %d: skip_reasons %+v, want %q for %s", window, resp.SkipReasons, wantReason, path)
		}
		// The window of every match kept is in context_lines, numbered.
		if len(resp.ContextLines) != len(resp.Matches) {
			t.Fatalf("window %d: %d windows for %d matches", window, len(resp.ContextLines), len(resp.Matches))
		}
		for key, lines := range resp.ContextLines {
			if len(lines) != 2*window+1 {
				t.Fatalf("window %d: %s holds %d lines", window, key, len(lines))
			}
			for _, line := range lines {
				if line.AbsoluteLineNumber != lineNumberFromText(t, line.LineText) {
					t.Fatalf("window %d: %s: line %d holds %q", window, key, line.AbsoluteLineNumber, line.LineText)
				}
			}
		}
	}
}

func TestPartWay_ReadFailingInTheFirstChunkKeepsNothing(t *testing.T) {
	requireRipgrep(t)
	path, _, _ := chunkedLinesFile(t)
	failChunkReadsFrom(t, 100)

	resp, err := New().RunWithOptions(context.Background(), []string{path}, []string{"NEEDLE"}, Options{NoCache: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Matches) != 0 {
		t.Fatalf("%d matches, want none", len(resp.Matches))
	}
	if len(resp.SkipReasons) != 1 || resp.SkipReasons[0].Reason != sandbox.ReasonUnreadable {
		t.Fatalf("skip_reasons %+v, want %q", resp.SkipReasons, sandbox.ReasonUnreadable)
	}
}

// A file whose read failed part-way is no file read for OnFile, and its
// scan is never written to the trace cache.
func TestPartWay_AFileFailingPartWayFiresNoOnFileAndWritesNoEntry(t *testing.T) {
	requireRipgrep(t)
	path, _, tasks := chunkedLinesFile(t)
	t.Setenv("RX_LARGE_FILE_MB", "1")
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	failChunkReadsFrom(t, tasks[2].Offset)
	counter := &fileCounter{}

	resp, err := New().RunWithOptions(context.Background(), []string{path}, []string{"NEEDLE"},
		Options{HookFirer: counter})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Matches) == 0 || len(resp.SkippedFiles) != 1 {
		t.Fatalf("%d matches, skipped %v: want the first chunks' matches and the file skipped", len(resp.Matches), resp.SkippedFiles)
	}
	if counter.files != 0 {
		t.Fatalf("OnFile fired %d times, want none", counter.files)
	}
	if entries, _ := filepath.Glob(filepath.Join(config.GetTraceCacheDir(), "*", "*")); len(entries) != 0 {
		t.Fatalf("trace cache entries %v, want none", entries)
	}
}

// A seekable file whose read fails in its third batch of frames keeps
// the matches of the first two batches, numbered from their frames.
func TestPartWay_SeekableReadFailingInTheThirdBatchKeepsTheBatchesBefore(t *testing.T) {
	requireRipgrep(t)
	var text []byte
	for n := 1; len(text) < 700_000; n++ {
		kind := "filler"
		if n%10 == 0 {
			kind = "NEEDLE"
		}
		text = append(text, fmt.Sprintf("line %d %s %s\n", n, kind, strings.Repeat("x", 40))...)
	}
	const frameBytes = 2000
	path := filepath.Join(t.TempDir(), "app.log.zst")
	seekablefile.Write(t, path, seekablefile.SplitEvery(text, frameBytes))
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := f.Stat()
	table, err := seekable.ReadSeekTable(f, info.Size())
	_ = f.Close()
	if err != nil || table.NumFrames < 3*framesPerBatch {
		t.Fatalf("%v: %d frames, the test needs at least %d", err, table.NumFrames, 3*framesPerBatch)
	}
	failChunkReadsFrom(t, table.Frames[framesPerBatch*5/2].CompressedOffset)

	resp, err := New().RunWithOptions(context.Background(), []string{path}, []string{"NEEDLE"},
		Options{NoCache: true, ContextBefore: 1, ContextAfter: 1})
	if err != nil {
		t.Fatal(err)
	}
	requireMatchesAt(t, resp, needleLinesBefore(text, int64(2*framesPerBatch*frameBytes)))
	wantReason := "not searched in full: cannot be read; the matches before the failure are kept"
	if len(resp.SkipReasons) != 1 || resp.SkipReasons[0].Reason != wantReason {
		t.Fatalf("skip_reasons %+v, want %q", resp.SkipReasons, wantReason)
	}
	for key, lines := range resp.ContextLines {
		for _, line := range lines {
			if line.AbsoluteLineNumber != lineNumberFromText(t, line.LineText) {
				t.Fatalf("%s: line %d holds %q", key, line.AbsoluteLineNumber, line.LineText)
			}
		}
	}
}

// With several patterns, a line no pattern alone matches leaves out its
// chunk and every later one; the chunks before it stay, and the file is
// not reported to OnFile.
func TestPartWay_ALineNoPatternCanBeCreditedWithKeepsTheChunksBefore(t *testing.T) {
	requireRipgrep(t)
	path, text, tasks := chunkedLinesFile(t)
	other := filepath.Join(filepath.Dir(path), "other.log")
	if err := os.WriteFile(other, []byte("line 1 ALSO here\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A NEEDLE line in the middle of the third chunk, edited after the
	// scan so that no pattern matches it when its patterns are decided.
	third := tasks[2]
	at := int64(bytes.Index(text[third.Offset+third.Count/2:], []byte("NEEDLE"))) + third.Offset + third.Count/2
	edit := func(string) {
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = f.Close() }()
		if _, err := f.WriteAt([]byte("needle"), at); err != nil {
			t.Error(err)
		}
	}
	setLineLimits(t, 16, 100)
	counter := &fileCounter{}
	opts := Options{NoCache: true, HookFirer: counter, afterScan: func(p string) {
		if p == path {
			edit(p)
		}
	}}
	resp, err := New().RunWithOptions(context.Background(), []string{path, other}, []string{"NEEDLE", "ALSO"}, opts)
	if err != nil {
		t.Fatal(err)
	}
	var inFirst []rxtypes.Match
	inOther := 0
	for _, m := range resp.Matches {
		if m.File == "f1" {
			inFirst = append(inFirst, m)
		} else {
			inOther++
		}
	}
	want := needleLinesBefore(text, third.Offset)
	if len(inFirst) != len(want) || inOther != 1 {
		t.Fatalf("%d matches of the first file, %d of the other; want %d and 1", len(inFirst), inOther, len(want))
	}
	for _, m := range inFirst {
		if want[m.Offset] != m.AbsoluteLineNumber {
			t.Fatalf("offset %d: line %d, want %d", m.Offset, m.AbsoluteLineNumber, want[m.Offset])
		}
	}
	wantReason := "not searched in full: a matched line matches none of the patterns alone, so which pattern it belongs to cannot be told; the matches before the failure are kept"
	if len(resp.SkipReasons) != 1 || resp.SkipReasons[0].Reason != wantReason {
		t.Fatalf("skip_reasons %+v, want %q", resp.SkipReasons, wantReason)
	}
	if counter.files != 1 {
		t.Fatalf("OnFile fired %d times, want once (the other file)", counter.files)
	}
	if strings.Contains(resp.SkipReasons[0].Path, "other") {
		t.Fatalf("the other file was skipped: %+v", resp.SkipReasons)
	}
}
