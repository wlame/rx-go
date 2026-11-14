package trace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/wlame/rx-go/internal/config"
	sandbox "github.com/wlame/rx-go/internal/paths"
	"github.com/wlame/rx-go/internal/prometheus"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// ============================================================================
// Hook firer interface
// ============================================================================

// FileInfo is the bundle of per-file scan metadata passed to HookFirer.
// Kept separate from rxtypes.FileScannedPayload so the trace package
// doesn't know about JSON shape — that concern lives in internal/hooks.
type FileInfo struct {
	FileSizeBytes int64
	ScanTimeMS    int
	MatchesCount  int
}

// MatchInfo is the per-match bundle passed to HookFirer.OnMatch.
// Separate from rxtypes.Match so the hook package can format payloads
// without importing the full trace.Match shape.
type MatchInfo struct {
	Pattern string
	// Offset is the byte offset of the matched line in the file's text.
	Offset int64
	// LineNumber is the line's 1-based number in the file, or -1 when
	// the scan could not count it; never a chunk-relative number.
	LineNumber int64
}

// HookFirer is the interface the trace engine uses to notify webhooks
// as matches/files complete. It's intentionally abstracted so the
// trace package can be tested without any HTTP stack in scope.
//
// The webhook implementation is hooks.Dispatcher in internal/hooks.
// The default is NoopHookFirer, which is also what CLI `rx trace` uses
// when no hook is configured (no RX_HOOK_* env vars set).
//
// Implementations are fire-and-forget: a single POST per event, a 3 s
// timeout and no retries. The engine does NOT
// block on Hook calls; implementations must enqueue work on a channel
// or spawn a goroutine before returning.
type HookFirer interface {
	// OnFile is called once per file read, scanned or answered from the
	// trace cache, with its match count, in the order the files were
	// read. With one pattern it is called as each file's read ends. With
	// several, the count is known only once the patterns of the file's
	// matched lines are decided, which is done for a group of up to
	// settleEveryFiles files or settleEveryBytes of matched text at a
	// time, so a call can trail the read of its file by that much.
	OnFile(ctx context.Context, path string, info FileInfo)
	// OnMatch is called once per match of the result, after the scan,
	// in the result's order, with the result's absolute line number (-1
	// where it is unknown). It can be called many times in a row;
	// implementations that cannot buffer should drop events rather
	// than block the engine.
	OnMatch(ctx context.Context, path string, match MatchInfo)
}

// NoopHookFirer is the zero-value / default implementation. It drops
// every event silently. Used by tests and by the CLI when no hooks
// are configured.
type NoopHookFirer struct{}

// OnFile implements HookFirer.
func (NoopHookFirer) OnFile(context.Context, string, FileInfo) {}

// OnMatch implements HookFirer.
func (NoopHookFirer) OnMatch(context.Context, string, MatchInfo) {}

// ============================================================================
// Chunk processing — the hot loop
// ============================================================================

// MatchRaw is the worker's intermediate result. One entry per matched
// line per chunk — before the engine applies pattern-identification to
// produce final rxtypes.Match records.
//
// AbsoluteOffset is the BYTE offset of the matched line's first byte
// in the ORIGINAL file (not in the chunk's substream). The worker
// computes this by adding task.Offset to rg's reported chunk-local
// absolute_offset, then filters out matches that lie outside the
// task's designated range to avoid duplicate hits at chunk boundaries.
// The filter is a single per-match range-containment check at the
// accept point, with no cross-worker coordination and no post-merge
// dedup pass.
type MatchRaw struct {
	Offset int64
	// End is where the line ends in the file's text: the offset one past
	// its last byte, its line break included, which is where the next
	// line starts. Context windows link lines through it.
	End        int64
	LineNumber int
	// AbsoluteLine is the line's number in the whole file when the
	// scanner knew it, and 0 when it did not. The chunked path leaves
	// it 0 and the engine derives the number from the per-chunk
	// newline counts; the seekable path fills it in from the per-frame
	// counts, which are the only way to place a frame in the file.
	AbsoluteLine int
	LineText     string
	// LineTextTruncated is true when LineText holds only the first
	// RX_MAX_LINE_TEXT_BYTES bytes of the line.
	LineTextTruncated bool
	Submatches        []rxtypes.Submatch
	// SubmatchesTruncated is true when Submatches may leave some of the
	// line's submatches out (see RgMatchData.SubmatchesTruncated).
	SubmatchesTruncated bool
	IsCompressed        bool
	// FrameIndex is the seekable-zstd frame that holds the match. Only
	// the seekable path sets it; elsewhere it is 0 and means nothing.
	FrameIndex int
	// Part is the part of the file's read that found the line: its chunk
	// of a plain file, its batch of a seekable file's frames, its piece
	// of a compressed stream. A failure in a part keeps the lines of the
	// parts before it (see failedPartWay and settleFiles).
	Part int
	// lineBreak is the line break LineText was reported without: "\n",
	// "\r\n", or "" for a last line without one or a cut line. Deciding
	// which patterns match the line feeds the line again with it (see
	// creditPatterns), so a pattern such as `\r$` sees what the scan saw.
	lineBreak string
}

// ContextRaw mirrors MatchRaw for context lines.
type ContextRaw struct {
	Offset            int64
	End               int64 // see MatchRaw.End
	LineNumber        int
	AbsoluteLine      int // see MatchRaw.AbsoluteLine; 0 when unknown
	LineText          string
	LineTextTruncated bool // see MatchRaw.LineTextTruncated
}

