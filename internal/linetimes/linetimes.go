// Package linetimes reads the time of a line of a file's text from the
// file only around that line: the line's own timestamp, else that of the
// nearest earlier line with a timestamp of its own that starts at most
// the lookback (RX_TIMESTAMP_LOOKBACK_KB) before it, else none. It is the
// rule a signature scan gives each finding's first line, and the rule
// line_timestamps of `rx samples` gives each line.
//
// A Walk answers the lines of one file in increasing order of their
// starts, reading the file's Text. A plain file is read where each line
// lies. A seekable zstd file is entered at the frame that holds the first
// byte a line needs. Any other stored form (gzip, bzip2, xz, plain zstd,
// a journal) is decoded once, from its first byte up to the last line
// asked for, keeping only the bytes the next line may still look back
// over.
//
// Each walk back stops at the line asked for before, whose nearest
// stamped line is already known: no line is parsed twice, and no line
// before the previous line asked for is read again. Only a line's first
// bytes (index.StampWindow) are parsed.
//
// The timestamp format and the parser come from the caller, detected from
// the head of the text (index.DetectTimeFormat) with the file's mtime as
// the year source. A file without a format has no line with a time, and
// needs no walk.
package linetimes

import (
	"bytes"
	"errors"
	"fmt"

	"github.com/wlame/rx-go/internal/index"
	"github.com/wlame/rx-go/internal/timestamps"
)

const (
	// firstLineRead is how much of a line is read first: the parser's
	// window of almost every line lies in it.
	firstLineRead = 512
	// backBlock is how many bytes a walk back over the lines before a
	// line reads at a time.
	backBlock = 4096
)

// utf8BOM is a byte-order mark at the start of the text, which a line
// view leaves out.
var utf8BOM = []byte("\xEF\xBB\xBF")

// ErrBackward is wrapped by the error of a line asked for after a line
// that starts later in the text.
var ErrBackward = errors.New("the lines of a walk are asked for in increasing order")

// Reading says how a line's own timestamp is read, and how far back a
// line without one takes the timestamp of an earlier line.
type Reading struct {
	// Parser reads the file's timestamp format, with the file's mtime as
	// the year source.
	Parser *timestamps.Parser
	// Lookback is RX_TIMESTAMP_LOOKBACK_KB in bytes; below 0 counts as 0.
	Lookback int64
	// LineBytes is how many bytes of a line the parser is shown at most (a
	// signature scan's RX_SIGNATURES_LINE_BYTES). Any value of
	// timestamps.WindowBytes or more shows it the whole window of every
	// line but one of carriage returns.
	LineBytes int
}

// LineTime is a line's time: milliseconds in the file's own frame (the
// instant for a file whose timestamps carry zones, the wall clock read as
// UTC for one whose timestamps carry none), and the zone offset the
// stamped line writes, in minutes east of UTC (0 for a line that writes
// none).
type LineTime struct {
	Ms            int64
	OffsetMinutes int
}

// stamped is a line with a timestamp of its own and where it starts in
// the text; ok is false for "no such line".
type stamped struct {
	time  LineTime
	start int64
	ok    bool
}

// within returns the time a stamped line gives a line that starts at
// start: its own when it starts at most lookback bytes before, none
// otherwise.
func (s stamped) within(start, lookback int64) (LineTime, bool) {
	if !s.ok || start-s.start > lookback {
		return LineTime{}, false
	}
	return s.time, true
}

// Walk answers the times of one file's lines, asked for in increasing
// order of their starts. It holds nothing of the file: each question names
// the Text to read, which may be opened again between questions, so a
// caller that answers a file's lines in several rounds keeps one Walk.
//
// One goroutine uses a Walk at a time.
type Walk struct {
	reading Reading
	// prev is the line asked for last (asked is false before the first),
	// and nearest the nearest stamped line at or before it that starts at
	// most the lookback before it.
	prev    int64
	asked   bool
	nearest stamped
	// back is the text before a line that a walk back reads; its buffer is
	// reused from line to line.
	back backText
}

