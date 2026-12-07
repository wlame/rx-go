package rules

import (
	"cmp"
	"math"
	"slices"
)

// Evaluating a condition over the findings of one file, without reading
// the file.
//
// There are two levels. A bare operand is true when the file has a
// finding of it, and AND, OR and NOT combine such truths. A function
// speaks about positions (SEQUENCE, WITHIN, COUNT with a window) or counts
// (COUNT without a window, K OF). A term that names several signatures
// stands for all their findings together, in file order.

// Evaluation is the answer of a condition for one file.
type Evaluation struct {
	// Matched says whether the condition holds for the file.
	Matched bool
	// Complete says whether Matched is final: false when the findings
	// past the cap of a signature, which the scan counted and did not
	// keep, could change it. It says nothing about Terms: with a capped
	// signature the first match over every finding may be another one.
	Complete bool
	// UntimedFindings is how many findings took no part in a time
	// distance because they have no time, each counted once: those of the
	// terms at either end of one.
	UntimedFindings int
	// Terms is the first match: the terms that made the condition true
	// and the finding of each, by number. That is every operand and
	// function that is true, that no NOT is above, and whose every parent
	// is true: all the true branches of an OR, not the first one. Empty
	// when Matched is false.
	Terms []BoundTerm
}

// BoundTerm is one term of a match and the finding bound to it.
type BoundTerm struct {
	// Term is the Number of the term.
	Term int
	// Operand is the operand that names the signature found, as a word of
	// a selection (x, group:x, tag:x): in a bracketed OR the first one, in
	// written order, that names it.
	Operand string
	// Signature is the id of the signature found.
	Signature string
	// Index is the finding's position in the signature's Findings, with
	// which a caller finds its own, richer record of it.
	Index int
	// Finding is the finding.
	Finding Finding
}

// FileError says why a condition cannot be evaluated for a file.
type FileError struct {
	// Code is the error's name in a machine-readable answer.
	Code string
	// Message is the sentence a person reads.
	Message string
}

// Error is the message.
func (e *FileError) Error() string { return e.Message }

// The errors of a file, in the order they are checked.
var (
	// ErrNoTimestamps: the condition compares times and the file has no
	// timestamp format.
	ErrNoTimestamps = &FileError{
		Code:    "no_timestamps",
		Message: "the file has no timestamps, and the rule compares times",
	}
	// ErrNoFirstTime: a SEQUENCE with START compares times and the file's
	// first time is not known.
	ErrNoFirstTime = &FileError{
		Code:    "no_first_time",
		Message: "the rule compares times from START, and the file's first time could not be read",
	}
	// ErrNoLastTime: a time distance reaches END and the file's last time
	// is not known: a compressed stream without an index, or a file whose
	// last timestamp lies further back from its end than rx reads.
	ErrNoLastTime = &FileError{
		Code: "no_last_time",
		Message: "the rule compares times up to END, and the file's last time is not known without an index: " +
			"rx index --threshold=0 FILE builds one",
	}
)

// Evaluator is a condition prepared for evaluation: build it once for a
// condition, then evaluate it for each file. It holds no state of an
// evaluation, so several goroutines may use one at the same time.
type Evaluator struct {
	condition *Condition
	// signatureIDs are the signatures the condition names, in catalogue
	// order. A signature's position here is its rank.
	signatureIDs []string
	// terms are the signatures of each term, by Term.Number-1.
	terms      []termSignatures
	needsTimes bool
	fileTimes  FileTimes
}

// termSignatures are the signatures of one term.
type termSignatures struct {
	// operands are its operands in written order.
	operands []operandSignatures
	// ranks are the ranks of all their signatures, each once.
	ranks []int
}

// operandSignatures are the signatures of one operand.
type operandSignatures struct {
	word  string
	ranks []int
}

// NewEvaluator prepares a condition. resolved are its operands resolved
// against a catalogue (signatures.Catalogue.ResolveCondition on the same
// condition).
func NewEvaluator(c *Condition, resolved *Resolved) *Evaluator {
	rankOf := make(map[string]int, len(resolved.SignatureIDs))
	for rank, id := range resolved.SignatureIDs {
		rankOf[id] = rank
	}
	terms := make([]termSignatures, len(c.Terms()))
	for _, operand := range resolved.Operands {
		named := operandSignatures{word: operand.Operand.Word()}
		for _, id := range operand.SignatureIDs {
			named.ranks = append(named.ranks, rankOf[id])
		}
		t := &terms[operand.Term-1]
		t.operands = append(t.operands, named)
		t.ranks = append(t.ranks, named.ranks...)
	}
	for i := range terms {
		terms[i].ranks = distinct(terms[i].ranks)
	}
	return &Evaluator{
		condition: c, signatureIDs: resolved.SignatureIDs, terms: terms,
		needsTimes: c.NeedsTimes(), fileTimes: c.FileTimes(),
	}
}

