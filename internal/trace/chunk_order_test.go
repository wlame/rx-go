package trace

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/wlame/rx-go/internal/testutil/traceanswer"
)

// A file's chunks are settled in file order as they are done, and a
// worker starts no chunk past the next one to settle while the results
// waiting for it hold more than RX_TRACE_PENDING_MB. Answers are the same
// whatever the setting.

// eightChunks writes a "line <n> …" file of eight chunks of 1 MiB and
// returns its path and its chunks.
func eightChunks(t *testing.T) (string, []FileTask) {
	t.Helper()
	t.Setenv("RX_MIN_CHUNK_SIZE_MB", "1")
	t.Setenv("RX_MAX_SUBPROCESSES", "8")
	path, _ := writeChunkedFixture(t, "app.log", 8<<20)
	tasks, err := CreateFileTasks(path)
	if err != nil {
		t.Fatalf("CreateFileTasks: %v", err)
	}
	if len(tasks) < 6 {
		t.Fatalf("fixture produced %d chunks; the test needs at least 6", len(tasks))
	}
	return path, tasks
}

func TestChunksInOrder_SettlesInFileOrderAndStartsNoChunkPastTheBudget(t *testing.T) {
	requireRipgrep(t)
	_, tasks := eightChunks(t)
	t.Setenv("RX_WORKERS", "4")
	const budget = 1 << 20

	// The first chunk is held until a worker waits for room: the chunks
	// after it are done and wait, so the budget is what stops the next.
	release := make(chan struct{})
	var once sync.Once
	type start struct {
		chunk, next int
		waiting     int64
	}
	var mu sync.Mutex
	var starts []start
	waitedForRoom := false
	setChunkOrderHooks(t, chunkOrderHooks{
		started: func(i, next int, waiting int64) {
			mu.Lock()
			starts = append(starts, start{i, next, waiting})
			everyOther := len(starts) == len(tasks) && i != 0
			mu.Unlock()
			// Without a bound every other chunk starts: let the first
			// go then, so the test fails instead of waiting for ever.
			if everyOther {
				once.Do(func() { close(release) })
			}
			if i == 0 {
				<-release
			}
		},
		waitsForRoom: func(int) {
			mu.Lock()
			waitedForRoom = true
			mu.Unlock()
			once.Do(func() { close(release) })
		},
	})

	var settled []int
	err := runChunksInOrder(context.Background(), chunkRun{
		tasks:        tasks,
		patternIDs:   map[string]string{"p1": "line"},
		patternOrder: []string{"p1"},
		pendingBytes: budget,
	}, func(i int, res ChunkResult) bool {
		if !res.Complete || len(res.Matches) == 0 {
			t.Errorf("chunk %d settled incomplete or empty", i)
		}
		settled = append(settled, i)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, chunk := range settled {
		if chunk != i {
			t.Fatalf("settled %v, want every chunk in file order", settled)
		}
	}
	if len(settled) != len(tasks) {
		t.Fatalf("settled %d chunks of %d", len(settled), len(tasks))
	}
	if !waitedForRoom {
		t.Fatal("no worker ever waited for room")
	}
	for _, s := range starts {
		if s.chunk != s.next && s.waiting > budget {
			t.Errorf("chunk %d started while chunk %d was next and %d bytes waited", s.chunk, s.next, s.waiting)
		}
	}
}

func TestChunksInOrder_TheAnswerIsTheSameWhateverTheBudget(t *testing.T) {
	requireRipgrep(t)
	path, _ := eightChunks(t)
	t.Setenv("RX_WORKERS", "4")
	for _, opts := range []Options{
		{NoCache: true},
		{NoCache: true, ContextBefore: 2, ContextAfter: 1},
	} {
		search := func(budget string) any {
			t.Setenv("RX_TRACE_PENDING_MB", budget)
			resp, err := New().RunWithOptions(context.Background(), []string{path}, []string{"NEEDLE", "line 7"}, opts)
			if err != nil {
				t.Fatal(err)
			}
			return resp
		}
		traceanswer.RequireSame(t, "budget 1 against 64", search("1"), search("64"))
	}
}

// Every trace reads RX_TRACE_PENDING_MB, with the integer rule's
// invalid_setting record for a bad value, --no-cache included. The value
// is this test's own, so no other test has had it warned already.
func TestTrace_ReadsTracePendingMB(t *testing.T) {
	requireRipgrep(t)
	path, _ := tenLineFile(t)
	t.Setenv("RX_TRACE_PENDING_MB", "pending-test")
	log := captureDefaultLog(t)

	traceOnce(t, path, []string{"LINE"}, Options{NoCache: true})

	if want := "invalid_setting name=RX_TRACE_PENDING_MB value=pending-test"; !strings.Contains(log.String(), want) {
		t.Errorf("log lacks %q:\n%s", want, log)
	}
}

// setChunkOrderHooks sets the hooks of runChunksInOrder for one test.
func setChunkOrderHooks(t *testing.T, hooks chunkOrderHooks) {
	t.Helper()
	original := chunkOrderTestHooks
	chunkOrderTestHooks = hooks
	t.Cleanup(func() { chunkOrderTestHooks = original })
}
