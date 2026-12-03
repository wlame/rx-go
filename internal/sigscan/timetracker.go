package sigscan

import (
	"github.com/wlame/rx-go/internal/index"
)

// timeTracker follows the lines of one walk, in order, and gives each
// finding the time of its first line. One goroutine owns a tracker.
//
// Reading every line (TimesEveryLine) it parses each line's timestamp as
// the line passes and keeps the last stamped one. On demand
// (TimesOnDemand) it only keeps the first bytes of the lines that start
// within the lookback, and parses them when a finding asks, walking back
// from the finding's first line to the nearest stamped one. The answer
// is the same either way.
type timeTracker struct {
	// src is the file's timeSource; nil when the file has no timestamp
	// format or the scan reads no time, and then every finding's time is
	// none.
	src *timeSource
	// last is the last stamped line at or before the current line.
	//
	// INVARIANT: kept up to date only when every line is read (passed is
	// nil). On demand it stays as the tracker began, and the time
	// measures, which read it, never run on demand (TimeMode.ForSelection).
	last stampRef
	// prevLast is last as it was after the previous line.
	prevLast stampRef
	// settled says last is the true nearest stamped line before the
	// walk's lines, as in the merge's replay, which starts from the
	// stamps of the whole text before the chunk. A chunk's own walk is
	// not settled: before its first stamped line, a finding is pending.
	settled bool
	// passed are, on demand, the lines passed; nil when every line is
	// read.
	passed *passedLines
}

// newTimeTracker returns the tracker of a chunk's own walk, which reads
// times as mode says.
func newTimeTracker(src *timeSource, mode TimeMode) timeTracker {
	return startTracker(src, mode, stampRef{}, false)
}

// newReplayTracker returns the tracker of the merge's replay of a chunk.
// It starts from last, the last stamped line of the whole text before
// the chunk, so nothing it finds is pending.
func newReplayTracker(src *timeSource, mode TimeMode, last stampRef) *timeTracker {
	t := startTracker(src, mode, last, true)
	return &t
}

func startTracker(src *timeSource, mode TimeMode, last stampRef, settled bool) timeTracker {
	t := timeTracker{src: src, last: last, prevLast: last, settled: settled}
	if src != nil && mode == TimesOnDemand {
		t.passed = &passedLines{before: nearestOf(last)}
	}
	return t
}

// observe takes line l, the walk's next. It is called for every line, in
// order, before any finding of the line is made. Reading every line, it
// records the line's own timestamp on the line for the measures
// (l.stamped, l.ms) and makes l the last stamped line when it has one.
// On demand it only keeps the line's first bytes, and l.stamped stays
// false, as it is in a file without a timestamp format.
func (t *timeTracker) observe(l *line) {
	if t.src == nil {
		return
	}
	if t.passed != nil {
		t.passed.push(l, t.src.lookback)
		return
	}
	t.prevLast = t.last
	if ms, off, ok := t.src.stampOf(l.view); ok {
		l.stamped, l.ms, l.off = true, ms, off
		t.last = stampRef{ms: ms, start: l.start, off: off, ok: true}
	}
}

// at returns the time of a finding whose first line is the current line,
// which starts at start.
func (t *timeTracker) at(start int64) timeRef {
	return t.timeOfLine(start, t.last)
}

// atPrevious returns the time of a finding whose first line is the line
// before the current one, which starts at start: a run, whose time is
// read only once it has a second line or has ended.
func (t *timeTracker) atPrevious(start int64) timeRef {
	return t.timeOfLine(start, t.prevLast)
}

// timeOfLine returns the time of the line that starts at start, the
// current or the previous line: that of the nearest stamped line at or
// before it, when that one starts at most the lookback before. last is
// that stamped line when every line is read.
func (t *timeTracker) timeOfLine(start int64, last stampRef) timeRef {
	if t.src == nil {
		return timeRef{}
	}
	near := nearestOf(last)
	if t.passed != nil {
		near = t.passed.nearestAt(t.src, start)
	}
	switch {
	case near.state == nearStamp:
		return within(near.stamp, start, t.src.lookback)
	case near.state == nearNotInWalk && !t.settled:
		return timeRef{state: timePending}
	}
	return timeRef{}
}

// lastStamp returns the last stamped line at or before the walk's
// current line (ok false when there is none), which the merge carries to
// settle the pending times of the chunks after this one. On demand, a
// stamped line more than the lookback before the walk's last line may be
// reported as none: no line of a later chunk can take its time from it.
func (t *timeTracker) lastStamp() stampRef {
	if t.passed == nil {
		return t.last
	}
	// The zero stampRef of a nearest that is no stamp has ok false.
	return t.passed.nearestAt(t.src, t.passed.current).stamp
}

// nearestState says what is known of the nearest stamped line at or
// before a line.
type nearestState uint8

