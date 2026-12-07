package rules

import (
	"math"
	"slices"
)

// firstSequence is the first match of a SEQUENCE: one item per place, in
// the order of the places; nil when there is none. lists holds the items
// of each place in file order; a marker's list is its one item.
//
// A match takes one item of each list, each after the one before it in
// file order and at a distance inside the step's range, with the distance
// from the first to the last inside the bound on the whole match.
//
// It is decided exactly, without trying combinations. For an item of one
// place, the items of the next place that a step may go to form one run of
// consecutive entries, since a distance never falls as the later item
// moves on; two binary searches find the run. Going from the last place
// back to the first, an item is good when its run holds a good item, and
// each item keeps the earliest and the latest item of the last place that
// it can reach: the smallest and the largest over its run, which a tree
// answers in log n steps. That makes n log n steps for any number of
// places.
//
// The bound on the whole match has one end (the parser refuses two). The
// distance to the last item grows as that item moves on, so an upper end
// can be met exactly when the earliest last item meets it, and a lower end
// exactly when the latest does.
//
// The first match is the earliest first item that can start a match, then
// at each step the earliest item that keeps the match possible.
func firstSequence(n *Sequence, lists [][]item, p *probe) []item {
	lists = measurable(n, lists)
	if slices.ContainsFunc(lists, func(list []item) bool { return len(list) == 0 }) {
		return nil
	}
	reaches := reachBackwards(n, lists, p)
	last := lists[len(lists)-1]

	// possible reports whether a match from first may go through an item
	// with the given reach.
	possible := func(first *item, r reach) bool {
		if !r.good() {
			return false
		}
		if n.Overall == nil {
			return true
		}
		whole := n.Overall.bounds()
		return whole.distance(first, &last[r.earliest]) <= whole.max &&
			whole.distance(first, &last[r.latest]) >= whole.min
	}

	var first *item
	for i := range lists[0] {
		p.tick()
		if possible(&lists[0][i], reaches[0][i]) {
			first = &lists[0][i]
			break
		}
	}
	if first == nil {
		return nil
	}
	match := []item{*first}
	for k := 1; k < len(lists); k++ {
		i, end := stepFrom(&match[k-1], lists[k], n.Steps[k-1], p)
		// INVARIANT: the run holds such an item, since the item before it
		// was possible; the check of the end only keeps a wrong caller
		// from a panic.
		for i < end && !possible(first, reaches[k][i]) {
			p.tick()
			i++
		}
		if i >= end {
			return nil
		}
		match = append(match, lists[k][i])
	}
	return match
}

// measurable are the lists without the items that cannot be where they
// stand: an item without a time is no end of a step or of a bound in
// time.
func measurable(n *Sequence, lists [][]item) [][]item {
	out := slices.Clone(lists)
	for i, timed := range n.placesWithTimes() {
		if timed {
			out[i] = timedOnly(lists[i])
		}
	}
	return out
}

// placesWithTimes says for each place of the sequence whether it is an end
// of a time distance: of a step beside it, or, for the first and the last
// place, of the bound on the whole match.
func (s *Sequence) placesWithTimes() []bool {
	places := make([]bool, len(s.Steps)+1)
	for i, step := range s.Steps {
		if isTime(step) {
			places[i], places[i+1] = true, true
		}
	}
	if isTime(s.Overall) {
		places[0], places[len(places)-1] = true, true
	}
	return places
}

// timedOnly are the items that have a time, in a list of its own.
func timedOnly(items []item) []item {
	out := make([]item, 0, len(items))
	for _, it := range items {
		if it.timed {
			out = append(out, it)
		}
	}
	return out
}

// stepFrom is the run of list that a step from an item may go to, as the
// half-open range of indexes from..to: the entries after the item whose
// distance from it is inside the step's range (any distance when it is
// nil).
func stepFrom(from *item, list []item, step *Range, p *probe) (start, end int) {
	start = p.firstWhere(len(list), func(i int) bool { return compareItems(list[i], *from) > 0 })
	if step == nil {
		return start, len(list)
	}
	b := step.bounds()
	after := list[start:]
	end = start + p.firstWhere(len(after), func(i int) bool { return b.distance(from, &after[i]) > b.max })
	start += p.firstWhere(len(after), func(i int) bool { return b.distance(from, &after[i]) >= b.min })
	return start, max(start, end)
}

// reach is which items of the last place an item can reach: the earliest
// and the latest, as indexes of the last list.
type reach struct{ earliest, latest int }

// nowhere is the reach of an item that can complete no match. Joined with
// any reach it gives that reach.
var nowhere = reach{earliest: math.MaxInt, latest: -1}

func (r reach) good() bool { return r.latest >= 0 }

func (r reach) join(other reach) reach {
	return reach{earliest: min(r.earliest, other.earliest), latest: max(r.latest, other.latest)}
}

// reachBackwards is the reach of every item of every list.
func reachBackwards(n *Sequence, lists [][]item, p *probe) [][]reach {
	reaches := make([][]reach, len(lists))
	final := len(lists) - 1
	reaches[final] = make([]reach, len(lists[final]))
	for i := range reaches[final] {
		reaches[final][i] = reach{earliest: i, latest: i}
	}
	for k := final - 1; k >= 0; k-- {
		next := newReachTree(reaches[k+1], p)
		reaches[k] = make([]reach, len(lists[k]))
		for i := range lists[k] {
			start, end := stepFrom(&lists[k][i], lists[k+1], n.Steps[k], p)
			reaches[k][i] = next.join(start, end, p)
		}
	}
	return reaches
}

// reachTree joins any run of a list of reaches in log n steps. It is a
// segment tree in one slice: the list is in the second half, and slot i
// holds the join of the slots 2i and 2i+1.
type reachTree []reach

func newReachTree(list []reach, p *probe) reachTree {
	tree := make(reachTree, 2*len(list))
	copy(tree[len(list):], list)
	for i := len(list) - 1; i > 0; i-- {
		p.tick()
		tree[i] = tree[2*i].join(tree[2*i+1])
	}
	return tree
}

// join is the join of the list's entries from start up to, and without,
// end; nowhere when there is none.
func (t reachTree) join(start, end int, p *probe) reach {
	joined := nowhere
	size := len(t) / 2
	// From the leaves up: an odd slot at the left edge and the slot before
	// an odd right edge have a parent that reaches outside the run, so
	// they are taken here; the parents cover the rest.
	for l, r := start+size, end+size; l < r; l, r = l/2, r/2 {
		p.tick()
		if l%2 == 1 {
			joined = joined.join(t[l])
			l++
		}
		if r%2 == 1 {
			r--
			joined = joined.join(t[r])
		}
	}
	return joined
}