// distinct are the numbers sorted, each once.
func distinct(numbers []int) []int {
	slices.Sort(numbers)
	return slices.Compact(numbers)
}

// Evaluate is the condition's answer for one file.
//
// The error is a *FileError when the file cannot give the times the
// condition compares, whatever else the condition holds:
// ErrNoTimestamps, then ErrNoFirstTime, then ErrNoLastTime.
func (e *Evaluator) Evaluate(file FileFindings) (Evaluation, error) {
	return e.evaluate(file, &probe{})
}

// evaluate is Evaluate with its steps counted.
func (e *Evaluator) evaluate(file FileFindings, p *probe) (Evaluation, error) {
	switch {
	case e.needsTimes && !file.HasTimestamps:
		return Evaluation{}, ErrNoTimestamps
	case e.fileTimes.First && file.Ends.FirstTimeMS == nil:
		return Evaluation{}, ErrNoFirstTime
	case e.fileTimes.Last && file.Ends.LastTimeMS == nil:
		return Evaluation{}, ErrNoLastTime
	}
	r := &run{Evaluator: e, ends: file.Ends, lists: make([]SignatureFindings, len(e.signatureIDs)), probe: p}
	for rank, id := range e.signatureIDs {
		r.lists[rank] = file.BySignature[id]
	}
	verdict := r.node(e.condition.Root)
	out := Evaluation{Matched: verdict.holds, Complete: verdict.final, UntimedFindings: r.untimed()}
	if verdict.holds {
		for _, b := range verdict.bound {
			out.Terms = append(out.Terms, r.boundTerm(b))
		}
		slices.SortFunc(out.Terms, func(x, y BoundTerm) int { return cmp.Compare(x.Term, y.Term) })
	}
	return out, nil
}

// run is one evaluation over one file.
//
// Go note: the embedded *Evaluator lends run its fields, so r.terms is the
// evaluator's.
type run struct {
	*Evaluator
	ends FileEnds
	// lists are the findings of each signature, by rank.
	lists []SignatureFindings
	probe *probe
}

// verdict is what a node of the condition comes to for the file.
type verdict struct {
	holds bool
	// final says that the findings past a cap cannot change holds.
	final bool
	// bound are the terms the node binds when it holds.
	bound []boundItem
}

// boundItem is a term, by its number, and the finding bound to it.
type boundItem struct {
	term int
	item item
}

// node is the verdict on a node. Every part is evaluated, also where AND
// or OR is decided already: whether the answer is final, and what it
// binds, depend on every part.
func (r *run) node(n Node) verdict {
	switch n := n.(type) {
	case *Not:
		inner := r.node(n.Operand)
		return verdict{holds: !inner.holds, final: inner.final}
	case *And:
		return r.and(n.Children)
	case *Or:
		return r.or(n.Children)
	case *Sequence:
		return r.sequence(n)
	case *Within:
		return r.within(n)
	case *Count:
		return r.count(n)
	case *Of:
		return r.present(n.Terms, n.Least())
	}
	// A bare operand: the interface has no other type.
	return r.present([]*Term{n.(*Term)}, 1)
}

// and is true when every part is. A no is final when one false part is;
// a yes when every part is.
func (r *run) and(children []Node) verdict {
	out := verdict{holds: true, final: true}
	finalNo := false
	for _, child := range children {
		v := r.node(child)
		out.holds = out.holds && v.holds
		out.final = out.final && v.final
		finalNo = finalNo || !v.holds && v.final
		out.bound = append(out.bound, v.bound...)
	}
	if !out.holds {
		return verdict{final: finalNo}
	}
	return out
}

