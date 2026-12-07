package rules

import (
	"cmp"
	"maps"
	"math"
	"slices"
)

// The oracle answers a condition from the sentences of the language's
// documentation, with no regard for the work it does: it tries every
// combination of findings and measures every pair. It shares the tree
// with the evaluator and nothing else.

// misreading is one way to read the documentation wrongly. The oracle can
// take one on, so that the test can tell that its generated files hold
// the cases in which that sentence matters.
type misreading string

const (
	asDocumented misreading = ""
	// rawTimes: a time that steps back is not leveled.
	rawTimes misreading = "times as written"
	// sharedTimes: times are leveled over every finding the condition
	// names, not over the function's own terms.
	sharedTimes misreading = "times leveled over the whole condition"
	// unfloored: START's time takes no part in the leveling.
	unfloored misreading = "no time of START in the leveling"
	// startToStart: a distance starts at the start of the earlier finding.
	startToStart misreading = "distances from start to start"
	// anyOrderOnALine: findings on one line follow each other both ways.
	anyOrderOnALine misreading = "no catalogue order on one line"
	// greedy: a sequence takes the first finding each step allows and
	// never goes back.
	greedy misreading = "a greedy sequence"
	// keptCount: COUNT without a window counts the kept findings only.
	keptCount misreading = "a count of the kept findings"
	// capIgnored: every answer is final.
	capIgnored misreading = "always complete"
)

// overstated counts the one case in which "complete" promises too much: a
// COUNT in a window of time whose first finding stands before the end of a
// cut list and whose last one stands after it.
const overstated = "COUNT in a window of time: called final, and open"

// misreadings are all of them.
var misreadings = []misreading{
	rawTimes, sharedTimes, unfloored, startToStart, anyOrderOnALine, greedy, keptCount, capIgnored,
}

// spot is a finding as the oracle sees it, or a marker.
type spot struct {
	Finding
	// rank is the signature's place in the catalogue order of the
	// condition's signatures; startRank and endRank are the markers.
	rank, index int
}

const startRank, endRank = -1, math.MaxInt

func (s spot) isFinding() bool { return s.rank != startRank && s.rank != endRank }

// inFileOrder compares two places of the file: START, the findings by
// start, end, catalogue order and position in their list, END.
func inFileOrder(x, y spot) int {
	if !x.isFinding() || !y.isFinding() {
		return cmp.Compare(x.rank, y.rank)
	}
	return cmp.Or(cmp.Compare(x.StartOffset, y.StartOffset), cmp.Compare(x.EndOffset, y.EndOffset),
		cmp.Compare(x.rank, y.rank), cmp.Compare(x.index, y.index))
}

// said is what the oracle says of one node.
type said struct {
	holds, final bool
	// bound are the findings by term number.
	bound map[int]spot
}

type oracle struct {
	resolved *Resolved
	file     FileFindings
	misreads misreading
	// times are the leveled times of the function being decided.
	times map[spot]int64
	// reached counts what the functions of the condition came to, by a
	// description of the case.
	reached map[string]int
}

// ask is the oracle's answer, in the evaluator's types.
func ask(c *Condition, r *Resolved, file FileFindings, m misreading, reached map[string]int) (Evaluation, error) {
	if c.NeedsTimes() && !file.HasTimestamps {
		return Evaluation{}, ErrNoTimestamps
	}
	var first, last bool
	walkLeaves(c.Root, func(n Node) {
		if s, ok := n.(*Sequence); ok {
			timed := func(r *Range) bool { return r != nil && r.Kind == Time }
			first = first || s.Start != nil && (slices.ContainsFunc(s.Steps, timed) || timed(s.Overall))
			last = last || s.End != nil && (timed(s.Steps[len(s.Steps)-1]) || timed(s.Overall))
		}
	})
	if first && file.Ends.FirstTimeMS == nil {
		return Evaluation{}, ErrNoFirstTime
	}
	if last && file.Ends.LastTimeMS == nil {
		return Evaluation{}, ErrNoLastTime
	}
	o := &oracle{resolved: r, file: file, misreads: m, reached: reached}
	verdict := o.node(c.Root)
	out := Evaluation{Matched: verdict.holds, Complete: verdict.final || m == capIgnored, UntimedFindings: o.untimed(c)}
	if !verdict.holds {
		return out, nil
	}
	for _, number := range slices.Sorted(maps.Keys(verdict.bound)) {
		s := verdict.bound[number]
		id := r.SignatureIDs[s.rank]
		i := slices.IndexFunc(r.Operands, func(op ResolvedOperand) bool {
			return op.Term == number && slices.Contains(op.SignatureIDs, id)
		})
		out.Terms = append(out.Terms, BoundTerm{
			Term: number, Operand: r.Operands[i].Operand.Word(), Signature: id, Index: s.index, Finding: s.Finding,
		})
	}
	return out, nil
}