// rawMatchLine builds the MatchRaw for the line of a match event that
// starts at offset in the file's text and has number lineNumber, as the
// caller counts them. Submatches are added by withSubmatches when the
// match is reported as one.
func rawMatchLine(d *RgMatchData, offset int64, lineNumber int) MatchRaw {
	text := reportedLineText(d.Lines)
	return MatchRaw{
		Offset:            offset,
		End:               offset + int64(d.Lines.Size),
		LineNumber:        lineNumber,
		LineText:          text,
		LineTextTruncated: d.Lines.Truncated,
		lineBreak:         d.Lines.Text[len(text):],
	}
}

// withSubmatches adds a match event's submatches to its line. They are
// the spans of every pattern of the search run as one alternation; the
// engine replaces them with each credited pattern's own (creditPatterns).
func (m MatchRaw) withSubmatches(d *RgMatchData) MatchRaw {
	m.Submatches = submatchesOf(d)
	m.SubmatchesTruncated = d.SubmatchesTruncated
	return m
}

// submatchesOf converts a match event's submatches to the answer's form.
func submatchesOf(d *RgMatchData) []rxtypes.Submatch {
	subs := make([]rxtypes.Submatch, len(d.Submatches))
	for i, sm := range d.Submatches {
		subs[i] = rxtypes.Submatch{Text: sm.Text(), Start: sm.Start, End: sm.End}
	}
	return subs
}

// rawContextLine builds the ContextRaw for the line of a context event,
// placed as rawMatchLine places a match's.
func rawContextLine(d *RgContextData, offset int64, lineNumber int) ContextRaw {
	return ContextRaw{
		Offset:            offset,
		End:               offset + int64(d.Lines.Size),
		LineNumber:        lineNumber,
		LineText:          reportedLineText(d.Lines),
		LineTextTruncated: d.Lines.Truncated,
	}
}

// reportedLineText is a line's text as an answer reports it: without
// its line break. A cut text has no break to strip, and is left alone:
// under multiline search a line break inside the text can end up last.
func reportedLineText(t RgText) string {
	if t.Truncated {
		return t.Text
	}
	return trimTrailingNewline(t.Text)
}

// matchAsContext reports a match as a line of the windows around it.
//
// A result cap can leave a scan holding matches it does not report: a
// match the cap cut, or one whose own window the scan stopped before
// reading. Each is still a line of an earlier match's window, so it is
// kept as a context line, with the same offset, numbers and text a
// trace without the cap gives that line.
func matchAsContext(m MatchRaw) ContextRaw {
	return ContextRaw{
		Offset:            m.Offset,
		End:               m.End,
		LineNumber:        m.LineNumber,
		AbsoluteLine:      m.AbsoluteLine,
		LineText:          m.LineText,
		LineTextTruncated: m.LineTextTruncated,
	}
}

// matchesAsContext moves the last n matches into contexts, as context
// lines, and returns both slices.
func matchesAsContext(matches []MatchRaw, contexts []ContextRaw, n int) ([]MatchRaw, []ContextRaw) {
	keep := len(matches) - n
	for _, m := range matches[keep:] {
		contexts = append(contexts, matchAsContext(m))
	}
	return matches[:keep], contexts
}

// recordWorkerOutcome counts one finished worker task (a chunk, a
// compressed stream or a batch of seekable frames) by the error it
// returned: completed when there was none, failed when there was one,
// and neither when it was context.Canceled. A cancel is how a
// max_results cap, or a request abandoned by its caller, stops the work
// still running; nothing failed. The helpers are no-ops in CLI mode.
func recordWorkerOutcome(err error) {
	switch {
	case err == nil:
		prometheus.IncWorkerTasksCompleted()
	case errors.Is(err, context.Canceled):
		// Stopped on purpose: counted as neither.
	default:
		prometheus.IncWorkerTasksFailed()
	}
}

// chunkFile is what a chunk's scan reads its bytes from: an opened file,
// read by position (ReadAt is goroutine-safe on *os.File).
type chunkFile interface {
	io.ReaderAt
	io.Closer
}

// openChunkFile opens the file a chunk's scan reads, through the pin the
// trace checked. A variable so a test can hand the scan a file whose
// reads fail from a chosen offset on; production code never changes it.
var openChunkFile = func(src sandbox.Pinned) (chunkFile, error) {
	return src.Open()
}

// ChunkRequest is one unit of work for ProcessChunk.
type ChunkRequest struct {
	Task          FileTask
	PatternIDs    map[string]string
	PatternOrder  []string
	RgExtraArgs   []string
	ContextBefore int
	ContextAfter  int
	// Budget is the shared match cap for the whole scan, or nil when
	// the caller set no cap. See MatchBudget.
	Budget *MatchBudget
}

// ChunkResult is what one chunk scan produces.
type ChunkResult struct {
	Matches  []MatchRaw
	Contexts []ContextRaw
	// Newlines counts the '\n' bytes in the chunk. Chunks are
	// newline-aligned, so summing this over the chunks before a chunk
	// gives the number of lines before it — which is what turns
	// ripgrep's chunk-relative line numbers into file-absolute ones
	// without a second pass over the file.
	Newlines int64
	// Complete is true when the whole chunk reached ripgrep. A chunk
	// canceled part-way through (a cap fired, the request was
	// aborted) stops early, so its Newlines is a partial count and the
	// chunks after it cannot be numbered from it.
	Complete bool
	Elapsed  time.Duration
}

