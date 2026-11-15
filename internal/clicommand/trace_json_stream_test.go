package clicommand

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/wlame/rx-go/internal/trace"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

func TestWriteGate_ASignalBeforeTheFirstByteCancelsAndNothingIsWritten(t *testing.T) {
	var gate writeGate
	canceled, stopped := false, false
	gate.signal(func() { canceled = true }, func() { stopped = true })
	if !canceled || stopped {
		t.Fatalf("canceled %v, stopped %v; want the search canceled", canceled, stopped)
	}
	if gate.begin() {
		t.Fatal("the document may begin after the cancel")
	}
}

func TestWriteGate_ASignalAfterTheFirstByteStopsTheReading(t *testing.T) {
	var gate writeGate
	if !gate.begin() {
		t.Fatal("the first write was refused")
	}
	canceled, stopped := false, false
	gate.signal(func() { canceled = true }, func() { stopped = true })
	if canceled || !stopped {
		t.Fatalf("canceled %v, stopped %v; want the reading stopped, no cancel", canceled, stopped)
	}
	if !gate.begin() {
		t.Fatal("a write after the signal was refused")
	}
}

// requireSameDocument fails unless got and want parse to the same JSON.
func requireSameDocument(t *testing.T, got, want []byte) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("the document does not parse: %v\n%s", err, got)
	}
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatalf("want: %v", err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("documents differ:\n%s\nwant\n%s", got, want)
	}
}

// A document written as the search settles is the document written
// after it, as parsed JSON.
func TestStreamedTraceJSON_IsTheDocumentWrittenAfterTheSearch(t *testing.T) {
	line := func(n int) *string { s := "line <tag> & more"; return &s }
	two := 2
	resp := &rxtypes.TraceResponse{
		RequestID: "req-1", Path: []string{"a.log"}, Patterns: map[string]string{"p1": "line"},
		Files: map[string]string{"f1": "a.log"}, Time: 0.25,
		Matches: []rxtypes.Match{
			{Pattern: "p1", File: "f1", Offset: 0, AbsoluteLineNumber: 1, RelativeLineNumber: &two, LineText: line(1)},
			{Pattern: "p1", File: "f1", Offset: 18, AbsoluteLineNumber: 2, LineText: line(2)},
			{Pattern: "p1", File: "f1", Offset: 36, AbsoluteLineNumber: 3, LineText: line(3)},
		},
		ScannedFiles: []string{}, SkippedFiles: []string{"b.log"},
		SkipReasons: []rxtypes.SkippedFile{{Path: "b.log", Reason: "not searched in full: the search was interrupted; the matches found before are kept"}},
		MaxResults:  &two, FileChunks: map[string]int{"f1": 1},
		ContextLines: map[string][]rxtypes.ContextLine{"p1:f1:0": {{RelativeLineNumber: 1, AbsoluteLineNumber: 1, LineText: "x"}}},
	}
	var want bytes.Buffer
	if err := writeTraceJSON(&want, resp); err != nil {
		t.Fatal(err)
	}
	head := trace.AnswerHead{RequestID: resp.RequestID, Path: resp.Path, Patterns: resp.Patterns, Files: resp.Files}

	var got bytes.Buffer
	stream := &streamedTraceJSON{out: &got, gate: &writeGate{}}
	stream.settled(head, resp.Matches[:1])
	stream.settled(head, nil)
	stream.settled(head, resp.Matches[1:])
	if err := stream.finish(resp); err != nil {
		t.Fatal(err)
	}
	requireSameDocument(t, got.Bytes(), want.Bytes())

	// No match settled: the whole document is written at the end.
	empty := *resp
	empty.Matches = []rxtypes.Match{}
	want.Reset()
	if err := writeTraceJSON(&want, &empty); err != nil {
		t.Fatal(err)
	}
	got.Reset()
	stream = &streamedTraceJSON{out: &got, gate: &writeGate{}}
	if err := stream.finish(&empty); err != nil {
		t.Fatal(err)
	}
	requireSameDocument(t, got.Bytes(), want.Bytes())
}

// signalOnFirstWrite is a stdout whose first write is followed by a
// signal: it cancels the command's context and waits until the signal
// was handled, as a Ctrl-C landing right after the first byte.
type signalOnFirstWrite struct {
	bytes.Buffer
	cancel  context.CancelFunc
	handled chan struct{}
	writes  int
	// unhandled is set when no signal was handled after the first write.
	unhandled bool
}

func (w *signalOnFirstWrite) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	w.writes++
	if w.writes == 1 {
		w.cancel()
		// The guard turns a signal nobody handles into a failure
		// instead of a test that never ends; a handled one returns
		// at once.
		select {
		case <-w.handled:
		case <-time.After(10 * time.Second):
			w.unhandled = true
		}
	}
	return n, err
}

// handleSignals makes afterSignalHandled close a channel, for one test.
func handleSignals(t *testing.T) chan struct{} {
	t.Helper()
	handled := make(chan struct{})
	original := afterSignalHandled
	afterSignalHandled = func() { close(handled) }
	t.Cleanup(func() { afterSignalHandled = original })
	return handled
}

// threeLogs writes three small logs whose every line matches LINE.
func threeLogs(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	var paths []string
	for _, name := range []string{"a.log", "b.log", "c.log"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("LINE 1 one\nLINE 2 two\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	return paths
}

func requireRg(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("rg"); err != nil {
		t.Fatal("rg is required")
	}
}

func TestTraceJSON_ASignalAfterTheFirstByteFinishesTheDocumentWithWhatSettled(t *testing.T) {
	requireRg(t)
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	paths := threeLogs(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	out := &signalOnFirstWrite{cancel: cancel, handled: handleSignals(t)}

	cmd := NewTraceCommand(out)
	cmd.SetArgs(append([]string{"-e", "LINE", "--json"}, paths...))
	if err := cmd.ExecuteContext(ctx); err != nil {
		t.Fatalf("trace: %v", err)
	}
	if out.unhandled {
		t.Fatal("the signal after the first write was not handled within 10 s")
	}
	var resp rxtypes.TraceResponse
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("the document does not parse: %v\n%s", err, out.String())
	}
	if len(resp.Matches) != 2 || resp.Matches[0].File != "f1" || resp.Matches[1].AbsoluteLineNumber != 2 {
		t.Fatalf("matches %+v, want the first file's two lines", resp.Matches)
	}
	if len(resp.SkipReasons) != 2 {
		t.Fatalf("skip_reasons %+v, want the two files not reached", resp.SkipReasons)
	}
	for i, path := range paths[1:] {
		want := "not searched in full: the search was interrupted; the matches found before are kept"
		if got := resp.SkipReasons[i]; got.Path != path || got.Reason != want {
			t.Fatalf("skip_reasons[%d] = %+v, want %s interrupted", i, got, path)
		}
	}
	if entries, _ := filepath.Glob(filepath.Join(os.Getenv("RX_CACHE_DIR"), "trace_cache", "*", "*")); len(entries) != 0 {
		t.Fatalf("trace cache entries %v", entries)
	}
}

func TestTraceJSON_ASignalBeforeTheFirstByteCancelsAndPrintsNothing(t *testing.T) {
	requireRg(t)
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	paths := threeLogs(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer

	cmd := NewTraceCommand(&out)
	cmd.SetArgs(append([]string{"-e", "LINE", "--json"}, paths...))
	err := cmd.ExecuteContext(ctx)
	if err == nil || ctx.Err() == nil {
		t.Fatalf("err %v, want the cancel", err)
	}
	if out.Len() != 0 {
		t.Fatalf("stdout %q, want nothing", out.String())
	}
}
