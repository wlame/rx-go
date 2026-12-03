package sigscan

import (
	"context"
	"fmt"
	"io"

	"github.com/wlame/rx-go/internal/linetimes"
	"github.com/wlame/rx-go/internal/trace"
)

// FilledTimes are the times FillTimes read.
type FilledTimes struct {
	// Times is the time of each first-line start asked for, by that
	// offset; a start that has no time is not in it.
	Times map[int64]linetimes.LineTime
	// BytesRead is how many bytes of the file were read, as stored on
	// disk, the head read for the timestamp format included.
	BytesRead int64
}

// FillTimes reads the times of findings that a scan found without them
// (TimesOff) from the file: starts are the offsets of their first lines
// (Finding.StartOffset), in increasing order. Each time is the one a scan
// of file with opts that reads times gives: the line's own timestamp,
// else that of the nearest earlier stamped line that starts at most
// opts.LookbackBytes before. No signature is matched again: only the
// lines around each start are read, and only their first bytes parsed. Of
// opts it uses LookbackBytes and LineBytes.
//
// A plain file is read where each finding lies, a seekable zstd file
// entered at the frame that holds the first byte a finding needs, and any
// other stored form decoded once, up to the last finding (the linetimes
// package).
//
// Canceling ctx ends it with ctx.Err(). Any other error names the file,
// as a scan's does.
func FillTimes(ctx context.Context, file trace.SearchFile, starts []int64, opts Options) (*FilledTimes, error) {
	f, size, err := openPinned(file.Pinned())
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file.Path(), err)
	}
	defer func() { _ = f.Close() }()
	r := &countingReaderAt{r: canceledReaderAt{ctx: ctx, r: f}}
	times, err := fillTimes(r, size, file, starts, opts)
	// A cancel reaches the reads as their error, which a decoder may wrap;
	// the caller gets the context's own.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file.Path(), err)
	}
	return &FilledTimes{Times: times, BytesRead: r.n.Load()}, nil
}

// fillTimes is FillTimes on the open file r, size bytes long.
func fillTimes(r io.ReaderAt, size int64, file trace.SearchFile, starts []int64, opts Options) (map[int64]linetimes.LineTime, error) {
	times := make(map[int64]linetimes.LineTime, len(starts))
	if len(starts) == 0 {
		return times, nil
	}
	// The format comes from the head of the text, with the file's mtime as
	// the year source, exactly as a scan takes it.
	src, err := detectTimes(r, size, file.Kind(), mtimeOf(file.Pinned()), opts.LookbackBytes)
	if err != nil || src == nil {
		return times, err
	}
	text, err := linetimes.Open(r, size, file.Kind(), file.Path())
	if err != nil {
		return nil, err
	}
	defer func() { _ = text.Close() }()
	walk := linetimes.NewWalk(linetimes.Reading{Parser: src.parser, Lookback: src.lookback, LineBytes: lineBytesOf(opts)})
	for _, start := range starts {
		t, ok, err := walk.TimeAt(text, start)
		if err != nil {
			return nil, err
		}
		if ok {
			times[start] = t
		}
	}
	return times, nil
}

// canceledReaderAt reads through to r until ctx is canceled, and then
// fails every read: a long decode of a stream stops at its next read.
type canceledReaderAt struct {
	ctx context.Context
	r   io.ReaderAt
}

func (c canceledReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.ReadAt(p, off)
}