// ProcessChunk runs `rg --json` over a single chunk of a file, feeding
// the chunk bytes in via stdin using os.File.ReadAt (native chunking,
// no `dd` subprocess). It parses the rg event stream,
// filters out matches that don't belong to this chunk's range, and
// returns the rich MatchRaw + ContextRaw slices.
//
// Deduplication rule (the same rule rx-python applies):
//
//	a match at absolute offset O is KEPT iff
//	task.Offset <= O < task.Offset + task.Count.
//
// This is a single per-match check at the accept point — no
// cross-worker coordination, no post-merge dedup pass. Correctness
// depends on the chunker producing a PARTITION of the file (adjacent,
// newline-aligned, non-overlapping) — which CreateFileTasks in
// chunker.go guarantees. If the chunker ever produced overlapping
// tasks, this filter would NOT dedup them (see
// worker_boundary_test.go::OverlappingChunksExposeDependency) —
// that would be a chunker bug, not something to patch at merge time.
//
// elapsed is time.Since(start) measured around the whole chunk pipeline.
func ProcessChunk(ctx context.Context, req ChunkRequest) (res ChunkResult, err error) {
	// Locals for the fields the pipeline below reads repeatedly.
	task := req.Task
	patternIDs, patternOrder := req.PatternIDs, req.PatternOrder
	rgExtraArgs := req.RgExtraArgs
	contextBefore, contextAfter := req.ContextBefore, req.ContextAfter

	start := time.Now()
	// gate all metric updates behind the package
	// enabled switch — CLI-mode callers pay no cost here.
	prometheus.IncActiveWorkers()
	defer prometheus.DecActiveWorkers()
	defer func() { recordWorkerOutcome(err) }()

	// Build the rg argv. We filter out args that would change the
	// output shape (--byte-offset, --only-matching) — Python does
	// the same in trace_worker.py.
	rgArgs := newRgArgs()
	if contextBefore > 0 {
		rgArgs = append(rgArgs, "-B", strconv.Itoa(contextBefore))
	}
	if contextAfter > 0 {
		rgArgs = append(rgArgs, "-A", strconv.Itoa(contextAfter))
	}
	// Emit patterns in the explicit order supplied (p1, p2, ...).
	// Using `patternIDs` iteration would break because Go maps randomize.
	for _, pid := range patternOrder {
		rgArgs = append(rgArgs, "-e", patternIDs[pid])
	}
	rgArgs = append(rgArgs, filterIncompatibleRgArgs(rgExtraArgs)...)
	rgArgs = append(rgArgs, "-") // read from stdin

	// Open the source file. ReadAt is goroutine-safe and doesn't move
	// a shared cursor, so we can stream in one goroutine while parsing
	// events in another. Source.Open refuses a path that no longer leads
	// to the file the trace checked.
	src, err := openChunkFile(task.Source)
	if err != nil {
		return ChunkResult{Elapsed: time.Since(start)}, fmt.Errorf("ProcessChunk: open %s: %w", task.Source.Path(), err)
	}
	defer func() { _ = src.Close() }()

	// ripgrep only sees the bytes it is given, so a match near the start
	// of the chunk would lose the lines before it that lie in the chunk
	// before. The chunk's input therefore starts contextBefore lines
	// early, and ends contextAfter lines late (see feedChunk). Those
	// lines belong to the neighboring chunks: they serve as context
	// here and are never reported as this chunk's matches.
	leadIn, err := readLinesBefore(src, task.Offset, contextBefore)
	if err != nil {
		return ChunkResult{Elapsed: time.Since(start)}, fmt.Errorf("ProcessChunk: read the lines before the chunk: %w", err)
	}
	input := chunkInput{
		task:      task,
		leadIn:    leadIn,
		leadStart: task.Offset - int64(len(leadIn)),
		// ripgrep numbers the lines of its own input, the lead-in's
		// first. Discounting the lead-in's lines gives the chunk-relative
		// number, which is 1 for the chunk's first line and 0 or below
		// for the lines before it.
		leadLines: bytes.Count(leadIn, newlineBytes),
	}

	// rg runs under its own context so the pipeline can kill it when one
	// of its goroutines fails, without canceling the caller's context.
	// exec.CommandContext kills the process when that context ends; the
	// deferred cancel releases the context's resources on every return.
	rgCtx, killRg := context.WithCancel(ctx)
	defer killRg()
	rgCmd := exec.CommandContext(rgCtx, "rg", rgArgs...)
	// Separate the subprocess cost from the rest of the request, so a
	// slow scan can be told apart from slow bookkeeping around it.
	rgStart := time.Now()
	defer func() { prometheus.RecordRipgrepProcessing(time.Since(rgStart)) }()

	// stdin pipe carries the chunk bytes from our ReadAt loop into rg.
	rgStdin, err := rgCmd.StdinPipe()
	if err != nil {
		return ChunkResult{Elapsed: time.Since(start)}, fmt.Errorf("ProcessChunk: rg stdin pipe: %w", err)
	}
	// stdout is the rg --json event stream we parse.
	rgStdout, err := rgCmd.StdoutPipe()
	if err != nil {
		return ChunkResult{Elapsed: time.Since(start)}, fmt.Errorf("ProcessChunk: rg stdout pipe: %w", err)
	}
	// stderr captured to a buffered string — surfaces rg errors
	// (invalid regex, etc.) when the worker returns an error.
	var stderrBuf strings.Builder
	rgCmd.Stderr = &stderrBuf

	if startErr := rgCmd.Start(); startErr != nil {
		return ChunkResult{Elapsed: time.Since(start)}, fmt.Errorf("ProcessChunk: rg start: %w", startErr)
	}

	// errgroup here lets us surface stdin-copy errors alongside the
	// event-parse errors. Both must finish before we Wait() on rg.
	//
	// INVARIANT: rg is never waited on while its stdout is unread. When
	// either goroutine fails, errgroup cancels gctx and the other one
	// stops too: the parser stops reading rg's stdout. rg may still have
	// output to write, and with nobody reading it would block on the
	// full pipe for ever, so stopOnFailure kills it. Killing rg also
	// unblocks a feeder stuck writing to rg's stdin (the write fails
	// with a broken pipe).
	g, gctx := errgroup.WithContext(ctx)
	stopOnFailure := func(step func() error) func() error {
		return func() error {
			err := step()
			if err != nil {
				killRg()
			}
			return err
		}
	}

	// Goroutine 1: pump the chunk's input into rg stdin, counting the
	// chunk's own newlines on the way past. The count costs nothing
	// extra — these bytes are already in hand — and it is what lets the
	// engine report absolute line numbers for a chunked file without
	// reading it twice.
	//
	// fed is written here and read after g.Wait() below, which is the
	// happens-before edge that makes a plain variable safe.
	var fed chunkFeed
	g.Go(stopOnFailure(func() error {
		defer func() { _ = rgStdin.Close() }()
		var feedErr error
		fed, feedErr = feedChunk(src, input, contextAfter, rgStdin)
		// A canceled scan stops on purpose, and rg exiting early
		// surfaces as a broken pipe. Both are a clean shutdown, not a
		// failure.
		if feedErr == nil || gctx.Err() != nil {
			return nil
		}
		if errors.Is(feedErr, errRipgrepStoppedReading) && isBrokenPipe(feedErr) {
			return nil
		}
		return fmt.Errorf("stdin copy: %w", feedErr)
	}))

	// Goroutine 2: parse rg --json events and collect matches.
	var mu struct {
		matches  []MatchRaw
		contexts []ContextRaw
	}
	// The gate charges the shared cap for a match once rg has written
	// the trailing context of that match. Only goroutine 2 touches it
	// until g.Wait() returns below.
	gate := newTrailingWindowGate(req.Budget, contextAfter)
	g.Go(stopOnFailure(func() error {
		return StreamEvents(gctx, rgStdout, func(ev *RgEvent, parseErr error) error {
			if parseErr != nil {
				return parseErr
			}
			if ev == nil {
				return nil
			}
			switch ev.Type {
			case RgEventMatch:
				if ev.Match == nil {
					return nil
				}
				// rg's absolute_offset is relative to its OWN input,
				// which starts with the lead-in. input.fileOffset turns
				// it into a position in the file.
				absOff := input.fileOffset(ev.Match.AbsoluteOffset)
				line := rawMatchLine(ev.Match, absOff, input.chunkLine(ev.Match.LineNumber))
				// Dedup filter: only keep matches whose absolute start
				// offset falls within THIS chunk's assigned half-open
				// range [task.Offset, task.EndOffset()). A match in the
				// lead-in or the tail belongs to the chunk beside this
				// one, which reports it; here it is only a line of the
				// windows around this chunk's matches.
				//
				// This invariant is local to each worker — a duplicate
				// match would be a chunker bug, not something this
				// filter needs to patch at merge time. rx-python
				// applies the same rule.
				if !input.owns(absOff) {
					mu.contexts = append(mu.contexts, matchAsContext(line))
					gate.reached(ev.Match.LineNumber)
					return nil
				}
				// Which patterns matched the line is decided after the
				// scan (creditPatterns).
				mu.matches = append(mu.matches, line.withSubmatches(ev.Match))
				// Charge the shared cap as soon as the match's window
				// is read (at once without -A), so the worker that
				// spends the last of it stops every sibling within a
				// few lines instead of at the end of its chunk.
				gate.matched(ev.Match.LineNumber)
			case RgEventContext:
				if ev.Context == nil {
					return nil
				}
				gate.reached(ev.Context.LineNumber)
				// A context line is kept wherever it lies: one in the
				// lead-in or the tail is what completes the window of a
				// match next to the chunk's edge.
				absOff := input.fileOffset(ev.Context.AbsoluteOffset)
				mu.contexts = append(mu.contexts, rawContextLine(ev.Context, absOff, input.chunkLine(ev.Context.LineNumber)))
			default:
				// begin/end/summary — ignored for per-chunk processing.
			}
			return nil
		})
	}))

	// Wait for both goroutines, THEN Wait on rg. By the time g.Wait
	// returns, either the parser read rg's stdout to the end (rg has
	// finished writing and is exiting) or a goroutine failed and
	// stopOnFailure killed rg, so rgCmd.Wait cannot block on a pipe
	// nobody reads.
	groupErr := g.Wait()
	waitErr := rgCmd.Wait()

	// A run that a cancel stopped (the cap, or the caller) may hold
	// matches whose windows it never finished reading; they were not
	// counted, so they are reported as lines of the windows around them.
	// A run that read its whole input finishes every window it can, and
	// those matches count now.
	if ctx.Err() != nil {
		mu.matches, mu.contexts = matchesAsContext(mu.matches, mu.contexts, gate.uncounted())
	} else {
		gate.inputEnded()
	}

	elapsed := time.Since(start)
	result := ChunkResult{
		Matches:  mu.matches,
		Contexts: mu.contexts,
		Newlines: fed.newlines,
		Complete: fed.copied == task.Count,
		Elapsed:  elapsed,
	}

	outcomeErr := classifyChunkOutcome(ctx, chunkOutcome{
		groupErr:   groupErr,
		waitErr:    waitErr,
		stderr:     strings.TrimSpace(stderrBuf.String()),
		patternIDs: patternIDs,
		order:      patternOrder,
	})
	// A canceled run keeps what it found (ProcessAllChunks reports it);
	// a failed one reports nothing, since its matches cannot be trusted
	// to be all there are.
	if outcomeErr != nil && !errors.Is(outcomeErr, context.Canceled) {
		return ChunkResult{Elapsed: elapsed}, outcomeErr
	}
	return result, outcomeErr
}

