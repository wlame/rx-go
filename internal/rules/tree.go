package rules

// The tree of a parsed condition has two levels. At the top, AND, OR and
// NOT speak about the file: a bare operand is true when the file holds a
// finding of it. Below them, a function (SEQUENCE, WITHIN, COUNT, K OF)
// speaks about the positions of findings, and its arguments are terms.

// Condition is a parsed condition.
type Condition struct {
	// Root is the top of the tree.
	Root Node
}

// Node is one node of a condition: *Term, *Not, *And, *Or, *Sequence,
// *Within, *Count or *Of.
//
// Go note: the unexported method node closes the interface. No other
// package can implement it, so a type switch over the eight types covers
// every node there is.
type Node interface {
	// Span is where the node was written.
	Span() Span
	node()
}

// Term is one place of the condition that a finding is bound to when the
// condition holds. At the boolean level it is a bare operand; as an
// argument of a function it is an operand, or a bracketed OR of operands
// ((a | b), a finding of any of them).
type Term struct {
	// Number is the term's position in the condition: 1 for the first
	// term written, 2 for the next, and so on, across functions and the
	// boolean level alike. An answer names the finding bound to a term by
	// this number.
	Number int
	// Operands are its operands, in written order: one or more in a
	// function, exactly one at the boolean level.
	Operands []Operand
	// At is where it was written, its brackets included.
	At Span
}

// OperandKind is which kinds of name an operand may be, as in a
// selection.
type OperandKind int

const (
	// AnyName is a bare word: an id first, then a group, then a tag.
	AnyName OperandKind = iota
	// GroupName is group:x, a group only.
	GroupName
	// TagName is tag:x, a tag only.
	TagName
)

// Operand is a selection word that names signatures.
type Operand struct {
	// Kind is which kinds of name it may be.
	Kind OperandKind
	// Name is the name in lower case, without its group: or tag: prefix.
	Name string
	// At is where it was written.
	At Span
}

// Word is the operand as a word of a selection: x, group:x or tag:x.
func (o Operand) Word() string {
	switch o.Kind {
	case GroupName:
		return groupPrefix + o.Name
	case TagName:
		return tagPrefix + o.Name
	}
	return o.Name
}

// Not is NOT x: true when x is false.
type Not struct {
	// Operand is the negated node.
	Operand Node
	// At is from NOT to the end of its operand.
	At Span
}

// And is a AND b AND …: true when every child is. It never directly
// holds another And: a AND (b AND c) is read as a AND b AND c.
type And struct {
	// Children are the joined nodes, two or more, in written order.
	Children []Node
	// At is from the first child's start to the last child's end.
	At Span
}

// Or is a OR b OR …: true when any child is. It never directly holds
// another Or.
type Or struct {
	// Children are the joined nodes, two or more, in written order.
	Children []Node
	// At is from the first child's start to the last child's end.
	At Span
}

// Sequence is SEQUENCE(a, R1, b, R2, c, R), or [a, R1, b, R2, c, R]:
// findings of the terms in this order, each step's distance inside its
// range, and the whole match inside the last range when there is one.
//
// Its places are, in written order: START when it is written (it stands
// only first), the terms, and END when it is written (only last). A
// marker is a point of the file, not a finding: START is before line 1,
// END after the last line. It has no term number, so the terms' numbers
// are the same with and without markers.
type Sequence struct {
	// Start is where START was written; nil when it was not.
	Start *Span
	// Terms are the terms in order: one or more, and two or more without
	// a marker.
	Terms []*Term
	// End is where END was written; nil when it was not.
	End *Span
	// Steps are the ranges of the steps, one fewer than the places:
	// Steps[i] is between place i and place i+1 of Places. Nil means any
	// distance.
	Steps []*Range
	// Overall bounds the whole match, from the first place to the last,
	// markers included; nil when it is not bounded.
	Overall *Range
	// At is from the function's name or [ to its closing bracket.
	At Span
}

// Within is WITHIN(a, b, …, R), or {a, b, …, R}: findings of every term
// inside one window of R, in any order.
type Within struct {
	// Terms are the terms, two or more.
	Terms []*Term
	// Window is the window.
	Window Range
	// At is from the function's name or { to its closing bracket.
	At Span
}

// Count is COUNT(a, N) or COUNT(a, N, W): at least N findings of the
// term, inside one window W when it is given, else in the whole file.
type Count struct {
	// Term is the counted term.
	Term *Term
	// AtLeast is the least number of findings, 1 or more.
	AtLeast uint64
	// Window is the window, one distance; nil for the whole file.
	Window *Distance
	// At is from COUNT to its closing bracket.
	At Span
}

// QuantityKind is how the number of an Of is written.
type QuantityKind int

const (
	// AtLeastK is K OF: at least K terms, K from 1 to their number.
	AtLeastK QuantityKind = iota
	// AllOf is ALL OF: every term.
	AllOf
	// OneOf is ONE OF: at least one term.
	OneOf
)

// Of is K OF (a, b, …), ALL OF (…) or ONE OF (…): at least so many of
// the terms have a finding in the file.
type Of struct {
	// Quantity is how the number was written.
	Quantity QuantityKind
	// K is the number of K OF; 0 for ALL OF and ONE OF.
	K uint64
	// Terms are the terms, one or more.
	Terms []*Term
	// At is from the quantity to the closing bracket.
	At Span
}

