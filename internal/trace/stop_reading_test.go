package trace

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/wlame/rx-go/internal/config"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// A search asked to stop reading (Options.StopReading) answers with what
// it settled: the file being read keeps the chunks it settled, numbered,
// and it and every file not reached are listed as interrupted, with no
// trace-cache entry and no OnFile.

// threeFiles is a chunked "line <n> …" file and two small ones beside
// it, in a fresh trace cache that writes every complete scan.
func threeFiles(t *testing.T) (first string, text []byte, tasks []FileTask, others []string) {
	t.Helper()
	first, text, tasks = chunkedLinesFile(t)
	t.Setenv("RX_LARGE_FILE_MB", "1")
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	dir := filepath.Dir(first)
	for _, name := range []string{"b.log", "c.log"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("line 1 NEEDLE here\nline 2 more\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		others = append(others, path)
	}
	return first, text, tasks, others
}

// requireInterrupted fails unless resp lists exactly paths, in order,
// each as interrupted.
func requireInterrupted(t *testing.T, resp *rxtypes.TraceResponse, paths ...string) {
	t.Helper()
	if len(resp.SkipReasons) != len(paths) {
		t.Fatalf("skip_reasons %+v, want %v interrupted", resp.SkipReasons, paths)
	}
	for i, path := range paths {
		if got := resp.SkipReasons[i]; got.Path != path || got.Reason != reasonInterrupted {
			t.Fatalf("skip_reasons[%d] = %+v, want %s interrupted", i, got, path)
		}
	}
}

func TestStopReading_TheFileBeingReadKeepsTheChunksItSettled(t *testing.T) {
	requireRipgrep(t)
	first, text, tasks, others := threeFiles(t)
	stop := make(chan struct{})
	var once sync.Once
	counter := &fileCounter{}
	opts := Options{HookFirer: counter, StopReading: stop, afterChunkSettled: func(path string, chunk int) {
		if path == first && chunk == 0 {
			once.Do(func() { close(stop) })
		}
	}}

	resp, err := New().RunWithOptions(context.Background(), append([]string{first}, others...), []string{"NEEDLE"}, opts)
	if err != nil {
		t.Fatal(err)
	}
	requireMatchesAt(t, resp, needleLinesBefore(text, tasks[1].Offset))
	requireInterrupted(t, resp, append([]string{first}, others...)...)
	if counter.files != 0 {
		t.Fatalf("OnFile fired %d times, want none", counter.files)
	}
	if entries, _ := filepath.Glob(filepath.Join(config.GetTraceCacheDir(), "*", "*")); len(entries) != 0 {
		t.Fatalf("trace cache entries %v, want none", entries)
	}
}

func TestStopReading_AFileReadWholeBeforeTheStopIsAnsweredWhole(t *testing.T) {
	requireRipgrep(t)
	first, text, _, others := threeFiles(t)
	stop := make(chan struct{})
	opts := Options{StopReading: stop, afterScan: func(path string) {
		if path == first {
			close(stop)
		}
	}}

	resp, err := New().RunWithOptions(context.Background(), append([]string{first}, others...), []string{"NEEDLE"}, opts)
	if err != nil {
		t.Fatal(err)
	}
	requireMatchesAt(t, resp, needleLinesBefore(text, int64(len(text))))
	requireInterrupted(t, resp, others...)
	if entries, _ := filepath.Glob(filepath.Join(config.GetTraceCacheDir(), "*", "*")); len(entries) != 1 {
		t.Fatalf("trace cache entries %v, want the first file's", entries)
	}
}

// The matches Settled is given, call after call, are the answer's
// matches, whatever the patterns, the context and the cap.
func TestSettled_GivesTheAnswersMatchesInOrder(t *testing.T) {
	requireRipgrep(t)
	first, _, _, others := threeFiles(t)
	paths := append([]string{first}, others...)
	limit := 1500
	for _, opts := range []Options{
		{NoCache: true},
		{NoCache: true, ContextBefore: 1, ContextAfter: 2},
		{NoCache: true, MaxResults: &limit},
	} {
		for _, patterns := range [][]string{{"NEEDLE"}, {"NEEDLE", "line 1"}} {
			var given []rxtypes.Match
			heads := map[string]bool{}
			opts.Settled = func(head AnswerHead, matches []rxtypes.Match) {
				encoded, _ := json.Marshal(head)
				heads[string(encoded)] = true
				given = append(given, matches...)
			}
			resp, err := New().RunWithOptions(context.Background(), paths, patterns, opts)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := json.Marshal(given)
			want, _ := json.Marshal(resp.Matches)
			if string(got) != string(want) {
				t.Fatalf("%v %+v: Settled gave %d matches, the answer holds %d, or another order",
					patterns, opts.MaxResults, len(given), len(resp.Matches))
			}
			wantHead, _ := json.Marshal(AnswerHead{RequestID: resp.RequestID, Path: resp.Path, Patterns: resp.Patterns, Files: resp.Files})
			if len(heads) != 1 || !heads[string(wantHead)] {
				t.Fatalf("heads %v, want only %s", heads, wantHead)
			}
		}
	}
}
