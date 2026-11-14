package trace

import (
	"context"
	"errors"
	"sync"

	"golang.org/x/sync/errgroup"
)

// chunkRun is the chunked scan of one plain file: its chunks, the
// search's patterns and flags, its cap, and the bound on the results
// waiting to settle.
type chunkRun struct {
	tasks                       []FileTask
	patternIDs                  map[string]string
	patternOrder                []string
	rgExtraArgs                 []string
	contextBefore, contextAfter int
	// maxResults is the cap still open for this file, nil for none.
	maxResults *int
	// pendingBytes is RX_TRACE_PENDING_MB in bytes: a worker starts no
	// chunk past the next one to settle while the results waiting hold
	// more. 0 sets no bound.
	pendingBytes int64
}

// chunkSettler takes chunk i's result, in file order: every chunk before
// i was taken already. It returns false to take no further chunk: the
// search stopped reading, and the chunks still running are stopped.
type chunkSettler func(i int, res ChunkResult) bool

// chunkOrderHooks are seams for tests of runChunksInOrder; production code
// leaves them nil. started runs as chunk i starts, with the next chunk to
// settle and the bytes of the results waiting then; waitsForRoom runs
// each time chunk i waits for the results waiting to shrink.
type chunkOrderHooks struct {
	started      func(i, next int, waiting int64)
	waitsForRoom func(i int)
}

// chunkOrderTestHooks are the hooks in force; only tests set them.
var chunkOrderTestHooks chunkOrderHooks

// pendingLineBytes is what a waiting line costs beside its text: its
// offsets, numbers and the slices that hold it.
const pendingLineBytes = 128

// pendingBytesOf is what a chunk's result holds while it waits: the text
// of its lines and pendingLineBytes a line.
func pendingBytesOf(res ChunkResult) int64 {
	var n int64
	for _, m := range res.Matches {
		n += int64(len(m.LineText)) + pendingLineBytes
	}
	for _, c := range res.Contexts {
		n += int64(len(c.LineText)) + pendingLineBytes
	}
	return n
}

// runChunksInOrder runs ProcessChunk over every chunk of run, at most
// workerLimit at a time, and hands each result to settle in file order
// as soon as it and every chunk before it are done. A chunk done before
// an earlier one waits; a worker starts no chunk past the next one to
// settle while the results waiting hold more than run.pendingBytes, so
// what waits stays within the bound plus one result per worker, and the
// next chunk always starts, so the scan never stalls.
//
// Failures follow ProcessAllChunks: a chunk that fails cancels the chunks
// after it and is never settled, the chunks before it are, and the error
// is a *partsFailedError; a pattern rg refuses cancels every chunk and
// comes back as it is. A chunk a cancel kept from starting (the cap, the
// caller) settles as an empty, incomplete result, as a chunk the cap cut
// short does.
func runChunksInOrder(ctx context.Context, run chunkRun, settle chunkSettler) error {
	if len(run.tasks) == 0 {
		return nil
	}
	// gctx ends every chunk: the cap's budget, a pattern error and a
	// settle that stops the reading cancel it.
	gctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// A plain errgroup.Group, not WithContext: a chunk's failure must not
	// cancel the chunks before it (prefixFailures).
	var g errgroup.Group
	g.SetLimit(workerLimit())
	failures := newPrefixFailures(len(run.tasks))
	order := newChunkOrder(len(run.tasks), settle)

	// One budget shared by every worker on this file. Nil when the caller
	// set no cap, in which case charging it is a no-op.
	var budget *MatchBudget
	if run.maxResults != nil {
		budget = NewMatchBudget(*run.maxResults, cancel)
	}

	for i, task := range run.tasks {
		g.Go(func() error {
			cctx, ok := failures.start(gctx, i)
			if !ok {
				// Not started: settled as an empty, incomplete result
				// unless a failure before it means it never settles.
				order.finish(i, ChunkResult{})
				return nil
			}
			defer failures.done(i)
			if !order.awaitRoom(cctx, i, run.pendingBytes) {
				order.finish(i, ChunkResult{})
				return nil
			}
			res, err := ProcessChunk(cctx, ChunkRequest{
				Task:          task,
				PatternIDs:    run.patternIDs,
				PatternOrder:  run.patternOrder,
				RgExtraArgs:   run.rgExtraArgs,
				ContextBefore: run.contextBefore,
				ContextAfter:  run.contextAfter,
				Budget:        budget,
			})
			// context.Canceled is a cancel on purpose (the cap, a
			// failure before this chunk, the caller): the chunk keeps
			// what it found before it, and its Complete flag tells the
			// caller its newline count is partial.
			if err != nil && !errors.Is(err, context.Canceled) {
				// A pattern rg refuses fails every chunk alike: stop them
				// all and hand the error up as it is.
				if errors.Is(err, ErrInvalidPattern) {
					cancel()
					return err
				}
				failures.fail(i, err)
				return nil
			}
			if order.finish(i, res) {
				// The reading stopped: no chunk still running is wanted.
				cancel()
			}
			return nil
		})
	}
	// The group's error is a pattern error, or nil: every other failure
	// is kept by failures, the first chunk's that failed.
	if err := g.Wait(); err != nil {
		return err
	}
	return failures.err()
}