// Least is the least number of terms that must have a finding.
func (o *Of) Least() int {
	switch o.Quantity {
	case AllOf:
		return len(o.Terms)
	case OneOf:
		return 1
	}
	// INVARIANT: the parser holds K to the number of terms.
	return int(o.K) //nolint:gosec // at most MaxFunctionTerms
}

// Span is where the term was written.
func (t *Term) Span() Span { return t.At }

// Span is where the NOT and its operand were written.
func (n *Not) Span() Span { return n.At }

// Span is where the children were written.
func (a *And) Span() Span { return a.At }

// Span is where the children were written.
func (o *Or) Span() Span { return o.At }

// Span is where the function was written.
func (s *Sequence) Span() Span { return s.At }

// Span is where the function was written.
func (w *Within) Span() Span { return w.At }

// Span is where the function was written.
func (c *Count) Span() Span { return c.At }

// Span is where the function was written.
func (o *Of) Span() Span { return o.At }

func (*Term) node()     {}
func (*Not) node()      {}
func (*And) node()      {}
func (*Or) node()       {}
func (*Sequence) node() {}
func (*Within) node()   {}
func (*Count) node()    {}
func (*Of) node()       {}

// PlaceKind is what stands at a place of a Sequence.
type PlaceKind int

const (
	// PlaceTerm is a term.
	PlaceTerm PlaceKind = iota
	// PlaceStart is START, the start of the file.
	PlaceStart
	// PlaceEnd is END, the end of the file.
	PlaceEnd
)

// Place is one place of a Sequence: a marker or a term.
type Place struct {
	Kind PlaceKind
	// Term is the term of a PlaceTerm, nil for a marker.
	Term *Term
}

// Places are the places of the sequence in written order: START, the
// terms, END.
func (s *Sequence) Places() []Place {
	places := make([]Place, 0, len(s.Terms)+2)
	if s.Start != nil {
		places = append(places, Place{Kind: PlaceStart})
	}
	for _, t := range s.Terms {
		places = append(places, Place{Kind: PlaceTerm, Term: t})
	}
	if s.End != nil {
		places = append(places, Place{Kind: PlaceEnd})
	}
	return places
}

// ComparesTimes reports whether some step or the bound on the whole
// match is a time.
func (s *Sequence) ComparesTimes() bool {
	for _, r := range s.Steps {
		if isTime(r) {
			return true
		}
	}
	return isTime(s.Overall)
}

// endMeetsTime reports whether a time distance has END at one end: the
// step before it, or the bound on the whole match.
func (s *Sequence) endMeetsTime() bool {
	return s.End != nil && (isTime(s.Steps[len(s.Steps)-1]) || isTime(s.Overall))
}

// isTime reports whether a range that may be absent is a time.
func isTime(r *Range) bool {
	return r != nil && r.Kind == Time
}

// newCondition is the condition with a root, its terms numbered in
// written order.
func newCondition(root Node) *Condition {
	c := &Condition{Root: root}
	for i, t := range c.Terms() {
		t.Number = i + 1
	}
	return c
}

// walkLeaves calls visit for each bare term and each function under a
// node, in written order: the parts of a condition that AND, OR and NOT
// join.
func walkLeaves(n Node, visit func(Node)) {
	switch n := n.(type) {
	case *Not:
		walkLeaves(n.Operand, visit)
	case *And:
		for _, child := range n.Children {
			walkLeaves(child, visit)
		}
	case *Or:
		for _, child := range n.Children {
			walkLeaves(child, visit)
		}
	default:
		visit(n)
	}
}

// Terms are every term of the condition in written order; the i-th has
// the Number i+1.
func (c *Condition) Terms() []*Term {
	var terms []*Term
	walkLeaves(c.Root, func(n Node) {
		switch n := n.(type) {
		case *Term:
			terms = append(terms, n)
		case *Sequence:
			terms = append(terms, n.Terms...)
		case *Within:
			terms = append(terms, n.Terms...)
		case *Count:
			terms = append(terms, n.Term)
		case *Of:
			terms = append(terms, n.Terms...)
		}
	})
	return terms
}

// NeedsTimes reports whether the condition compares times: a range of a
// SEQUENCE or a WITHIN, or the window of a COUNT, is a time. Such a
// condition needs the times of its findings, and cannot be answered for
// a file without timestamps.
func (c *Condition) NeedsTimes() bool {
	needs := false
	walkLeaves(c.Root, func(n Node) {
		switch n := n.(type) {
		case *Sequence:
			needs = needs || n.ComparesTimes()
		case *Within:
			needs = needs || n.Window.Kind == Time
		case *Count:
			needs = needs || n.Window != nil && n.Window.Kind == Time
		}
	})
	return needs
}

// FileTimes says which of the file's times a condition reads for its
// markers.
type FileTimes struct {
	// First is the file's first time: some SEQUENCE holds START and
	// compares times. START's time takes part in that sequence's leveling
	// of times, also when the time distance does not touch it.
	First bool
	// Last is the file's last time: some time distance has END at one
	// end.
	Last bool
}

// FileTimes are the file's times the condition's markers read. Lines and
// bytes to a marker need no time.
func (c *Condition) FileTimes() FileTimes {
	var times FileTimes
	walkLeaves(c.Root, func(n Node) {
		if s, ok := n.(*Sequence); ok {
			times.First = times.First || s.Start != nil && s.ComparesTimes()
			times.Last = times.Last || s.endMeetsTime()
		}
	})
	return times
}
