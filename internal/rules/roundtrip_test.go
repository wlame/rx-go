package rules

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
)

// generator makes random trees of conditions.
//
// Go note: rand.New over a PCG with a fixed seed gives the same numbers
// in every run, so a failure is the same failure each time.
type generator struct {
	*rand.Rand
}

func newGenerator(seed uint64) generator {
	return generator{rand.New(rand.NewPCG(seed, 0))}
}

// pick is one of the items.
func pick[T any](g generator, items ...T) T {
	return items[g.IntN(len(items))]
}

// operand has a plain name, one that holds a keyword as a part, or one
// that starts with a digit.
func (g generator) operand() Operand {
	return Operand{
		Kind: pick(g, AnyName, AnyName, GroupName, TagName),
		Name: pick(g, "a", "out-of-memory", "disk-full", "and-then", "count-of", "404-error", "5m", "x1",
			"sequence-2", "end-of-day", "start-up"),
	}
}

// term is a term of a function: one operand, or an OR of two or three.
func (g generator) term() *Term {
	t := &Term{Operands: []Operand{g.operand()}}
	for g.IntN(4) == 0 && len(t.Operands) < 3 {
		t.Operands = append(t.Operands, g.operand())
	}
	return t
}

// terms are from least to least+2 terms.
func (g generator) terms(least int) []*Term {
	terms := make([]*Term, least+g.IntN(3))
	for i := range terms {
		terms[i] = g.term()
	}
	return terms
}

// distance is any amount of any kind, in assorted units, a time never
// past the language's limit.
func (g generator) distance(kind DistanceKind) Distance {
	d := Distance{Kind: kind, Amount: g.Uint64N(2000)}
	switch kind {
	case Bytes:
		d.Amount = g.Uint64N(50) * pick[uint64](g, 1, 1000, 1<<10, 1<<20, 1<<30)
	case Time:
		d.Amount = g.Uint64N(100) * pick[uint64](g, 1, 250, 1000, 60_000, 3_600_000, 86_400_000)
	}
	return d
}

// rng is a range with one end or both, the lower not above the upper;
// with oneEnded a range with both ends has a lower end of 0.
func (g generator) rng(oneEnded bool) Range {
	kind := pick(g, Lines, Bytes, Time)
	a, b := g.distance(kind).Amount, g.distance(kind).Amount
	r := Range{Kind: kind, Min: min(a, b), Max: max(a, b), HasMin: true, HasMax: true}
	switch g.IntN(3) {
	case 0:
		r.Min, r.HasMin = 0, false
	case 1:
		r.Max, r.HasMax = 0, false
	default:
		if oneEnded {
			r.Min = 0
		}
	}
	return r
}

// function is one of the four functions.
func (g generator) function() Node {
	switch g.IntN(4) {
	case 0:
		return g.sequence()
	case 1:
		return &Within{Terms: g.terms(2), Window: g.rng(false)}
	case 2:
		c := &Count{Term: g.term(), AtLeast: 1 + g.Uint64N(20)}
		if g.IntN(2) == 0 {
			d := g.distance(pick(g, Lines, Bytes, Time))
			c.Window = &d
		}
		return c
	}
	o := &Of{Quantity: pick(g, AtLeastK, AllOf, OneOf), Terms: g.terms(1)}
	if o.Quantity == AtLeastK {
		o.K = 1 + g.Uint64N(uint64(len(o.Terms)))
	}
	return o
}

// sequence has a marker at its start or its end now and then; with one,
// a single term is enough.
func (g generator) sequence() *Sequence {
	s := &Sequence{}
	if g.IntN(4) == 0 {
		s.Start = &Span{}
	}
	if g.IntN(4) == 0 {
		s.End = &Span{}
	}
	least := 2
	if s.Start != nil || s.End != nil {
		least = 1
	}
	s.Terms = g.terms(least)
	for range len(s.Places()) - 1 {
		var step *Range
		if g.IntN(2) == 0 {
			r := g.rng(false)
			step = &r
		}
		s.Steps = append(s.Steps, step)
	}
	if g.IntN(2) == 0 {
		r := g.rng(true)
		s.Overall = &r
	}
	return s
}