// ranks are the signatures some terms name.
func (o *oracle) ranks(terms ...*Term) map[int]bool {
	ranks := map[int]bool{}
	for _, op := range o.resolved.Operands {
		if slices.ContainsFunc(terms, func(t *Term) bool { return t.Number == op.Term }) {
			for _, id := range op.SignatureIDs {
				ranks[slices.Index(o.resolved.SignatureIDs, id)] = true
			}
		}
	}
	return ranks
}

func (o *oracle) listOf(rank int) SignatureFindings {
	return o.file.BySignature[o.resolved.SignatureIDs[rank]]
}

// findings are the findings some terms name, each once, in file order.
func (o *oracle) findings(terms ...*Term) []spot {
	var out []spot
	for rank := range o.ranks(terms...) {
		for i, f := range o.listOf(rank).Findings {
			out = append(out, spot{Finding: f, rank: rank, index: i})
		}
	}
	slices.SortFunc(out, inFileOrder)
	return out
}

// node decides a node. "A match holds every true part that is not under
// a NOT"; whether the answer is final follows three-valued logic.
func (o *oracle) node(n Node) said {
	switch n := n.(type) {
	case *Not:
		inner := o.node(n.Operand)
		return said{holds: !inner.holds, final: inner.final}
	case *And:
		return o.joined(n.Children, false)
	case *Or:
		return o.joined(n.Children, true)
	case *Term:
		return o.present([]*Term{n}, 1)
	case *Of:
		verdict := o.present(n.Terms, n.Least())
		o.note("K OF", verdict)
		return verdict
	case *Count:
		return o.count(n)
	case *Within:
		return o.within(n)
	case *Sequence:
		return o.sequence(n)
	}
	panic("a node of an unknown kind")
}

// joined decides an OR (decisive is true: one true child makes it true)
// or an AND (one false child makes it false). It is final when a final
// child decides it, or when every child is final.
func (o *oracle) joined(children []Node, decisive bool) said {
	out := said{holds: !decisive, final: true, bound: map[int]spot{}}
	decidedFinally := false
	for _, child := range children {
		c := o.node(child)
		if c.holds == decisive {
			out.holds = decisive
			decidedFinally = decidedFinally || c.final
		}
		out.final = out.final && c.final
		if c.holds {
			maps.Copy(out.bound, c.bound)
		}
	}
	out.final = out.final || decidedFinally
	return out
}

// present decides "at least least of the terms have a finding": the
// first findings of the first such terms. The count of a signature says
// whether it has findings, so it is always final.
func (o *oracle) present(terms []*Term, least int) said {
	out := said{final: true, bound: map[int]spot{}}
	for _, t := range terms {
		if all := o.findings(t); len(all) > 0 && len(out.bound) < least {
			out.bound[t.Number] = all[0]
		}
	}
	out.holds = len(out.bound) == least
	return out
}

