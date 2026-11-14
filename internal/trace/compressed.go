package trace

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/wlame/rx-go/internal/compression"
	"github.com/wlame/rx-go/internal/config"
	"github.com/wlame/rx-go/internal/filetext"
	sandbox "github.com/wlame/rx-go/internal/paths"
	"github.com/wlame/rx-go/internal/prometheus"
)

// ErrUnsupportedCompression is returned by ProcessCompressed when asked
// to process FormatNone (caller bug) or a format the reader layer
// doesn't know. The actual format whitelist is enforced by
// filetext.Open — this helper is kept exported for API
// compatibility with tests and downstream packages that assert on it.
var ErrUnsupportedCompression = errors.New("unsupported compression format")

// ErrIncompleteStream reports that a compressed file ended before its
// decompressor expected it to — a truncated archive, or one corrupted
// past the point rx reached. ProcessCompressed returns it together with
// the matches it did read, so a caller can report both what was found
// and the fact that the file was not searched to the end.
var ErrIncompleteStream = errors.New("compressed stream ended early")

// ErrDamagedJournal reports that a systemd journal was read to the end
// of its text, and that the text lacks entries: damaged ones the reader
// left out, or ones after the place where the journal's entry list
// breaks off. ProcessCompressed returns it together with the matches of
// the entries it read, which are real and numbered exactly, so a caller
// keeps them and names the journal as not searched in full.
var ErrDamagedJournal = errors.New("damaged journal")

// damagedJournalError is the error ProcessCompressed returns for a
// damaged journal: the journal's path and the reader's counts of the
// entries left out and not reached. It wraps ErrDamagedJournal.
type damagedJournalError struct {
	path       string
	leftOut    int64
	notReached int64
}

func (e *damagedJournalError) Error() string {
	return fmt.Sprintf("%s: a damaged journal: %d entries left out, %d not reached",
		e.path, e.leftOut, e.notReached)
}

// Unwrap lets errors.Is(err, ErrDamagedJournal) match.
func (e *damagedJournalError) Unwrap() error { return ErrDamagedJournal }

// journalDamage returns the error that names the journal at path as
// damaged, when the read of text, a journal's text, met entries its
// reader left out or did not reach, and logs a journal_damaged warning
// with both counts. It returns nil for a text that is not a journal's and
// for a journal whose read met no damage.
//
// The reader counts each entry as it takes it, so the report of a read
// that stopped early (a cap) counts the part read; the caller asks once
// the copy of the text has ended.
func journalDamage(path string, text *filetext.Text) error {
	report, ok := text.JournalReport()
	if !ok || !report.Damaged() {
		return nil
	}
	slog.Default().Warn("journal_damaged",
		"path", path,
		"left_out", report.LeftOut,
		"not_reached", report.NotReached,
	)
	return &damagedJournalError{path: path, leftOut: report.LeftOut, notReached: report.NotReached}
}

// compressedSearchStarted, when set, is called once ripgrep has started
// on a compressed stream and before any of the stream is copied to it.
// Tests set it to cancel a search at that point, an event rather than a
// moment; it is nil otherwise.
var compressedSearchStarted func()

// ProcessCompressed runs the full scan pipeline for a non-seekable
// compressed file: read file → pure-Go decompressor pipe → rg --json.
//
// STATIC BINARY:
//
// Decompression runs in-process. We read the source file ourselves,
// open its text with filetext.Open (which uses compress/gzip,
// compress/bzip2, github.com/ulikunitz/xz, and
// github.com/klauspost/compress/zstd — all pure Go), and pipe the
// resulting io.Reader directly into rg's stdin. No external `gzip`,
// `xz`, `bzip2` or `zstd` binary is needed, so the scan works on
// distroless, busybox and slim Docker images that lack them. The only
// subprocess is rg itself, which is expected to be on PATH (it's the
// core of the app).
//
// Offset semantics:
//   - MatchRaw.Offset is the DECOMPRESSED byte offset (matches Python).
//   - Line numbers are 1-indexed and refer to the decompressed stream.
//
// maxResults caps the number of returned matches. After that many the
// worker reads on only until rg has written the trailing context of the
// last one (contextAfter lines), then stops rg via context cancel; a
// match read in that time is returned as a context line, since it is a
// line of that window. Nil maxResults means "no limit".
//
// source is the file pinned when the trace checked it; it is read only
// if it is still that file.
//
// Two errors come back with the matches read, which the caller keeps:
// ErrIncompleteStream for a stream that ends early, and
// ErrDamagedJournal for a systemd journal whose read, to the end of its
// text or to where a cap stopped it, met entries its reader left out or
// did not reach.
func ProcessCompressed(
	ctx context.Context,
	source sandbox.Pinned,
	format compression.Format,
	patternIDs map[string]string,
	patternOrder []string,
	rgExtraArgs []string,
	contextBefore, contextAfter int,
	maxResults *int,
) (matches []MatchRaw, contexts []ContextRaw, elapsed time.Duration, err error) {
	piece := pieceBytes(int64(config.DefaultTracePendingMB)<<20, 1)
	return processCompressed(ctx, source, format, patternIDs, patternOrder, rgExtraArgs,
		contextBefore, contextAfter, maxResults, piece)
}