const (
	// nearUnread: the line was not looked at yet.
	nearUnread nearestState = iota
	// nearStamp: nearest.stamp is that stamped line.
	nearStamp
	// nearNotInWalk: no line of the walk up to there is stamped, and the
	// walk knows no stamp from before its first line.
	nearNotInWalk
	// nearTooFar: lines that start more than the lookback before were
	// dropped unread. A stamped line among them, if any, is too far to
	// give a time.
	nearTooFar
)

// nearest is what is known of the nearest stamped line at or before a
// line; stamp is set for nearStamp only.
type nearest struct {
	stamp stampRef
	state nearestState
}

// nearestOf is the nearest of a stamped line, or nearNotInWalk for a
// stampRef that is none.
func nearestOf(stamp stampRef) nearest {
	if !stamp.ok {
		return nearest{state: nearNotInWalk}
	}
	return nearest{stamp: stamp, state: nearStamp}
}

// passedLine is a line an on-demand walk passed: where it starts, where
// its window (index.StampWindow) lies in passedLines.windows, and, once a
// walk back has read it, the nearest stamped line at or before it.
type passedLine struct {
	start int64
	// at is the window's first byte, counted from the first byte ever
	// pushed (passedLines.base).
	at   int64
	size int
	near nearest
}

// passedLines are the lines an on-demand walk passed that the time of a
// finding may still come from: those that start within the lookback
// before the previous line, oldest first, each with its window (at most
// timestamps.WindowBytes). A line with an empty window has no timestamp
// and is not kept.
//
// Memory: the windows hold at most about twice the lookback of bytes
// (what is dropped is compacted away once it is half of them), with one
// passedLine per kept line.
type passedLines struct {
	// lines[head:] are the lines kept.
	//
	// Go note: a slice with a head index is a queue: dropping the oldest
	// line moves head, and compact copies the rest to the front now and
	// then, so the slice does not grow for ever.
	lines []passedLine
	head  int
	// windows holds the kept lines' windows, in order; its first byte is
	// byte base of all bytes ever pushed.
	windows []byte
	base    int64
	// before is the nearest stamped line before the oldest line kept.
	before nearest
	// current and previous are where the current line and the line before
	// it start; started says a line was passed.
	current, previous int64
	started           bool
}

// The dropped lines and window bytes below these counts are never
// compacted away: moving a few of them is not worth the copy.
const (
	compactMinLines = 64
	compactMinBytes = 4096
)

// push takes the next line of the walk: it drops the lines no finding at
// or after the previous line can take a time from, and keeps the window
// of this one.
func (p *passedLines) push(l *line, lookback int64) {
	p.previous = p.current
	if !p.started {
		p.previous, p.started = l.start, true
	}
	p.current = l.start
	for p.head < len(p.lines) && p.previous-p.lines[p.head].start > lookback {
		// A line dropped unread may have been stamped: whatever lies
		// before the next line is then too far to give a time.
		p.before = p.lines[p.head].near
		if p.before.state == nearUnread {
			p.before = nearest{state: nearTooFar}
		}
		p.head++
	}
	p.compact()
	window := index.StampWindow(l.view)
	if len(window) == 0 {
		return
	}
	p.lines = append(p.lines, passedLine{start: l.start, at: p.base + int64(len(p.windows)), size: len(window)})
	p.windows = append(p.windows, window...)
}

// compact moves the kept lines and windows to the front of their slices
// once the dropped ones before them are half of the slice or more, so
// both stay about the lookback in size.
func (p *passedLines) compact() {
	if p.head == len(p.lines) {
		p.base += int64(len(p.windows))
		p.lines, p.head, p.windows = p.lines[:0], 0, p.windows[:0]
		return
	}
	if p.head >= compactMinLines && p.head >= len(p.lines)/2 {
		p.lines = p.lines[:copy(p.lines, p.lines[p.head:])]
		p.head = 0
	}
	if dead := int(p.lines[p.head].at - p.base); dead >= compactMinBytes && dead >= len(p.windows)/2 {
		p.windows = p.windows[:copy(p.windows, p.windows[dead:])]
		p.base += int64(dead)
	}
}

// nearestAt returns the nearest stamped line at or before pos, the start
// of the current or the previous line. It walks back from the newest
// kept line that starts at or before pos, parsing each line not read
// yet, to the first stamped line or the first line already read, and
// records the answer on every line it passed, so that no line is parsed
// twice by one walk.
func (p *passedLines) nearestAt(src *timeSource, pos int64) nearest {
	top := len(p.lines) - 1
	for top >= p.head && p.lines[top].start > pos {
		top--
	}
	answer, i := p.before, top
	for ; i >= p.head; i-- {
		l := &p.lines[i]
		if l.near.state != nearUnread {
			answer = l.near
			break
		}
		from := int(l.at - p.base)
		if ms, off, ok := src.stampOfWindow(p.windows[from : from+l.size]); ok {
			l.near = nearestOf(stampRef{ms: ms, start: l.start, off: off, ok: true})
			answer = l.near
			break
		}
	}
	for j := i + 1; j <= top; j++ {
		p.lines[j].near = answer
	}
	return answer
}