func (o *oracle) count(n *Count) said {
	all := o.findings(n.Term)
	if n.Window == nil {
		total := uint64(0)
		for rank := range o.ranks(n.Term) {
			list := o.listOf(rank)
			if total += uint64(list.Count); o.misreads == keptCount {
				total += uint64(len(list.Findings)) - uint64(list.Count)
			}
		}
		out := said{holds: total >= n.AtLeast, final: true}
		if out.holds {
			out.bound = map[int]spot{n.Term.Number: all[0]}
		}
		o.note("COUNT without a window", out)
		return out
	}
	window := Range{Kind: n.Window.Kind, Max: n.Window.Amount, HasMax: true}
	o.level(nil, n.Term)
	// Every way to take AtLeast findings: the same list for each place,
	// taken in file order.
	var best []spot
	if n.AtLeast <= uint64(len(all)) {
		lists := make([][]spot, n.AtLeast)
		for i := range lists {
			lists[i] = all
		}
		ordered := func(chosen []spot) bool {
			return len(chosen) < 2 || inFileOrder(chosen[len(chosen)-2], chosen[len(chosen)-1]) < 0
		}
		combinations(lists, ordered, func(chosen []spot) {
			if o.spanFits(window, chosen) && (best == nil || endsFirst(chosen, best) < 0) {
				best = slices.Clone(chosen)
			}
		})
	}
	terms, usesTime := []*Term{n.Term}, n.Window.Kind == Time
	wholeWindow := o.positional(terms, usesTime, best)
	if best != nil {
		best = best[:1]
	}
	// The answer names the first finding of the window, and is called
	// final from that finding alone.
	out := o.positional(terms, usesTime, best)
	if o.reached != nil && out.final != wholeWindow.final {
		o.reached[overstated]++
	}
	o.note("COUNT in a window of "+n.Window.Kind.String(), out)
	return out
}

func (o *oracle) within(n *Within) said {
	o.level(nil, n.Terms...)
	lists := make([][]spot, len(n.Terms))
	for i, t := range n.Terms {
		lists[i] = o.findings(t)
	}
	distinct := func(chosen []spot) bool {
		last := chosen[len(chosen)-1]
		return !slices.ContainsFunc(chosen[:len(chosen)-1], func(s spot) bool { return inFileOrder(s, last) == 0 })
	}
	var best []spot
	combinations(lists, distinct, func(chosen []spot) {
		if o.spanFits(n.Window, chosen) && (best == nil || endsFirst(chosen, best) < 0) {
			best = slices.Clone(chosen)
		}
	})
	out := o.positional(n.Terms, n.Window.Kind == Time, best)
	o.note("WITHIN in "+n.Window.Kind.String(), out)
	if n.Window.Min > 0 {
		o.note("WITHIN with a lower end", out)
	}
	return out
}

func (o *oracle) sequence(n *Sequence) said {
	usesTime := isTime(n.Overall) || slices.ContainsFunc(n.Steps, isTime)
	var floor *int64
	if n.Start != nil && usesTime && o.misreads != unfloored {
		floor = o.file.Ends.FirstTimeMS
	}
	o.level(floor, n.Terms...)
	var lists [][]spot
	if n.Start != nil {
		lists = append(lists, []spot{{rank: startRank}})
	}
	for _, t := range n.Terms {
		lists = append(lists, o.findings(t))
	}
	if n.End != nil {
		lists = append(lists, []spot{{rank: endRank}})
	}
	// follows says whether the last place chosen stands after the one
	// before it, at a distance its step takes.
	follows := func(chosen []spot) bool {
		k := len(chosen) - 1
		if k == 0 {
			return true
		}
		earlier, later := chosen[k-1], chosen[k]
		sameLine := earlier.isFinding() && later.isFinding() && earlier.StartOffset == later.StartOffset &&
			earlier.rank != later.rank
		if inFileOrder(earlier, later) >= 0 && (o.misreads != anyOrderOnALine || !sameLine) {
			return false
		}
		return n.Steps[k-1] == nil || o.fits(*n.Steps[k-1], earlier, later)
	}
	whole := func(chosen []spot) bool {
		return n.Overall == nil || o.fits(*n.Overall, chosen[0], chosen[len(chosen)-1])
	}
	var best []spot
	if o.misreads == greedy {
		best = greedyChain(lists, follows, whole)
	} else {
		combinations(lists, follows, func(chosen []spot) {
			if whole(chosen) && (best == nil || slices.CompareFunc(chosen, best, inFileOrder) < 0) {
				best = slices.Clone(chosen)
			}
		})
	}
	best = slices.DeleteFunc(best, func(s spot) bool { return !s.isFinding() })
	out := o.positional(n.Terms, usesTime, best)
	o.noteSequence(n, out)
	return out
}