// chunkOutcome is what ProcessChunk knows once rg and both of its
// goroutines have finished: the first goroutine failure, rg's exit, and
// what rg wrote on stderr.
type chunkOutcome struct {
	groupErr   error
	waitErr    error
	stderr     string
	patternIDs map[string]string
	order      []string
}

// classifyChunkOutcome turns a finished chunk run into ProcessChunk's
// error, nil when the run succeeded. The checks go from the cause that
// explains the most to the least:
//
//  1. The caller's context ended (a max_results cap, or the request
//     ended): the context's error, whatever rg's exit says, because rg
//     was killed on purpose. ProcessAllChunks swallows context.Canceled.
//  2. rg failed on its own (exit 2 and up): ripgrepExitError tells a
//     pattern rg refused, which dooms the whole request, from any other
//     failure, which is "rg exit N".
//  3. A goroutine failed (rg's output could not be parsed, or the input
//     could not be read): its error. stopOnFailure killed rg because
//     of it, so rg's "killed" exit is a consequence, not the cause.
//  4. Any other abnormal exit of rg, such as a kill from outside.
//
// rg's exit 1 means "no match" and is a success.
func classifyChunkOutcome(ctx context.Context, out chunkOutcome) error {
	if out.waitErr != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	var exitErr *exec.ExitError
	isExitStatus := errors.As(out.waitErr, &exitErr)
	// ExitCode is -1 when a signal ended rg; that is not rg's own failure.
	if isExitStatus && exitErr.ExitCode() > 1 {
		return ripgrepExitError(exitErr.ExitCode(), out.stderr, out.patternIDs, out.order)
	}
	if out.groupErr != nil && !errors.Is(out.groupErr, context.Canceled) {
		return out.groupErr
	}
	switch {
	case out.waitErr == nil:
		return nil
	case isExitStatus && exitErr.ExitCode() < 0:
		return fmt.Errorf("rg exit %d: %s", exitErr.ExitCode(), out.stderr)
	case isExitStatus, errors.Is(out.waitErr, context.Canceled):
		// Exit 0 or 1, or a cancel already accounted for.
		return nil
	default:
		return fmt.Errorf("rg wait: %w", out.waitErr)
	}
}

