package rules

import (
	"strconv"
	"strings"
)

// Canonical is the condition's one text, the form rx prints it in: in a
// command it writes, in a rule list and as the key of an answer. It has
// the words NOT, AND and OR, round brackets only, every function by its
// name, the markers as START and END, ranges as ..50, 20.. or 20..50,
// single spaces, and the fewest brackets that keep the meaning. Reading
// it gives the same tree, and printing that tree gives the same text.
func (c *Condition) Canonical() string {
	p := &printer{}
	p.node(c.Root, 0)
	return p.out.String()
}

// String is Canonical.
func (c *Condition) String() string { return c.Canonical() }

// How tightly an operator binds: OR loosest, then AND, then NOT. A term
// and a function are closed, so they bind tightest.
const (
	bindsOr = iota + 1
	bindsAnd
	bindsNot
	bindsClosed
)

// binding is how tightly a node's operator binds.
func binding(n Node) int {
	switch n.(type) {
	case *Or:
		return bindsOr
	case *And:
		return bindsAnd
	case *Not:
		return bindsNot
	}
	return bindsClosed
}

// printer writes a tree into one text.
type printer struct {
	out strings.Builder
}

// write appends texts.
func (p *printer) write(texts ...string) {
	for _, text := range texts {
		p.out.WriteString(text)
	}
}

// node writes n where the operator around it binds with around: in
// round brackets when n binds less tightly.
func (p *printer) node(n Node, around int) {
	if binding(n) < around {
		p.write("(")
		defer p.write(")") // runs when node returns, after n is written
	}
	switch n := n.(type) {
	case *Term:
		// At this level any name reads as a name, so it needs no brackets.
		p.write(n.Operands[0].Word())
	case *Not:
		p.write("NOT ")
		p.node(n.Operand, bindsNot)
	case *And:
		p.children(n.Children, " AND ", bindsAnd)
	case *Or:
		p.children(n.Children, " OR ", bindsOr)
	case *Sequence:
		p.sequence(n)
	case *Within:
		p.write("WITHIN(")
		p.terms(n.Terms)
		p.write(", ", n.Window.Canonical(), ")")
	case *Count:
		p.write("COUNT(")
		p.term(n.Term)
		p.write(", ", strconv.FormatUint(n.AtLeast, 10))
		if n.Window != nil {
			p.write(", ", n.Window.Canonical())
		}
		p.write(")")
	case *Of:
		p.write(quantityText(n), " OF (")
		p.terms(n.Terms)
		p.write(")")
	}
}

// children writes the children of an AND or an OR that binds with own.
// A child is written at one more, so an AND directly under an AND would
// keep its brackets and the tree its shape.
func (p *printer) children(children []Node, word string, own int) {
	for i, child := range children {
		if i > 0 {
			p.write(word)
		}
		p.node(child, own+1)
	}
}

// sequence writes a SEQUENCE: its places with their steps between them,
// then the bound on the whole match.
func (p *printer) sequence(s *Sequence) {
	p.write("SEQUENCE(")
	for i, place := range s.Places() {
		if i > 0 {
			p.write(", ")
			if step := s.Steps[i-1]; step != nil {
				p.write(step.Canonical(), ", ")
			}
		}
		switch place.Kind {
		case PlaceStart:
			p.write("START")
		case PlaceEnd:
			p.write("END")
		case PlaceTerm:
			p.term(place.Term)
		}
	}
	if s.Overall != nil {
		p.write(", ", s.Overall.Canonical())
	}
	p.write(")")
}

// quantityText is the quantity of an Of as it is written.
func quantityText(o *Of) string {
	switch o.Quantity {
	case AllOf:
		return "ALL"
	case OneOf:
		return "ONE"
	}
	return strconv.FormatUint(o.K, 10)
}

// terms writes the terms of a function, separated by commas.
func (p *printer) terms(terms []*Term) {
	for i, t := range terms {
		if i > 0 {
			p.write(", ")
		}
		p.term(t)
	}
}

// term writes a term of a function: its one operand, or (a OR b …). A
// single name that starts with a digit is bracketed too, (404-error),
// since a bare word that starts with a digit is a range there.
func (p *printer) term(t *Term) {
	words := make([]string, len(t.Operands))
	for i, o := range t.Operands {
		words[i] = o.Word()
	}
	text := strings.Join(words, " OR ")
	if len(words) > 1 || looksLikeDistance(text) {
		text = "(" + text + ")"
	}
	p.write(text)
}