// greedyChain takes, from each first place, the first place each step
// allows.
func greedyChain(lists [][]spot, follows, whole func([]spot) bool) []spot {
	for _, first := range lists[0] {
		chain := []spot{first}
		for _, list := range lists[1:] {
			i := slices.IndexFunc(list, func(s spot) bool { return follows(append(slices.Clone(chain), s)) })
			if i < 0 {
				break
			}
			chain = append(chain, list[i])
		}
		if len(chain) == len(lists) && whole(chain) {
			return chain
		}
	}
	return nil
}

// combinations calls visit with every way to take one item of each list
// in which every beginning is allowed.
func combinations(lists [][]spot, allowed func([]spot) bool, visit func([]spot)) {
	var extend func(chosen []spot)
	extend = func(chosen []spot) {
		if len(chosen) == len(lists) {
			visit(chosen)
			return
		}
		for _, s := range lists[len(chosen)] {
			if longer := append(chosen, s); allowed(longer) {
				extend(longer)
			}
		}
	}
	extend(make([]spot, 0, len(lists)))
}

// endsFirst compares two sets of findings, one per term: the window whose
// last finding comes first, then the earliest findings term by term.
func endsFirst(x, y []spot) int {
	return cmp.Or(
		inFileOrder(slices.MaxFunc(x, inFileOrder), slices.MaxFunc(y, inFileOrder)),
		slices.CompareFunc(x, y, inFileOrder),
	)
}

// level gives each finding of a function the largest time of the
// function's findings up to it, and at least floor. A finding without a
// time gets none.
func (o *oracle) level(floor *int64, terms ...*Term) {
	scope := o.findings(terms...)
	if o.misreads == sharedTimes {
		scope = nil
		for rank := range o.resolved.SignatureIDs {
			for i, f := range o.listOf(rank).Findings {
				scope = append(scope, spot{Finding: f, rank: rank, index: i})
			}
		}
	}
	o.times = map[spot]int64{}
	for _, s := range scope {
		if s.TimeMS == nil {
			continue
		}
		leveled := *s.TimeMS
		for _, other := range scope {
			if o.misreads != rawTimes && other.TimeMS != nil && inFileOrder(other, s) < 0 {
				leveled = max(leveled, *other.TimeMS)
			}
		}
		if floor != nil {
			leveled = max(leveled, *floor)
		}
		o.times[s] = leveled
	}
}

// fits says whether the distance from one place to a later one is inside
// a range. A place without a time is at no distance in time.
func (o *oracle) fits(r Range, earlier, later spot) bool {
	ends := o.file.Ends
	var from, to int64
	known := true
	timeOf := func(s spot) int64 {
		var at int64
		var ok bool
		switch s.rank {
		case startRank:
			at, ok = *ends.FirstTimeMS, true
		case endRank:
			at, ok = *ends.LastTimeMS, true
		default:
			at, ok = o.times[s]
		}
		known = known && ok
		return at
	}
	fromStart := o.misreads == startToStart
	switch r.Kind {
	case Lines:
		// START is the first line's own place, END the last line's.
		from, to = earlier.EndLine, later.StartLine
		if fromStart {
			from = earlier.StartLine
		}
		if earlier.rank == startRank {
			from = 1
		}
		if later.rank == endRank {
			to = ends.Lines
		}
	case Bytes:
		from, to = earlier.EndOffset, later.StartOffset
		if fromStart {
			from = earlier.StartOffset
		}
		if earlier.rank == startRank {
			from = 0
		}
		if later.rank == endRank {
			to = ends.Bytes
		}
	case Time:
		from, to = timeOf(earlier), timeOf(later)
	}
	distance := uint64(max(0, to-from))
	return known && (!r.HasMin || distance >= r.Min) && (!r.HasMax || distance <= r.Max)
}