// ProcessAllChunks runs ProcessChunk over every task in parallel,
// bounded by RX_WORKERS (falling back to runtime.NumCPU()).
//
// Returns the raw per-chunk results grouped by task.TaskID (the slice
// position matches the input task slice position). Callers merge these
// into the final response shape.
//
// Cancellation semantics: when the context is canceled, every chunk
// abandons its rg subprocess. When a chunk fails, the chunks after it
// are canceled and the chunks before it run to their end: the error is a
// *partsFailedError whose At is the failing chunk's index, and the
// results before At are whole, so the caller can keep them (a file read
// part-way). A pattern rg refuses dooms every chunk: it cancels them all
// and comes back as it is.
//
// # Bounded-read contract
//
// When maxResults is non-nil, this function COOPERATIVELY CANCELS the
// remaining chunks as soon as the total match count from already-finished
// chunks reaches the cap. Mechanism:
//
//  1. After each g.Go worker finishes, it publishes its per-chunk count
//     via the tally channel (buffered so workers never block).
//  2. A dedicated accumulator goroutine drains tally, keeps a running
//     total, and calls cancel() on the errgroup context once the total
//     crosses the cap. Already-running rg subprocesses see the cancel
//     via exec.CommandContext and exit within milliseconds.
//  3. Newly-scheduled chunks (still in g.SetLimit's queue) see gctx
//     already canceled and return immediately without spawning rg.
//  4. Canceled chunks return ctx.Err() which we SWALLOW here — the
//     cancellation is intentional, not a failure mode. Errors for other
//     reasons (bad regex, I/O) still surface as before.
//
// Without this, ProcessAllChunks would scan all chunks to completion
// regardless of max_results, defeating the whole point of the limit
// on large files. Measured impact before the fix: a 1.3 GB file split
// into 20 chunks spawned 20 rg subprocesses and read the full file
// even when max_results=10. After the fix: typically 1-3 rg subprocesses
// spawn (one per the chunks scheduled before the cap fires), and rg
// exits on first EOF after we close its stdin.
//
// The final post-hoc sort + truncation in engine.go still applies —
// this cooperation just ensures we don't do unnecessary work past the
// cap. Under-shoot is possible if a chunk returning 0 matches finished
// first; the code keeps scheduling until matches >= cap.
func ProcessAllChunks(
	ctx context.Context,
	tasks []FileTask,
	patternIDs map[string]string,
	patternOrder []string,
	rgExtraArgs []string,
	contextBefore, contextAfter int,
	maxResults *int,
) ([]ChunkResult, error) {
	results := make([]ChunkResult, len(tasks))
	if len(tasks) == 0 {
		return results, nil
	}

	workers := workerLimit()
	// Derive an explicit cancel so the budget can terminate in-flight
	// workers when the cap is reached. errgroup.WithContext gives us
	// cancel-on-error; we need cancel-on-success-too.
	gctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// A plain errgroup.Group, not WithContext: a chunk's failure must not
	// cancel the chunks before it (see failures), only a pattern error
	// cancels them all, through cancel.
	var g errgroup.Group
	g.SetLimit(workers)
	failures := newPrefixFailures(len(tasks))

	// One budget shared by every worker on this file. Nil when the
	// caller set no cap, in which case charging it is a no-op.
	var budget *MatchBudget
	if maxResults != nil {
		budget = NewMatchBudget(*maxResults, cancel)
	}

	for i := range tasks {
		i := i // capture for closure
		task := tasks[i]
		g.Go(func() error {
			// Fast-path: already canceled, or after a chunk that failed —
			// skip the expensive ProcessChunk. This saves spawning an rg
			// subprocess only to have it killed immediately.
			cctx, ok := failures.start(gctx, i)
			if !ok {
				return nil
			}
			defer failures.done(i)
			res, err := ProcessChunk(cctx, ChunkRequest{
				Task:          task,
				PatternIDs:    patternIDs,
				PatternOrder:  patternOrder,
				RgExtraArgs:   rgExtraArgs,
				ContextBefore: contextBefore,
				ContextAfter:  contextAfter,
				Budget:        budget,
			})
			// Record whatever the chunk produced either way: a chunk
			// canceled by the cap still holds the matches it found
			// before the cancel, and its Complete flag tells the
			// caller its newline count is partial.
			results[i] = res
			if err != nil {
				// context.Canceled from rg being killed by
				// exec.CommandContext on our cancel() is an EXPECTED
				// termination — cooperative cancel on max_results cap,
				// not a failure. Swallow it so g.Wait doesn't report it.
				if errors.Is(err, context.Canceled) {
					return nil
				}
				// A pattern rg refuses fails every chunk alike: stop them
				// all and hand the error up as it is.
				if errors.Is(err, ErrInvalidPattern) {
					cancel()
					return err
				}
				failures.fail(i, err)
			}
			return nil
		})
	}
	// The group's error is a pattern error, or nil: every other failure
	// is kept by failures, the first chunk's that failed.
	if err := g.Wait(); err != nil {
		return results, err
	}
	return results, failures.err()
}