// processCompressed is ProcessCompressed with the piece size its lines
// are cut by (cutStreamPieces): a stream refused for its size after a
// piece keeps the pieces before the refusal.
func processCompressed(
	ctx context.Context,
	source sandbox.Pinned,
	format compression.Format,
	patternIDs map[string]string,
	patternOrder []string,
	rgExtraArgs []string,
	contextBefore, contextAfter int,
	maxResults *int,
	piece int,
) (matches []MatchRaw, contexts []ContextRaw, elapsed time.Duration, err error) {
	// incomplete is set when the decompressor stops early. It travels
	// back as the returned error while the matches travel back beside
	// it, so the caller can keep the data and still know it is partial.
	var incomplete error
	start := time.Now()
	// gated helpers — CLI mode skips collection.
	prometheus.IncActiveWorkers()
	defer prometheus.DecActiveWorkers()
	defer func() { recordWorkerOutcome(err) }()

	if format == compression.FormatNone {
		return nil, nil, 0, fmt.Errorf("%w: ProcessCompressed called with FormatNone on %s",
			ErrUnsupportedCompression, source.Path())
	}

	// Open the source file. The decompressor wraps this reader; no
	// subprocess is spawned. Open refuses a path that no longer leads to
	// the file the trace checked.
	src, err := source.Open()
	if err != nil {
		return nil, nil, time.Since(start), fmt.Errorf("open %s: %w", source.Path(), err)
	}
	// This function owns src and closes it on every path. Deferred
	// calls run last-registered first, so the decoder registered below
	// is released before the file it reads is closed.
	defer func() { _ = src.Close() }()
	info, err := src.Stat()
	if err != nil {
		return nil, nil, time.Since(start), fmt.Errorf("stat %s: %w", source.Path(), err)
	}
	// filetext.Open reads src by position and never closes it.
	dec, err := filetext.OpenNamed(src, info.Size(), format, source.Path())
	if err != nil {
		return nil, nil, time.Since(start), fmt.Errorf("%w: %s (%v)",
			ErrUnsupportedCompression, format, err)
	}
	defer func() { _ = dec.Close() }()

	// Per-call child context so we can cancel rg cleanly on early exit
	// (maxResults hit or error).
	childCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Build rg argv same way as ProcessChunk.
	rgArgs := newRgArgs()
	if contextBefore > 0 {
		rgArgs = append(rgArgs, "-B", strconv.Itoa(contextBefore))
	}
	if contextAfter > 0 {
		rgArgs = append(rgArgs, "-A", strconv.Itoa(contextAfter))
	}
	for _, pid := range patternOrder {
		rgArgs = append(rgArgs, "-e", patternIDs[pid])
	}
	rgArgs = append(rgArgs, filterIncompatibleRgArgs(rgExtraArgs)...)
	rgArgs = append(rgArgs, "-")

	rgCmd := exec.CommandContext(childCtx, "rg", rgArgs...)

	// Wire the decompressor's output to rg's stdin. We use a pipe so
	// rg can stream-process while we continue reading; an io.Copy
	// goroutine pumps bytes from `dec` into rg's stdin.
	rgStdin, err := rgCmd.StdinPipe()
	if err != nil {
		return nil, nil, time.Since(start), fmt.Errorf("rg stdin pipe: %w", err)
	}
	rgStdout, err := rgCmd.StdoutPipe()
	if err != nil {
		_ = rgStdin.Close()
		return nil, nil, time.Since(start), fmt.Errorf("rg stdout pipe: %w", err)
	}
	var rgStderr strings.Builder
	rgCmd.Stderr = &rgStderr

	if err := rgCmd.Start(); err != nil {
		_ = rgStdin.Close()
		return nil, nil, time.Since(start), fmt.Errorf("rg start: %w", err)
	}

	if compressedSearchStarted != nil {
		compressedSearchStarted()
	}

	// Goroutine: pump decompressed bytes into rg's stdin. Close stdin
	// when done so rg knows EOF.
	copyDone := make(chan error, 1)
	// fed counts what reached rg, so a refusal can tell the line it cut
	// (one rg never saw end) from the lines before it. Only the copy
	// goroutine writes it; it is read after copyDone is received.
	fed := &lineEndCounter{w: rgStdin}
	go func() {
		_, copyErr := io.Copy(fed, dec)
		// Closing rgStdin is what tells rg "no more input" — must
		// happen after the copy, not deferred by the caller.
		_ = rgStdin.Close()
		copyDone <- copyErr
	}()

	var outMatches []MatchRaw
	var outContexts []ContextRaw
	matchCount := 0
	// lastWindowLine is 0 until the cap is reached, and then the last
	// line of the window of the last match counted: the line after which
	// the pass stops.
	lastWindowLine := 0

	streamErr := StreamEvents(childCtx, rgStdout, func(ev *RgEvent, parseErr error) error {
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
			// The whole stream goes through one rg, so its offsets and
			// line numbers are already the decompressed text's.
			line := rawMatchLine(ev.Match, ev.Match.AbsoluteOffset, ev.Match.LineNumber)
			line.IsCompressed = true
			if lastWindowLine > 0 {
				// Past the cap: a line of the last match's window.
				outContexts = append(outContexts, matchAsContext(line))
				return stopAfterWindow(ev.Match.LineNumber, lastWindowLine)
			}
			outMatches = append(outMatches, line.withSubmatches(ev.Match))
			matchCount++
			if maxResults != nil && matchCount >= *maxResults {
				lastWindowLine = ev.Match.LineNumber + contextAfter
				return stopAfterWindow(ev.Match.LineNumber, lastWindowLine)
			}
		case RgEventContext:
			if ev.Context == nil {
				return nil
			}
			outContexts = append(outContexts, rawContextLine(ev.Context, ev.Context.AbsoluteOffset, ev.Context.LineNumber))
			if lastWindowLine > 0 {
				return stopAfterWindow(ev.Context.LineNumber, lastWindowLine)
			}
		}
		return nil
	})

	// INVARIANT: rg is never waited on while its stdout is unread. A nil
	// streamErr means the parser read rg's stdout to the end, so rg has
	// written everything and is exiting. Any other return means the
	// parser stopped early, and rg may still have output to write: with
	// nobody reading, it would block on the full pipe and rgCmd.Wait
	// below would never return. Canceling childCtx makes
	// exec.CommandContext kill rg, and the io.Copy goroutine then
	// unblocks with a broken pipe on its next write.
	if streamErr != nil {
		cancel()
	}
	// io.EOF from inside the callback is the cap's "stop early" signal,
	// not a failure.
	if errors.Is(streamErr, io.EOF) {
		streamErr = nil
	}

	// Reap rg and wait for the copy goroutine so we don't leak either.
	rgWaitErr := rgCmd.Wait()
	copyErr := <-copyDone

	elapsed = time.Since(start)

	// A cancel of the caller's context (its client went away, a signal)
	// ends the search here like every other read: what the stream gave
	// before it is no answer. The cap's stop cancels only childCtx, so it
	// never lands here.
	if err := ctx.Err(); err != nil {
		return nil, nil, elapsed, err
	}

	// Classify rg exit codes as in ProcessChunk.
	if rgWaitErr != nil && !isSubprocessCancelled(rgWaitErr) {
		var ex *exec.ExitError
		if errors.As(rgWaitErr, &ex) {
			code := ex.ExitCode()
			if code != 0 && code != 1 {
				return nil, nil, elapsed, ripgrepExitError(
					code, strings.TrimSpace(rgStderr.String()), patternIDs, patternOrder)
			}
		} else {
			return nil, nil, elapsed, fmt.Errorf("rg wait: %w", rgWaitErr)
		}
	}
	// Copy errors: EPIPE on cancel is expected; a genuine I/O error
	// (e.g. corrupt stream mid-read) surfaces here. Python logs a
	// warning and returns empty (no hard error). We match that: log
	// the corruption at Warn so operators can see it in their logs,
	// but don't fail the call. See R2M3 regression-guard test in
	// compressed_test.go.
	//
	// Filter out the normal early-termination noise: when we cancel
	// rg after hitting maxResults, the io.Copy goroutine sees EPIPE
	// or "io: read/write on closed pipe" on its next write — those
	// are EXPECTED and should not be logged as corruption.
	// The stream's lines fall into pieces as rx-rust hands them on
	// (cutStreamPieces), which also gives each match its part.
	cut := streamCut{
		limit: piece, before: contextBefore, after: contextAfter,
		holdFromTheCutLine: len(patternOrder) > 1, textEnd: math.MaxInt64,
	}
	// A stream refused for its window or dictionary keeps the pieces
	// handed on before the refusal, from lines rg read whole (the line
	// the refusal cut is no line of a piece); without a piece it is
	// refused whole, so a file rx cannot read is never answered as the
	// part of it that came first without saying so.
	if errors.Is(copyErr, compression.ErrTooLargeToDecode) {
		cut.textEnd = fed.lineEnd
		pieces := cutStreamPieces(outMatches, outContexts, cut)
		refusal := fmt.Errorf("%s: %w", source.Path(), copyErr)
		if pieces.pieces == 0 {
			return nil, nil, elapsed, refusal
		}
		kept, keptContexts := keptBeforeRefusal(outMatches, outContexts, pieces)
		return kept, keptContexts, elapsed, &partsFailedError{At: pieces.pieces, Err: refusal}
	}
	cutStreamPieces(outMatches, outContexts, cut)
	if copyErr != nil && !isCopyTerminationNoise(copyErr) {
		slog.Default().Warn("compressed_stream_copy_error",
			"path", source.Path(),
			"format", string(format),
			"error", copyErr.Error(),
		)
		incomplete = fmt.Errorf("%w: %s: %w", ErrIncompleteStream, source.Path(), copyErr)
	}
	if streamErr != nil && !errors.Is(streamErr, context.Canceled) {
		return nil, nil, elapsed, streamErr
	}
	// A journal reader counts each entry as it takes it, so its report
	// names the damage of the part of the text the copy read: all of it
	// when io.Copy met the text's io.EOF (copyErr nil), and the part
	// before the place a cap stopped rg (copyErr a broken pipe), the
	// copy running up to a pipe's worth ahead of rg. Damage past that
	// place is not named. A copy that failed for another reason is
	// incomplete above, which says more.
	//
	// Go note: the receive from copyDone above happens after the copy
	// goroutine's send, which follows its last read of dec, so reading
	// dec's report here does not race with that goroutine.
	if incomplete == nil {
		incomplete = journalDamage(source.Path(), dec)
	}

	// The matches read before the stream broke are real, so they are
	// returned alongside the error. A truncated archive used to produce
	// a partial result that looked complete; the caller now has both the
	// data and the fact that there is more it could not reach.
	return outMatches, outContexts, elapsed, incomplete
}

