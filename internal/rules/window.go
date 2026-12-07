package rules

import (
	"cmp"
	"math/bits"
	"slices"
)

// WITHIN and COUNT with a window ask for findings inside one window. The
// width of a set of findings is the largest distance between two of them.
// A distance runs from the end of the earlier to the start of the later,
// so the width is the distance from the finding that ends first to the
// one that starts last.
//
// Both sweep over the findings in file order and take each in turn as the
// last one of a window. The others stand before it, and end no earlier
// than its start minus the window's upper end: they are live. With a lower
// end, one of them must end at the last one's start minus the lower end or
// before: it is low. As the sweep moves on, what stopped being live never
// is again, and what is low stays low, so one walk over the findings
// sorted by their end keeps both sets.

// sweep is the state of such a walk: which findings before the last one
// are live and which are low.
type sweep struct {
	items  []item
	window bounds
	// byEnd are the indexes of items sorted by where they end. Its first
	// low entries are low, its first dead entries are no longer live.
	byEnd     []int
	low, dead int
}

func newSweep(items []item, window bounds, p *probe) *sweep {
	s := &sweep{items: items, window: window, byEnd: make([]int, len(items))}
	for i := range s.byEnd {
		s.byEnd[i] = i
	}
	slices.SortFunc(s.byEnd, func(x, y int) int {
		p.tick()
		return cmp.Or(cmp.Compare(items[x].end(window.kind), items[y].end(window.kind)), cmp.Compare(x, y))
	})
	return s
}

// isLive and isLow are for a finding before the last one of the window.
func (s *sweep) isLive(i, last int) bool {
	return s.items[i].end(s.window.kind) >= minus(s.items[last].start(s.window.kind), s.window.max)
}

func (s *sweep) isLow(i, last int) bool {
	return s.items[i].end(s.window.kind) <= minus(s.items[last].start(s.window.kind), s.window.min)
}

// moveTo takes a finding as the last one of the window and calls becameLow
// and died for each finding that did.
//
// INVARIANT: a finding that dies, or that is low for a lower end above 0,
// ends before the last one starts, so it stands before it in file order;
// and it is low when it dies, since the lower end is at most the upper.
func (s *sweep) moveTo(last int, p *probe, becameLow, died func(i int)) {
	for s.window.min > 0 && s.low < len(s.byEnd) && s.isLow(s.byEnd[s.low], last) {
		p.tick()
		becameLow(s.byEnd[s.low])
		s.low++
	}
	for s.dead < len(s.byEnd) && !s.isLive(s.byEnd[s.dead], last) {
		p.tick()
		died(s.byEnd[s.dead])
		s.dead++
	}
}

// firstCount is the finding that COUNT with a window reports: the first
// finding of the first window, the one that ends earliest, that holds at
// least so many of the items; nil when there is none. The items are the
// term's findings in file order.
func firstCount(items []item, atLeast uint64, window bounds, p *probe) *item {
	if window.kind == Time {
		items = timedOnly(items)
	}
	s := newSweep(items, window, p)
	ignore := func(int) {}
	for last := range items {
		s.moveTo(last, p, ignore, ignore)
		inWindow := last - s.dead + 1
		if uint64(inWindow) < atLeast { //nolint:gosec // a count is never negative
			continue
		}
		for i := range last {
			p.tick()
			if s.isLive(i, last) {
				return &items[i]
			}
		}
		return &items[last]
	}
	return nil
}

// firstWithin is the first match of a WITHIN: one item per term, in the
// order of the terms; nil when there is none. The items are the findings
// of all its terms in file order, each once, and termsOf gives the terms
// that name a signature, by its rank.
//
// The first match is the window that ends first, and in it, term by term
// in written order, the earliest finding that still lets the other terms
// complete the window.
func firstWithin(items []item, termsOf []termSet, terms int, window bounds, p *probe) []item {
	if window.kind == Time {
		items = timedOnly(items)
	}
	w := &windowSearch{sweep: newSweep(items, window, p), classOf: make([]int, len(termsOf))}
	for rank, set := range termsOf {
		class := slices.Index(w.classes, set)
		if class < 0 {
			class = len(w.classes)
			w.classes = append(w.classes, set)
		}
		w.classOf[rank] = class
	}
	open := newSeats(allTerms(terms), len(w.classes), window.min > 0)
	for last := range items {
		w.moveTo(last, p,
			func(i int) { open.low[w.class(i)]++ },
			func(i int) {
				open.live[w.class(i)]--
				if window.min > 0 {
					open.low[w.class(i)]--
				}
			})
		open.lastClass = w.class(last)
		if last-w.dead+1 >= terms && open.canFill(w.classes, p) {
			return w.fill(last, terms, p)
		}
		open.live[w.class(last)]++
	}
	return nil
}

// termSet is a set of a function's terms, bit i for the i-th; a function
// has at most MaxFunctionTerms, 64.
type termSet uint64

// allTerms is the set of n terms.
func allTerms(n int) termSet { return ^termSet(0) >> (MaxFunctionTerms - n) }

func (s termSet) has(term int) bool { return s&(1<<term) != 0 }

func (s termSet) size() int { return bits.OnesCount64(uint64(s)) }