// or is true when any part is. A yes is final when one true part is; a no
// when every part is.
func (r *run) or(children []Node) verdict {
	out := verdict{final: true}
	finalYes := false
	for _, child := range children {
		v := r.node(child)
		out.holds = out.holds || v.holds
		out.final = out.final && v.final
		finalYes = finalYes || v.holds && v.final
		if v.holds {
			out.bound = append(out.bound, v.bound...)
		}
	}
	if out.holds {
		out.final = finalYes
	}
	return out
}

// present is "at least so many of the terms have a finding in the file":
// a bare operand (1 of 1) and K OF. It binds the first finding of each of
// the first so many terms that have one. It is final, since the scan keeps
// at least one finding of every signature it counts.
func (r *run) present(terms []*Term, least int) verdict {
	out := verdict{final: true}
	for _, t := range terms {
		if first, ok := r.first(t); ok && len(out.bound) < least {
			out.bound = append(out.bound, boundItem{t.Number, first})
		}
	}
	if len(out.bound) < least {
		return verdict{final: true}
	}
	out.holds = true
	return out
}

// first is the first finding of a term in file order, false when it has
// none.
func (r *run) first(t *Term) (item, bool) {
	var first item
	found := false
	for _, rank := range r.ranks(t) {
		// A signature's list is in file order.
		if list := r.lists[rank].Findings; len(list) > 0 {
			if it := itemOf(&list[0], rank, 0); !found || compareItems(it, first) < 0 {
				first, found = it, true
			}
		}
	}
	return first, found
}

// count is COUNT(a, N) or COUNT(a, N, W). Without a window it reads the
// scan's counts, which are exact under a cap, and binds the first finding.
//
// With a window it binds the first finding of the window, and whether a
// yes is final is judged from that finding alone. For a window in time
// that can promise too much: when the window goes on past the last kept
// finding of a cut list, a finding past the cap may raise the times there
// and leave fewer findings in the window.
func (r *run) count(n *Count) verdict {
	if n.Window == nil {
		total := uint64(0)
		for _, rank := range r.ranks(n.Term) {
			list := r.lists[rank]
			total += uint64(max(list.Count, int64(len(list.Findings)))) //nolint:gosec // never negative
		}
		first, ok := r.first(n.Term)
		if !ok || total < n.AtLeast {
			return verdict{final: true}
		}
		return verdict{holds: true, final: true, bound: []boundItem{{n.Term.Number, first}}}
	}
	terms := []*Term{n.Term}
	var bound []boundItem
	if first := firstCount(r.items(terms, nil), n.AtLeast, n.Window.bounds(), r.probe); first != nil {
		bound = []boundItem{{n.Term.Number, *first}}
	}
	return r.positional(terms, n.Window.Kind == Time, bound)
}

func (r *run) within(n *Within) verdict {
	termsOf := make([]termSet, len(r.signatureIDs))
	for i, t := range n.Terms {
		for _, rank := range r.ranks(t) {
			termsOf[rank] |= 1 << i
		}
	}
	match := firstWithin(r.items(n.Terms, nil), termsOf, len(n.Terms), n.Window.bounds(), r.probe)
	var bound []boundItem
	for i, it := range match {
		bound = append(bound, boundItem{n.Terms[i].Number, it})
	}
	return r.positional(n.Terms, n.Window.Kind == Time, bound)
}

func (r *run) sequence(n *Sequence) verdict {
	// START is a point before every finding, so its time is a floor of the
	// leveled times whenever the sequence compares times.
	var floor *int64
	if n.Start != nil && n.ComparesTimes() {
		floor = r.ends.FirstTimeMS
	}
	// One list for each place. listsOf says which terms' lists hold the
	// findings of a signature, so one walk over the findings fills them
	// all in file order.
	places := n.Places()
	lists := make([][]item, len(places))
	listsOf := make([][]int, len(r.signatureIDs))
	for i, place := range places {
		switch place.Kind {
		case PlaceStart:
			lists[i] = []item{r.ends.startMarker()}
		case PlaceEnd:
			lists[i] = []item{r.ends.endMarker()}
		case PlaceTerm:
			for _, rank := range r.ranks(place.Term) {
				listsOf[rank] = append(listsOf[rank], i)
			}
		}
	}
	for _, it := range r.items(n.Terms, floor) {
		for _, i := range listsOf[it.rank] {
			lists[i] = append(lists[i], it)
		}
	}
	var bound []boundItem
	for i, it := range firstSequence(n, lists, r.probe) {
		// A marker is no finding and binds nothing.
		if places[i].Kind == PlaceTerm {
			bound = append(bound, boundItem{places[i].Term.Number, it})
		}
	}
	return r.positional(n.Terms, n.ComparesTimes(), bound)
}