// partsFailedError is the failure of the part numbered At of a file's
// read (a chunk of a plain file, a batch of a seekable file's frames):
// every part before At was read whole and its result can be kept, every
// part from At on is left out. At 0 nothing was read whole.
type partsFailedError struct {
	At  int
	Err error
}

func (e *partsFailedError) Error() string { return e.Err.Error() }

// Unwrap gives the failing part's own error, so errors.Is sees through.
func (e *partsFailedError) Unwrap() error { return e.Err }

// prefixFailures runs the parts of one file's read so that a failure
// keeps every part before it: a part that fails cancels the parts after
// it, never the ones before, and a part after a failure is not started.
// Safe for the goroutines of the parts.
type prefixFailures struct {
	mu sync.Mutex
	// failedAt is the index of the first part that failed, or the number
	// of parts while none did; failure is its error.
	failedAt int
	failure  error
	// cancels holds the cancel of each part running, nil for the others.
	cancels []context.CancelFunc
}

// newPrefixFailures is the prefixFailures of a read of n parts.
func newPrefixFailures(n int) *prefixFailures {
	return &prefixFailures{failedAt: n, cancels: make([]context.CancelFunc, n)}
}

// start gives part i the context it runs under, a child of ctx that a
// failure of an earlier part cancels. ok is false when part i is not to
// run: ctx ended, or an earlier part failed already.
func (p *prefixFailures) start(ctx context.Context, i int) (context.Context, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() != nil || i > p.failedAt {
		return nil, false
	}
	partCtx, cancel := context.WithCancel(ctx)
	p.cancels[i] = cancel
	return partCtx, true
}

// done releases the context of part i once it has returned.
func (p *prefixFailures) done(i int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if cancel := p.cancels[i]; cancel != nil {
		cancel()
		p.cancels[i] = nil
	}
}

// fail records that part i failed with err. When it is the earliest
// failure so far, the parts after it are canceled; a part before it
// still runs to its end.
func (p *prefixFailures) fail(i int, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if i >= p.failedAt {
		return
	}
	p.failedAt, p.failure = i, err
	for j := i + 1; j < len(p.cancels); j++ {
		if cancel := p.cancels[j]; cancel != nil {
			cancel()
		}
	}
}

// err is the read's failure, a *partsFailedError, or nil when no part
// failed. It is read once every part has returned.
func (p *prefixFailures) err() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.failure == nil {
		return nil
	}
	return &partsFailedError{At: p.failedAt, Err: p.failure}
}