// NewWalk returns a walk that reads each line's timestamp as reading
// says.
func NewWalk(reading Reading) *Walk {
	reading.Lookback = max(reading.Lookback, 0)
	return &Walk{reading: reading}
}

// TimeAt returns the time of the line that starts at start (an offset of
// the text where a line starts) in text, and false when the line has
// none. A start is asked for after every start asked for before it
// (ErrBackward otherwise); the same start again gives the same answer.
//
// Any other error is of a read of the text: "read at N: …" for a plain
// file, the decoder's error as it is for a compressed one.
func (w *Walk) TimeAt(text *Text, start int64) (LineTime, bool, error) {
	if w.asked && start <= w.prev {
		if start < w.prev {
			return LineTime{}, false, fmt.Errorf("%w: %d after %d", ErrBackward, start, w.prev)
		}
		t, ok := w.nearest.within(start, w.reading.Lookback)
		return t, ok, nil
	}
	// low is the lowest byte this line can need: the one just before the
	// lookback's reach (whether a line starts at the reach depends on it),
	// but never one below the line asked for before, where the walk back
	// stops. It only grows from one line to the next.
	low := max(start-w.reading.Lookback-1, 0)
	if w.asked {
		low = max(low, w.prev)
	}
	text.src.release(low)
	near, err := w.ownStamp(text, start)
	if err == nil && !near.ok {
		near, err = w.walkBack(text, start, low)
	}
	if err != nil {
		return LineTime{}, false, err
	}
	w.prev, w.asked, w.nearest = start, true, near
	t, ok := near.within(start, w.reading.Lookback)
	return t, ok, nil
}

// ownStamp reads the line at start and returns it as a stamped line, when
// it has a timestamp of its own. The line's first bytes are read, and
// more of it only when they do not settle the parser's window (a line of
// carriage returns past the window's end).
func (w *Walk) ownStamp(text *Text, start int64) (stamped, error) {
	first, err := text.src.read(start, start+firstLineRead)
	if err != nil {
		return stamped{}, err
	}
	if window, ok := settledWindow(first, start, len(first) < firstLineRead, w.reading.LineBytes); ok {
		return w.stampOf(window, start), nil
	}
	keep := int64(w.reading.LineBytes) + int64(len(utf8BOM))
	whole, err := text.src.read(start, start+keep)
	if err != nil {
		return stamped{}, err
	}
	// With the whole line view read, the window is settled.
	window, _ := settledWindow(whole, start, int64(len(whole)) < keep, w.reading.LineBytes)
	return w.stampOf(window, start), nil
}

// stampOf is the parser's answer for the line at start whose window is
// window.
func (w *Walk) stampOf(window []byte, start int64) stamped {
	s, ok := w.reading.Parser.Own(window)
	if !ok {
		return stamped{}
	}
	return stamped{time: LineTime{Ms: s.Ms, OffsetMinutes: s.OffsetMinutes}, start: start, ok: true}
}

// walkBack returns the nearest stamped line before the line at start that
// starts at most the lookback before it, reading back line by line. At
// the line asked for before, it takes what is known of that one. low is
// the lowest byte it may read.
func (w *Walk) walkBack(text *Text, start, low int64) (stamped, error) {
	reach := start - w.reading.Lookback
	w.back.reset(start)
	// end is the start of the line looked at last: the line before it ends
	// with the newline at end-1.
	for end := start; end > 0; {
		at, ok, err := w.lineStartBefore(text, end, low)
		if err != nil || !ok || at < reach {
			return stamped{}, err
		}
		if w.asked && at == w.prev {
			return w.nearest, nil
		}
		view := lineView(w.back.slice(at, end-1), at, true, w.reading.LineBytes)
		if s := w.stampOf(index.StampWindow(view), at); s.ok {
			return s, nil
		}
		end = at
	}
	return stamped{}, nil
}