// ranks are the ranks of the signatures that some terms name, each once.
func (r *run) ranks(terms ...*Term) []int {
	if len(terms) == 1 {
		return r.terms[terms[0].Number-1].ranks
	}
	var ranks []int
	for _, t := range terms {
		ranks = append(ranks, r.terms[t.Number-1].ranks...)
	}
	return distinct(ranks)
}

// items are the findings that a function's terms name, each once, in file
// order, with their times leveled over these findings and no others: a
// signature named elsewhere in the condition changes nothing here.
func (r *run) items(terms []*Term, floor *int64) []item {
	ranks := r.ranks(terms...)
	size := 0
	for _, rank := range ranks {
		size += len(r.lists[rank].Findings)
	}
	items := make([]item, 0, size)
	for _, rank := range ranks {
		findings := r.lists[rank].Findings
		for i := range findings {
			items = append(items, itemOf(&findings[i], rank, i))
		}
	}
	r.probe.sortItems(items)
	level(items, floor)
	return items
}

// positional is the verdict on a function over positions, from the terms
// of its first match: none when it has no match.
//
// A no is final when the cap cut the list of none of its signatures. A yes
// is final, since the findings it rests on stay, except where the function
// compares times: a finding past a cap may raise the leveled time of every
// finding after it. Such findings start after the last one kept, so the
// times of the findings up to there are safe.
func (r *run) positional(terms []*Term, comparesTimes bool, bound []boundItem) verdict {
	cut, safeUpTo := r.cut(terms)
	if len(bound) == 0 {
		return verdict{final: !cut}
	}
	final := true
	if comparesTimes {
		for _, b := range bound {
			final = final && b.item.startOffset <= safeUpTo
		}
	}
	return verdict{holds: true, final: final, bound: bound}
}

// cut reports whether the cap cut the list of a signature that the terms
// name, and the start of the last finding up to which no list was cut.
func (r *run) cut(terms []*Term) (cut bool, safeUpTo int64) {
	safeUpTo = math.MaxInt64
	for _, rank := range r.ranks(terms...) {
		list := r.lists[rank]
		kept := len(list.Findings)
		if int64(kept) >= list.Count {
			continue
		}
		cut = true
		if kept == 0 {
			return true, math.MinInt64
		}
		safeUpTo = min(safeUpTo, list.Findings[kept-1].StartOffset)
	}
	return cut, safeUpTo
}

// boundTerm is a bound item as the answer gives it.
func (r *run) boundTerm(b boundItem) BoundTerm {
	out := BoundTerm{
		Term: b.term, Signature: r.signatureIDs[b.item.rank],
		Index: b.item.index, Finding: r.lists[b.item.rank].Findings[b.item.index],
	}
	for _, operand := range r.terms[b.term-1].operands {
		if slices.Contains(operand.ranks, b.item.rank) {
			out.Operand = operand.word
			break
		}
	}
	return out
}

// untimed is how many findings without a time the terms at an end of a
// time distance name, each counted once.
func (r *run) untimed() int {
	ends := timeEnds(r.condition.Root)
	if len(ends) == 0 {
		return 0
	}
	count := 0
	for _, rank := range r.ranks(ends...) {
		for i := range r.lists[rank].Findings {
			if r.lists[rank].Findings[i].TimeMS == nil {
				count++
			}
		}
	}
	return count
}

// timeEnds are the terms at an end of a time distance: in a SEQUENCE those
// beside a step in time, and the first and the last place under a bound in
// time; every term of a WITHIN or a COUNT whose window is a time.
func timeEnds(root Node) []*Term {
	var ends []*Term
	walkLeaves(root, func(n Node) {
		switch n := n.(type) {
		case *Sequence:
			for i, timed := range n.placesWithTimes() {
				if place := n.Places()[i]; timed && place.Kind == PlaceTerm {
					ends = append(ends, place.Term)
				}
			}
		case *Within:
			if n.Window.Kind == Time {
				ends = append(ends, n.Terms...)
			}
		case *Count:
			if n.Window != nil && n.Window.Kind == Time {
				ends = append(ends, n.Term)
			}
		}
	})
	return ends
}