// chunkOrder holds the results of a file's chunks that are done until
// every chunk before them is, and settles them in file order. Safe for
// the goroutines of the chunks.
type chunkOrder struct {
	mu sync.Mutex
	// next is the index of the next chunk to settle.
	next    int
	done    []bool
	results []ChunkResult
	// waiting is pendingBytesOf summed over the results done and not yet
	// settled.
	waiting int64
	// stopped is set once settle refused a chunk: nothing more settles.
	stopped bool
	// changed is closed, and replaced, whenever next or waiting changes,
	// which wakes every worker waiting for room (a broadcast that a
	// select can wait on beside a context, unlike sync.Cond).
	changed chan struct{}
	settle  chunkSettler
}

// newChunkOrder is the chunkOrder of n chunks, settled by settle.
func newChunkOrder(n int, settle chunkSettler) *chunkOrder {
	return &chunkOrder{
		done:    make([]bool, n),
		results: make([]ChunkResult, n),
		changed: make(chan struct{}),
		settle:  settle,
	}
}

// awaitRoom returns once chunk i may start: it is the next to settle, or
// the results waiting hold at most budget (0: no bound). It returns false
// when ctx ends first or the settling stopped.
func (o *chunkOrder) awaitRoom(ctx context.Context, i int, budget int64) bool {
	for {
		o.mu.Lock()
		if o.stopped {
			o.mu.Unlock()
			return false
		}
		if i == o.next || budget <= 0 || o.waiting <= budget {
			next, waiting := o.next, o.waiting
			o.mu.Unlock()
			if hook := chunkOrderTestHooks.started; hook != nil {
				hook(i, next, waiting)
			}
			return true
		}
		changed := o.changed
		o.mu.Unlock()
		if hook := chunkOrderTestHooks.waitsForRoom; hook != nil {
			hook(i)
		}
		// Go note: select waits for whichever comes first, a change of
		// the results waiting or the end of the chunk's context.
		select {
		case <-changed:
		case <-ctx.Done():
			return false
		}
	}
}

// finish records chunk i's result and settles every chunk done from the
// next one on, in order. It reports whether the settling has stopped.
//
// INVARIANT: settle runs under o.mu, so the chunks are settled one at a
// time and in file order whichever goroutine finished them.
func (o *chunkOrder) finish(i int, res ChunkResult) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.stopped {
		return true
	}
	o.results[i], o.done[i] = res, true
	o.waiting += pendingBytesOf(res)
	for o.next < len(o.done) && o.done[o.next] && !o.stopped {
		taken := o.results[o.next]
		o.results[o.next] = ChunkResult{}
		o.waiting -= pendingBytesOf(taken)
		if !o.settle(o.next, taken) {
			o.stopped = true
		}
		o.next++
	}
	close(o.changed)
	o.changed = make(chan struct{})
	return o.stopped
}