// workerLimit returns how many ripgrep processes a search runs at once.
//
// Precedence:
//  1. RX_WORKERS env var (new Go addition; no Python equivalent).
//  2. The smaller of runtime.NumCPU() and RX_MAX_SUBPROCESSES (Python
//     parity).
//
// The result is from 1 to 256 either way: config bounds RX_WORKERS and
// RX_MAX_SUBPROCESSES to that range (a larger value is used as 256),
// and runtime.NumCPU() is at least 1. The upper bound keeps the
// processes, pipes and memory one search takes bounded whatever the
// environment asks for.
func workerLimit() int {
	if v := config.Workers(); v > 0 {
		return v
	}
	return min(runtime.NumCPU(), config.MaxSubprocesses())
}

// filterIncompatibleRgArgs strips the rg flags that would corrupt the
// --json output we rely on. Python does the same in trace_worker.py.
//
// --byte-offset and --only-matching both override the default event
// shape and break our parser's assumptions.
func filterIncompatibleRgArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	out := make([]string, 0, len(args))
	for _, a := range args {
		if a == "--byte-offset" || a == "--only-matching" {
			continue
		}
		out = append(out, a)
	}
	return out
}

// trimTrailingNewline strips at most one trailing '\n' or '\r\n'.
// ripgrep always includes the newline in its `lines.text` payload;
// Python and rx-go both rstrip('\n') before storing the line text.
func trimTrailingNewline(s string) string {
	if strings.HasSuffix(s, "\r\n") {
		return s[:len(s)-2]
	}
	if strings.HasSuffix(s, "\n") {
		return s[:len(s)-1]
	}
	return s
}

// isBrokenPipe detects the "broken pipe" / "file already closed" case
// that appears when rg exits before stdin is fully written — e.g. on
// context cancellation or when rg hits an internal limit.
func isBrokenPipe(err error) bool {
	if err == nil {
		return false
	}
	// os package surfaces ErrClosed; os/exec returns raw syscall.EPIPE.
	if errors.Is(err, os.ErrClosed) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "file already closed") ||
		strings.Contains(msg, "EPIPE")
}

// newRgArgs returns the arguments every rx search starts ripgrep with,
// as a fresh slice the caller appends to.
//
// Every ripgrep call that searches a file's content takes its arguments
// from here: plain chunks (ProcessChunk), decompressed streams
// (ProcessCompressed) and seekable-zstd frames (scanFrameBatch). A flag
// that must apply to every search belongs in this list.
//
// --no-config keeps RIPGREP_CONFIG_PATH out of the answer. A user's
// ripgreprc can hold --fixed-strings, --smart-case or --max-columns,
// each of which changes what rg reports, and an rx answer must not
// depend on who runs it. --json is the event stream the parser reads;
// --no-heading and --color=never keep it free of decoration.
//
// --text turns ripgrep's own binary detection off. rx decides whether a
// file is text before any rg starts (isTextFile: a NUL byte in the
// first 8 KiB makes it binary), so a file that reaches rg is text, and
// a NUL further on is one more byte of its line. Without --text, rg
// reading stdin replaces each NUL with a line break: it numbers every
// later line of the chunk too high and reports a NUL line as two
// fragments, the second at an offset inside the line. With --text, a
// NUL line arrives whole, its NUL escaped as \u0000 in the JSON text.
//
// --encoding=none makes ripgrep search the bytes rx pipes to it as they
// are. Its default, auto, looks for a byte-order mark at the start of
// each input it reads, and every chunk, decompressed stream and batch
// of seekable frames is one such input: it strips a UTF-8 BOM and
// transcodes UTF-16 to UTF-8, and its absolute_offset then counts the
// bytes after that change, not the bytes rx sent. Every offset in an
// input that starts with a BOM came back 3 bytes short, so samples, the
// index and a trace-cache hit, which all read the file's bytes, landed
// on the line before. With none, an offset is a position in rx's bytes,
// and a UTF-8 BOM is the first three bytes of its line's text, as
// samples shows it. A pattern anchored with ^ therefore does not match a
// line that starts with a BOM, as with `rg --encoding=none` and grep.
func newRgArgs() []string {
	return []string{"--no-config", "--json", "--no-heading", "--color=never", "--text", "--encoding=none"}
}

// ErrInvalidPattern reports a pattern ripgrep refused to compile, or a
// matching flag this ripgrep does not support (-P without PCRE2). It is
// fatal for the whole request: no file can be searched with a pattern
// that does not compile, so callers must surface it (CLI exit 2, HTTP
// 400) rather than record the file as skipped.
var ErrInvalidPattern = errors.New("invalid regex pattern")

// ErrEmptyPattern refuses an empty pattern, alone or beside others: it
// would match every line, which is never what an empty search box
// means; `^` asks for every line. It is an ErrInvalidPattern
// (errors.Is), so every caller answers it as one (CLI exit 2, HTTP
// 400), and its text is the whole message: `pattern must not be empty`.
var ErrEmptyPattern error = emptyPatternError{}

// emptyPatternError is the type of ErrEmptyPattern. Go note: Unwrap
// makes errors.Is(err, ErrInvalidPattern) true without the wrapped
// error's words appearing in Error().
type emptyPatternError struct{}

func (emptyPatternError) Error() string { return "pattern must not be empty" }

func (emptyPatternError) Unwrap() error { return ErrInvalidPattern }

// patternFailure is one kind of ripgrep failure that is the fault of
// the request's patterns or matching flags, not of the input, known by
// the words rg prints for it. rg exits 2 for every fatal error, so its
// stderr is the only thing that tells a pattern it cannot compile from
// an input it cannot read.
type patternFailure struct {
	// marker is lower-case text that rg's stderr holds for this kind.
	marker string
	// describe builds the error rx reports, from rg's stderr and the
	// patterns as the caller typed them. Every describe returns an
	// error that errors.Is matches against ErrInvalidPattern.
	describe func(stderr string, patternIDs map[string]string, patternOrder []string) error
}

