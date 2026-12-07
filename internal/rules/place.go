package rules

import (
	"cmp"
	"math"
	"slices"
	"sort"
)

// item is a place of the file that a function measures from or to: a
// finding, or a marker of a SEQUENCE.
type item struct {
	startLine, endLine     int64
	startOffset, endOffset int64
	// time is the item's time for a time distance, when timed is true.
	// For a finding it is the leveled time (see leveled).
	time  int64
	timed bool
	// rank is the signature's position among the condition's signatures,
	// which are in catalogue order; index is the finding's position in the
	// signature's list.
	rank, index int
}

// itemOf is the finding at index of the signature at rank, with its own
// time.
func itemOf(f *Finding, rank, index int) item {
	it := item{
		startLine: f.StartLine, endLine: f.EndLine,
		startOffset: f.StartOffset, endOffset: f.EndOffset,
		rank: rank, index: index,
	}
	return it.at(f.TimeMS)
}

// at is the item with a time, or without one when ms is nil.
func (it item) at(ms *int64) item {
	if ms != nil {
		it.time, it.timed = *ms, true
	}
	return it
}

// startMarker is START, the point where line 1 starts, before every
// finding: a finding on line N is N-1 lines from it, and its start offset
// in bytes. It is only ever the earlier end of a distance, so its start
// is never read; the offset of -1 puts it first in file order.
func (e FileEnds) startMarker() item {
	return item{startLine: 1, endLine: 1, startOffset: -1, endOffset: 0}.at(e.FirstTimeMS)
}

// endMarker is END, the point where the text ends, after every finding. It
// is only ever the later end of a distance. Its time is the file's last
// time as it is, not leveled: a finding leveled past it is 0 from it.
func (e FileEnds) endMarker() item {
	return item{
		startLine: e.Lines, endLine: e.Lines, startOffset: e.Bytes, endOffset: e.Bytes,
		rank: math.MaxInt,
	}.at(e.LastTimeMS)
}

// compareItems is file order: by start, then end, then the order of the
// catalogue, then the position in the signature's list. The last two make
// it strict: of two findings one always comes first, also on one line.
func compareItems(x, y item) int {
	return cmp.Or(
		cmp.Compare(x.startOffset, y.startOffset),
		cmp.Compare(x.endOffset, y.endOffset),
		cmp.Compare(x.rank, y.rank),
		cmp.Compare(x.index, y.index),
	)
}

// start is where the item starts in a unit: its first line, its first
// byte, or its time.
func (it *item) start(kind DistanceKind) int64 {
	switch kind {
	case Lines:
		return it.startLine
	case Bytes:
		return it.startOffset
	}
	return it.time
}

// end is where the item ends in a unit: its last line, the byte past it,
// or its time (a block has one time, that of its first line).
func (it *item) end(kind DistanceKind) int64 {
	switch kind {
	case Lines:
		return it.endLine
	case Bytes:
		return it.endOffset
	}
	return it.time
}

// bounds is a range in signed numbers: at least min, which is 0 when the
// range has no lower end, and at most max, which is math.MaxInt64 when it
// has no upper end. Every distance is between the two limits.
type bounds struct {
	kind     DistanceKind
	min, max int64
}

// bounds are the range's.
func (r Range) bounds() bounds {
	b := bounds{kind: r.Kind, max: math.MaxInt64}
	if r.HasMin {
		b.min = saturated(r.Min)
	}
	if r.HasMax {
		b.max = saturated(r.Max)
	}
	return b
}

// bounds are those of a window of at most the distance.
func (d Distance) bounds() bounds {
	return bounds{kind: d.Kind, max: saturated(d.Amount)}
}

// saturated is an amount as a signed number, the largest one when it does
// not fit: no file is that long.
func saturated(amount uint64) int64 {
	return int64(min(amount, math.MaxInt64)) //nolint:gosec // it fits after min
}

// minus is a-b, or the nearest number that fits in 64 bits.
func minus(a, b int64) int64 {
	d := a - b
	// The subtraction wrapped around when a and b have different signs
	// and the sign of the result is not a's.
	if (a < 0) != (b < 0) && (d < 0) != (a < 0) {
		if a < 0 {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	return d
}

// distance is how far later is from earlier, which stands before it in
// file order: from the end of the earlier to the start of the later, and 0
// when they overlap. In lines the next line is 1 and the same line 0.
func (b bounds) distance(earlier, later *item) int64 {
	return max(0, minus(later.start(b.kind), earlier.end(b.kind)))
}

// probe counts the steps of an evaluation: comparisons of a sort, steps
// of a search, nodes of a tree, steps of a matching. Tests read it to show
// how the work grows, without a clock.
type probe struct{ steps int }

func (p *probe) tick() { p.steps++ }

// sortItems puts items in file order.
func (p *probe) sortItems(items []item) {
	slices.SortFunc(items, func(x, y item) int {
		p.tick()
		return compareItems(x, y)
	})
}

// firstWhere is the first index in 0..n-1 where found is true, n when
// there is none. Along the indexes found must be false, then true.
func (p *probe) firstWhere(n int, found func(i int) bool) int {
	// sort.Search is a binary search over exactly such a function.
	return sort.Search(n, func(i int) bool {
		p.tick()
		return found(i)
	})
}

// level replaces each item's time by the largest time of the items up to
// it, and by floor when it is given and larger. The items are the findings
// of one function's terms in file order, so a time that steps back counts
// as no time passing, and times rise as positions do, which every
// function relies on. An item without a time stays without one.
func level(items []item, floor *int64) {
	highest := int64(math.MinInt64)
	if floor != nil {
		highest = *floor
	}
	for i := range items {
		if items[i].timed {
			highest = max(highest, items[i].time)
			items[i].time = highest
		}
	}
}