// isCopyTerminationNoise reports whether an error from the io.Copy
// goroutine is expected-and-benign (EPIPE / closed-pipe on cancel)
// rather than a real corruption signal. We don't want to drown
// operators in Warn logs every time a maxResults cap triggers a
// cancel-and-drain — those are normal pipeline terminations.
func isCopyTerminationNoise(err error) bool {
	if err == nil {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "closed pipe") ||
		strings.Contains(msg, "file already closed")
}

// isSubprocessCancelled returns true for the set of errors that
// indicate a subprocess was terminated by our own context cancellation
// (e.g. via cancel() when maxResults is reached).
func isSubprocessCancelled(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	msg := err.Error()
	// os/exec surfaces "signal: killed" when we SIGKILL the child —
	// that's our normal cancellation mechanism.
	return strings.Contains(msg, "signal: killed") ||
		strings.Contains(msg, "signal: terminated") ||
		strings.Contains(msg, "broken pipe")
}

// stopAfterWindow tells the event loop of a capped pass to stop once
// rg has reported line lastWindowLine, the end of the last counted
// match's window. io.EOF is the loop's "stop early" signal; nil reads
// on.
func stopAfterWindow(line, lastWindowLine int) error {
	if line >= lastWindowLine {
		return io.EOF
	}
	return nil
}