// lineStartBefore returns where the line that ends with the newline at
// end-1 starts: after the newline before it, at the text's first byte, or
// at the line asked for before (a line start, so the byte before it is
// not read). It returns false when the line starts at or before low and
// low is neither of those: more than the lookback before.
func (w *Walk) lineStartBefore(text *Text, end, low int64) (int64, bool, error) {
	// No newline lies in hi..end-1.
	for hi := end - 1; ; {
		if i := bytes.LastIndexByte(w.back.slice(min(w.back.from, hi), hi), '\n'); i >= 0 {
			return min(w.back.from, hi) + int64(i) + 1, true, nil
		}
		hi = min(w.back.from, hi)
		if w.back.from <= low {
			break
		}
		if err := w.back.extend(text, low); err != nil {
			return 0, false, err
		}
	}
	if (w.asked && w.prev == low) || low == 0 {
		return low, true, nil
	}
	return 0, false, nil
}

// backText is the text before a line that a walk back has read: the bytes
// from..to, grown at the front a block at a time.
type backText struct {
	from int64
	// buf[head:] are the bytes held. They lie at the end of buf, so a
	// block is put before them without moving them while head has room.
	buf  []byte
	head int
}

// reset forgets the bytes held: the next block read ends at to.
func (b *backText) reset(to int64) {
	b.from, b.head = to, len(b.buf)
}

// extend reads the block before the bytes held, never below low.
func (b *backText) extend(text *Text, low int64) error {
	from := max(b.from-backBlock, low)
	block, err := text.src.read(from, b.from)
	if err != nil {
		return err
	}
	if want := b.from - from; int64(len(block)) < want {
		return fmt.Errorf("%w: it has no byte %d", ErrTextEnded, from+int64(len(block)))
	}
	if b.head < len(block) {
		// Doubling the buffer keeps the copying linear in what is read,
		// however far back the walk goes.
		held := len(b.buf) - b.head
		grown := make([]byte, max(2*len(b.buf), held+len(block)))
		copy(grown[len(grown)-held:], b.buf[b.head:])
		b.buf, b.head = grown, len(grown)-held
	}
	b.head -= len(block)
	copy(b.buf[b.head:], block)
	b.from = from
	return nil
}

// slice returns the text start..end, which the bytes held cover.
func (b *backText) slice(start, end int64) []byte {
	if start >= end {
		return nil
	}
	return b.buf[b.head+int(start-b.from) : b.head+int(end-b.from)]
}

// lineView returns the bytes of a line the parser may read, as a
// signature scan's line view has them: content is the line's bytes from
// its start without its newline, ended says whether a newline ends it. A
// carriage return before the newline and a byte-order mark at the text's
// start are left out, and the rest is cut at lineBytes.
func lineView(content []byte, start int64, ended bool, lineBytes int) []byte {
	if ended {
		content = bytes.TrimSuffix(content, []byte{'\r'})
	}
	if start == 0 {
		content = bytes.TrimPrefix(content, utf8BOM)
	}
	return content[:min(len(content), lineBytes)]
}

// settledWindow returns the parser's window of the line that starts at
// start, from text, the bytes from start on as far as they were read (up
// to the text's end when atEnd); false when those bytes do not settle it.
func settledWindow(text []byte, start int64, atEnd bool, lineBytes int) ([]byte, bool) {
	if i := bytes.IndexByte(text, '\n'); i >= 0 {
		return index.StampWindow(lineView(text[:i], start, true, lineBytes)), true
	}
	view := lineView(text, start, false, lineBytes)
	if atEnd || len(text) >= lineBytes+len(utf8BOM) {
		// The line's last bytes, or bytes past the line view, cannot
		// change the window: the view keeps only the line's first bytes.
		return index.StampWindow(view), true
	}
	// Part of a longer line: once a byte that is no carriage return lies at
	// the window's last place or past it, the carriage returns a line end
	// loses cannot reach into the window.
	const last = timestamps.WindowBytes - 1
	if len(view) > last && len(bytes.TrimRight(view[last:], "\r")) > 0 {
		return index.StampWindow(view), true
	}
	return nil, false
}