// node is a node at most depth levels high. A junction never holds one
// of its own kind, since the parser joins those.
func (g generator) node(depth int, parent Node) Node {
	if depth == 0 || g.IntN(3) == 0 {
		if g.IntN(2) == 0 {
			return &Term{Operands: []Operand{g.operand()}}
		}
		return g.function()
	}
	_, inAnd := parent.(*And)
	_, inOr := parent.(*Or)
	kind := g.IntN(3)
	switch {
	case kind == 0 && !inAnd:
		n := &And{}
		for range 2 + g.IntN(3) {
			n.Children = append(n.Children, g.node(depth-1, n))
		}
		return n
	case kind == 1 && !inOr:
		n := &Or{}
		for range 2 + g.IntN(3) {
			n.Children = append(n.Children, g.node(depth-1, n))
		}
		return n
	}
	n := &Not{}
	n.Operand = g.node(depth-1, n)
	return n
}

// Reading the canonical text of any tree gives that tree, and printing
// it gives the same text.
func TestCanonical_OfGeneratedTreesReadsBack(t *testing.T) {
	g := newGenerator(1)
	for range 4000 {
		tree := newCondition(g.node(4, nil))
		text := tree.Canonical()
		if len(text) > MaxConditionBytes {
			continue // a text the language does not take
		}
		got := withoutPositions(mustParse(t, text))
		if !reflect.DeepEqual(got, tree) {
			t.Fatalf("%q reads as another tree: %q", text, got)
		}
		if again := got.Canonical(); again != text {
			t.Fatalf("%q prints as %q", text, again)
		}
	}
}

// pieces are what random texts are made of: every token of the
// language, near misses, and characters outside it.
var pieces = []string{
	"a", "b-c", "404", "group:", "tag:x", "NOT", "and", "Or", "OF", "ALL", "one", "SEQUENCE",
	"within", "COUNT", "START", "end", "by", "default", "(", ")", "[", "]", "{", "}", ",", "!",
	"&", "&&", "|", "||", "¬", "∧", "∨", "..", "5", "18KB", "18K", "1h", "0.1ms", "1m..1s",
	"-", "+", " ", " ", "\t", "\n", "é", "\"", "'", ".", ":", "\xff",
}

// checkText holds for any text at all: reading it ends without a panic;
// a text that reads prints a text that reads as the same tree; and an
// error points inside the text and can be shown under it.
func checkText(t *testing.T, text string) (accepted bool) {
	t.Helper()
	c, err := Parse(text)
	if err != nil {
		var e *Error
		if !errors.As(err, &e) {
			t.Fatalf("%q: the error %T is no *Error", text, err)
		}
		if e.At.Start < 0 || e.At.Start > e.At.End || e.At.End > len(text) {
			t.Fatalf("%q: the error stands at %v", text, e.At)
		}
		if lines := strings.Count(e.Render(text), "\n"); lines != 2 {
			t.Fatalf("%q: %d line breaks in %q", text, lines, e.Render(text))
		}
		return false
	}
	canonical := c.Canonical()
	// The canonical text may be longer than the text: & is AND there.
	if len(canonical) <= MaxConditionBytes {
		again := mustParse(t, canonical)
		if !reflect.DeepEqual(withoutPositions(again), withoutPositions(c)) || again.Canonical() != canonical {
			t.Fatalf("%q prints %q, which reads as %q", text, canonical, again)
		}
	}
	// The negation check ends too, whichever way.
	_ = c.Check()
	return true
}

func TestParse_OfRandomTexts(t *testing.T) {
	g := newGenerator(2)
	accepted := 0
	for range 20_000 {
		var b strings.Builder
		for range 1 + g.IntN(12) {
			b.WriteString(pick(g, pieces...))
		}
		if checkText(t, b.String()) {
			accepted++
		}
	}
	if accepted < 100 {
		t.Errorf("only %d random texts parsed", accepted)
	}
}

func FuzzParse(f *testing.F) {
	for _, seed := range []string{
		"",
		"a | {slack-token, pii, 100} | [out-of-memory, ..1h, disk-full]",
		"x AND NOT [START, 1h.., (a | tag:b), 20..50, END, 18KB]",
		"COUNT((404-error | group:x), 3, 1h30m) & 2 of (a, b, c)",
		"!(a ∧ ¬b) ∨ ONE OF (c)",
		"[a, 18K, b]",
		"((((((((((a",
		"a\n\tb é",
		"1..2..3-\xff",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		checkText(t, text)
		_ = QuotingHint(text)
	})
}