// spanFits says whether the largest distance between two of the findings
// is inside a window. A window in time takes findings with a time only.
func (o *oracle) spanFits(window Range, chosen []spot) bool {
	inOrder := slices.SortedFunc(slices.Values(chosen), inFileOrder)
	atMost := Range{Kind: window.Kind, Max: window.Max, HasMax: window.HasMax}
	atLeast := Range{Kind: window.Kind, Min: window.Min, HasMin: window.HasMin}
	wideEnough := window.Min == 0
	for i, earlier := range inOrder {
		if _, ok := o.times[earlier]; !ok && window.Kind == Time {
			return false
		}
		for _, later := range inOrder[i+1:] {
			if !o.fits(atMost, earlier, later) {
				return false
			}
			wideEnough = wideEnough || o.fits(atLeast, earlier, later)
		}
	}
	return wideEnough
}

// positional is the verdict on a function over positions from its first
// match, nil for none. A no is final when no list was cut. A yes stays a
// yes, unless it compares times: the findings past a cap start after the
// last kept one and may raise the time of any finding after it.
func (o *oracle) positional(terms []*Term, usesTime bool, best []spot) said {
	out := said{holds: best != nil, final: true, bound: map[int]spot{}}
	for i, s := range best {
		out.bound[terms[min(i, len(terms)-1)].Number] = s
	}
	for rank := range o.ranks(terms...) {
		list := o.listOf(rank)
		if int64(len(list.Findings)) >= list.Count {
			continue
		}
		lastKept := list.Findings[len(list.Findings)-1]
		after := slices.ContainsFunc(best, func(s spot) bool { return s.StartOffset > lastKept.StartOffset })
		if !out.holds || usesTime && after {
			out.final = false
		}
	}
	return out
}

// untimed counts the findings without a time of the terms at an end of a
// time distance.
func (o *oracle) untimed(c *Condition) int {
	var ends []*Term
	walkLeaves(c.Root, func(n Node) {
		switch n := n.(type) {
		case *Within:
			if n.Window.Kind == Time {
				ends = append(ends, n.Terms...)
			}
		case *Count:
			if n.Window != nil && n.Window.Kind == Time {
				ends = append(ends, n.Term)
			}
		case *Sequence:
			places := n.Places()
			touch := func(r *Range, from, to int) {
				for _, k := range []int{from, to} {
					if isTime(r) && places[k].Kind == PlaceTerm {
						ends = append(ends, places[k].Term)
					}
				}
			}
			for k, step := range n.Steps {
				touch(step, k, k+1)
			}
			touch(n.Overall, 0, len(places)-1)
		}
	})
	count := 0
	for _, s := range o.findings(ends...) {
		if s.TimeMS == nil {
			count++
		}
	}
	return count
}

// note counts a function's verdict under a description of the function.
func (o *oracle) note(what string, verdict said) {
	if o.reached == nil {
		return
	}
	answer := "no"
	if verdict.holds {
		answer = "yes"
	}
	o.reached[what+": "+answer]++
	if !verdict.final {
		o.reached[what+": not final"]++
	}
}

// noteSequence notes a sequence under each thing it is made of.
func (o *oracle) noteSequence(n *Sequence, verdict said) {
	o.note("SEQUENCE", verdict)
	if n.Start != nil {
		o.note("SEQUENCE from START", verdict)
	}
	if n.End != nil {
		o.note("SEQUENCE to END", verdict)
	}
	for _, step := range n.Steps {
		if step != nil {
			o.note("a step in "+step.Kind.String(), verdict)
		}
	}
	switch {
	case n.Overall == nil:
	case n.Overall.HasMax:
		o.note("a whole match of at most", verdict)
	default:
		o.note("a whole match of at least", verdict)
	}
}