// windowSearch is the sweep of a WITHIN. Signatures that the same terms
// name form a class: for the question whether the terms can all be filled,
// the findings of one class are the same.
type windowSearch struct {
	*sweep
	// classes are the terms of each class, classOf the class of each
	// rank.
	classes []termSet
	classOf []int
}

func (w *windowSearch) class(i int) int { return w.classOf[w.items[i].rank] }

// fill is the first match of the window that ends at last, which has one.
func (w *windowSearch) fill(last, terms int, p *probe) []item {
	// kind is what decides whether a finding can take a seat: of two
	// findings of one kind, both can or neither can.
	type kind struct {
		class       int
		low, isLast bool
	}
	var inWindow []int
	var kinds []kind
	open := newSeats(allTerms(terms), len(w.classes), w.window.min > 0)
	open.lastClass = w.class(last)
	for i := range last + 1 {
		p.tick()
		k := kind{class: w.class(i), isLast: i == last}
		if i < last {
			if !w.isLive(i, last) {
				continue
			}
			k.low = w.window.min > 0 && w.isLow(i, last)
			open.live[k.class]++
			if k.low {
				open.low[k.class]++
			}
		}
		inWindow, kinds = append(inWindow, i), append(kinds, k)
	}

	taken := make([]bool, len(inWindow))
	match := make([]item, 0, terms)
	for term := range terms {
		refused := map[kind]bool{}
		for c, i := range inWindow {
			p.tick()
			k := kinds[c]
			if taken[c] || refused[k] || !w.classes[k.class].has(term) {
				continue
			}
			next := open.without(term, k.class, k.low, k.isLast)
			if !next.canFill(w.classes, p) {
				refused[k] = true
				continue
			}
			open, taken[c] = next, true
			match = append(match, w.items[i])
			break
		}
	}
	return match
}

// seats is what is still to be filled of a window: the terms without a
// finding, and the findings that can take them.
type seats struct {
	terms termSet
	// live and low count the findings not taken yet, by class, without
	// the last one of the window.
	live, low []int
	// lastClass is the class of the last finding of the window, which must
	// be taken too; -1 once it is.
	lastClass int
	// needsLow says that a low finding must still be taken.
	needsLow bool
}

func newSeats(terms termSet, classes int, needsLow bool) *seats {
	return &seats{terms: terms, live: make([]int, classes), low: make([]int, classes), lastClass: -1, needsLow: needsLow}
}

// without is what is left after a term took a finding.
func (s *seats) without(term, class int, isLow, isLast bool) *seats {
	next := &seats{
		terms: s.terms &^ (1 << term),
		live:  slices.Clone(s.live), low: slices.Clone(s.low),
		lastClass: s.lastClass, needsLow: s.needsLow && !isLow,
	}
	if isLast {
		next.lastClass = -1
		return next
	}
	next.live[class]--
	if isLow {
		next.low[class]--
	}
	return next
}

// canFill reports whether the terms can each take a finding of their own,
// the last one of the window among them while it is not taken, and a low
// one while one is needed.
//
// It is enough to check the parts apart. The sets of findings that
// different terms can take are a matroid: such a set can always be
// extended, with findings of any larger one, to as many. So when every
// term can be filled at all, and the last finding and some low finding can
// take two different terms, there is a way that fills every term and holds
// both.
func (s *seats) canFill(classes []termSet, p *probe) bool {
	lastTerms := ^termSet(0)
	if s.lastClass >= 0 {
		if lastTerms = classes[s.lastClass] & s.terms; lastTerms == 0 {
			return false
		}
	}
	if s.needsLow && !s.lowFits(classes, lastTerms, p) {
		return false
	}
	return s.canFillAll(classes, p)
}

// lowFits reports whether some low finding can take a term while the last
// finding, if it is still to be taken, takes another.
func (s *seats) lowFits(classes []termSet, lastTerms termSet, p *probe) bool {
	for class, count := range s.low {
		p.tick()
		terms := classes[class] & s.terms
		if count > 0 && terms != 0 && (s.lastClass < 0 || (terms|lastTerms).size() >= 2) {
			return true
		}
	}
	return false
}

// canFillAll reports whether every term can take a finding of its own. It
// is a matching of terms to classes, each class giving as many findings as
// it has: terms are seated one by one, and a term that finds its classes
// full asks a term seated there to move. Its work depends on the size of
// the condition, not on the number of findings.
func (s *seats) canFillAll(classes []termSet, p *probe) bool {
	seated := make([][]int, len(classes))
	room := func(class int) int {
		if class == s.lastClass {
			return s.live[class] + 1
		}
		return s.live[class]
	}
	var asked []bool
	var seat func(term int) bool
	seat = func(term int) bool {
		for class, terms := range classes {
			p.tick()
			if asked[class] || !terms.has(term) || room(class) <= 0 {
				continue
			}
			asked[class] = true
			if len(seated[class]) < room(class) {
				seated[class] = append(seated[class], term)
				return true
			}
			for i, other := range seated[class] {
				if seat(other) {
					seated[class][i] = term
					return true
				}
			}
		}
		return false
	}
	for term := range MaxFunctionTerms {
		if !s.terms.has(term) {
			continue
		}
		asked = make([]bool, len(classes))
		if !seat(term) {
			return false
		}
	}
	return true
}
