package trace

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/wlame/rx-go/internal/config"
	"github.com/wlame/rx-go/internal/index"
	"github.com/wlame/rx-go/internal/linetimes"
	"github.com/wlame/rx-go/internal/samples"
	"github.com/wlame/rx-go/internal/timestamps"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// The time of a match is the time of its line by the rule a finding's
// first line gets (internal/linetimes): the line's own timestamp, else
// that of the nearest earlier stamped line that starts at most
// RX_TIMESTAMP_LOOKBACK_KB before it, else none.
//
// The times are read when a file's matches settle, after the file was
// searched: never during the search and never into the trace cache, so a
// cache hit and a fresh search give equal times. A file settles once, with
// its matches in the order of their offsets, so one walk over its text
// answers them all: a plain file is read only around each match, a
// seekable zstd file by the frames around each match, and any other stored
// form is decoded once, up to its last match.

// matchLineBytes is how many bytes of a line the timestamp parser may be
// shown: the default line view of a signature scan, so a match and a
// finding on one line read the same bytes of it.
const matchLineBytes = config.DefaultSignaturesLineBytes

// MatchTimes says how a search reads the time of each match it answers
// (Options.Times).
type MatchTimes struct {
	// Lookback is RX_TIMESTAMP_LOOKBACK_KB in bytes: how far back a line
	// without a timestamp of its own takes that of an earlier line.
	Lookback int64
	// LogZone is RX_LOG_TZ: the zone the timestamps of a file that carry
	// none are read in, as a finding's are. nil means UTC.
	LogZone *time.Location
}

// TextBefore is the text a search reads before each of its files, as one
// text with it: the earlier parts of a log chain before each part
// (SearchPlan.Before).
//
// Go note: the interface has the one method the engine needs, so the
// engine knows nothing of chains; the package that resolves the files
// implements it.
type TextBefore interface {
	// TimeBefore returns the time the line that starts at start of file
	// (its id in the answer, f<n>) takes from the text before that file:
	// that of the nearest stamped line there, when it starts at most
	// lookback bytes before the line, counted in the text the files make
	// together. MS is nil when there is none, and when its time is not
	// known. Written is nil when the clock that line writes is not known.
	//
	// The engine asks only for a line with no stamped line of its own file
	// at or before it that starts less than lookback bytes into the file,
	// from one goroutine, in the order of the matches. An error costs that
	// line its time.
	TimeBefore(ctx context.Context, file string, start, lookback int64) (rxtypes.MatchTime, error)
}

// timedFile is a file whose matches get their times: its id in the
// answer, the file as the search classified it, the size the search was
// planned from, and the text read before it, nil when there is none.
type timedFile struct {
	id     string
	file   SearchFile
	size   int64
	before TextBefore
}

// setMatchTimes sets the time of every match of matches, which are in the
// answer's order (file by file, each file's by offset); files gives the
// file of each match by its file id. Every match is marked as asked for,
// so its time_ms is written, null when the line has no time.
//
// A file whose times cannot be read leaves the match it failed on and
// every later one of that file without a time, and is logged: the search
// itself succeeded. The error is ctx's end alone.
func setMatchTimes(ctx context.Context, opts Options, files map[string]timedFile, matches []rxtypes.Match) error {
	for start := 0; start < len(matches); {
		end := start + 1
		for end < len(matches) && matches[end].File == matches[start].File {
			end++
		}
		f := files[matches[start].File]
		err := setFileMatchTimes(ctx, opts, f, matches[start:end])
		// A cancel reaches a read as its error, which a decoder may wrap:
		// the caller gets the context's own.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			slog.Default().Warn("trace_match_times_unreadable", "path", f.file.Path(), "error", err.Error())
		}
		start = end
	}
	return nil
}

// setFileMatchTimes is setMatchTimes for the matches of one file, read in
// one pass over its text. A failure of the text before the file is
// returned too, the first one, once every match has been read: it costs
// only the matches that asked that text.
func setFileMatchTimes(ctx context.Context, opts Options, f timedFile, matches []rxtypes.Match) error {
	for i := range matches {
		matches[i].TimeMS = rxtypes.MatchTime{Asked: true}
	}
	pin := f.file.Pinned()
	handle, err := pin.Open()
	if err != nil {
		return err
	}
	defer func() { _ = handle.Close() }()
	r := linetimes.UntilCanceled(ctx, handle)
	if opts.wrapTimesReader != nil {
		r = opts.wrapTimesReader(r)
	}

	// The format comes from the head of the text, with the file's mtime as
	// the year source, as a signature scan and an index build take it.
	format, ok, err := index.DetectTimeFormat(r, f.size, f.file.Kind())
	if err != nil || !ok {
		return err
	}
	parser, err := timestamps.NewParser(format, pin.Info().ModTime().UnixNano())
	if err != nil {
		return fmt.Errorf("timestamp format: %w", err)
	}
	text, err := linetimes.Open(r, f.size, f.file.Kind(), f.file.Path())
	if err != nil {
		return err
	}
	defer func() { _ = text.Close() }()
	walk := linetimes.NewWalk(linetimes.Reading{
		Parser: parser, Lookback: opts.Times.Lookback, LineBytes: matchLineBytes,
	})
	answer := answerTimesOf(format, opts.Times.LogZone)
	var beforeErr error
	for i := range matches {
		start := matches[i].Offset
		t, ok, err := walk.TimeAt(text, start)
		if err != nil {
			return err
		}
		if ok {
			matches[i].TimeMS = matchTimeOf(t, answer)
			continue
		}
		// The lookback of a line that starts below it covers the file from
		// its first byte, so "no time" says that no line of the file up to
		// this one is stamped: the look back goes on into the text before.
		if f.before == nil || start >= opts.Times.Lookback {
			continue
		}
		carried, err := f.before.TimeBefore(ctx, f.id, start, opts.Times.Lookback)
		if err != nil {
			if beforeErr == nil {
				beforeErr = err
			}
			continue
		}
		carried.Asked = true
		matches[i].TimeMS = carried
	}
	return beforeErr
}

// answerTimesOf is what turns a file's stored times into the answer's
// instants, or nil when they are the answer's already, by the rule of a
// finding's time: with a log zone of UTC a zoned file's instants and a
// zone-less file's wall clocks are the answer's values.
func answerTimesOf(format timestamps.Format, logZone *time.Location) *samples.StoredTimes {
	if logZone == nil || logZone == time.UTC {
		return nil
	}
	return samples.StoredTimesOfFormat(format, nil, logZone)
}

// matchTimeOf is a line's time as the answer gives it: the instant, and
// the clock the stamped line writes (the time in the file's own frame plus
// the zone offset the line writes). An instant outside the years 1 to 9999
// is no time.
func matchTimeOf(t linetimes.LineTime, answer *samples.StoredTimes) rxtypes.MatchTime {
	ms := t.Ms
	if answer != nil {
		instant, ok := answer.Instant(t.Ms, t.OffsetMinutes)
		if !ok {
			return rxtypes.MatchTime{Asked: true}
		}
		ms = instant
	}
	written := t.Ms + int64(t.OffsetMinutes)*time.Minute.Milliseconds()
	return rxtypes.MatchTime{Asked: true, MS: &ms, Written: &written}
}