// patternFailures lists every wording of a pattern error that ripgrep
// 13 and 14 print. A new wording is a new row.
var patternFailures = []patternFailure{
	// The default engine (Rust's regex crate):
	//
	//	rg: regex parse error:
	//	    (?:a()
	//	    ^
	//	error: unclosed group
	{marker: "regex parse error", describe: invalidPatternError},
	{marker: "error parsing regex", describe: invalidPatternError},
	// rg: PCRE2: error compiling pattern at offset 5: missing closing parenthesis
	{marker: "pcre2: error compiling pattern", describe: invalidPatternError},
	// rg: the literal "\n" is not allowed in a regex
	{marker: "is not allowed in a regex", describe: invalidPatternError},
	// rg: compiled regex exceeds size limit of 104857600
	{marker: "compiled regex exceeds size limit", describe: invalidPatternError},
	// -P against a ripgrep built without PCRE2:
	//
	//	rg: PCRE2 is not available in this build of ripgrep
	{marker: "pcre2 is not available in this build of ripgrep", describe: missingPCRE2Error},
}

// patternFailureOf returns the row of patternFailures that rg's stderr
// matches, or nil when stderr names no pattern error.
func patternFailureOf(stderr string) *patternFailure {
	lowered := strings.ToLower(stderr)
	for i := range patternFailures {
		if strings.Contains(lowered, patternFailures[i].marker) {
			return &patternFailures[i]
		}
	}
	return nil
}

// ripgrepExitError is the error for an rg run that failed on its own
// (exit status 2 or more), on every path that runs rg over a file's
// text. A pattern rg refused becomes the pattern's error, which ends the
// whole trace (CLI exit 2, HTTP 400); any other failure is
// "rg exit N: <stderr>", which costs only the file being read.
func ripgrepExitError(code int, stderr string, patternIDs map[string]string, patternOrder []string) error {
	if failure := patternFailureOf(stderr); failure != nil {
		return failure.describe(stderr, patternIDs, patternOrder)
	}
	return fmt.Errorf("rg exit %d: %s", code, stderr)
}

// patternError is an error about the request's patterns whose message
// is not "invalid regex pattern ...". Unwrap makes errors.Is match it
// against ErrInvalidPattern, which is all the CLI and HTTP layers check.
type patternError struct {
	message string
}

func (e *patternError) Error() string { return e.message }

func (e *patternError) Unwrap() error { return ErrInvalidPattern }

// missingPCRE2Error reports -P against a ripgrep built without PCRE2.
// The pattern is not at fault, so the message names the missing feature
// and the two ways round it rather than the pattern.
func missingPCRE2Error(stderr string, _ map[string]string, _ []string) error {
	return &patternError{message: regexFailureReason(stderr) +
		"; search without -P (pcre2), or use a ripgrep built with PCRE2" +
		" (rg --pcre2-version says whether yours is)"}
}

// invalidPatternError reports a pattern ripgrep refused, in terms of
// what the caller typed.
//
// rg compiles the patterns it is given as one alternation, so a pattern
// of `(bad` comes back as a complaint about `(?:(bad)` with the caret
// pointing into a wrapper the caller never wrote. The reason rg gives
// is worth keeping; the wrapper is not.
func invalidPatternError(stderr string, patternIDs map[string]string, patternOrder []string) error {
	reason := regexFailureReason(stderr)
	patterns := make([]string, 0, len(patternOrder))
	for _, pid := range patternOrder {
		patterns = append(patterns, strconv.Quote(patternIDs[pid]))
	}
	switch len(patterns) {
	case 0:
		return fmt.Errorf("%w: %s", ErrInvalidPattern, reason)
	case 1:
		return fmt.Errorf("%w %s: %s", ErrInvalidPattern, patterns[0], reason)
	default:
		return fmt.Errorf("%w: %s (patterns: %s)",
			ErrInvalidPattern, reason, strings.Join(patterns, ", "))
	}
}

// regexFailureReason pulls the explanation out of ripgrep's parse
// error, which ends with a line of the form "error: unclosed group".
// Any other message (PCRE2's are one line) falls back to its first
// paragraph on one line, so no detail is lost when rg changes its
// wording.
func regexFailureReason(stderr string) string {
	reason := ""
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if after, found := strings.CutPrefix(line, "error: "); found {
			reason = after
		}
	}
	if reason == "" {
		// The first paragraph only: rg follows some messages with
		// advice about flags rx does not take (--multiline).
		firstParagraph, _, _ := strings.Cut(stderr, "\n\n")
		reason = strings.TrimPrefix(strings.Join(strings.Fields(firstParagraph), " "), "rg: ")
	}
	// PCRE2's offset counts into the group rg wraps every pattern in,
	// so it points at a place the caller never wrote.
	return pcre2OffsetPhrase.ReplaceAllString(reason, "")
}

// pcre2OffsetPhrase is the position PCRE2 puts in its compile errors:
// "error compiling pattern at offset 5: ...".
var pcre2OffsetPhrase = regexp.MustCompile(` at offset \d+`)

// newlineBytes is the separator the chunk counter looks for. Declared
// once so the per-buffer count in ProcessChunk allocates nothing.
var newlineBytes = []byte{'\n'}
