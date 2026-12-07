package rules

// Compile parses a condition and runs the negation check: the result is
// ready to be resolved against a catalogue. The error is an *Error of
// Parse or of Condition.Check.
func Compile(text string) (*Condition, error) {
	c, err := Parse(text)
	if err != nil {
		return nil, err
	}
	if err := c.Check(); err != nil {
		return nil, err
	}
	return c, nil
}

// Check is the negation check: a condition must be false for a file with
// no findings at all. a AND NOT b passes; NOT a, a OR NOT b and
// NOT (a OR b) do not, since each holds for an empty file.
//
// The *Error stands at the part of the condition that holds on an empty
// file: the first such alternative of an OR, else the whole node.
func (c *Condition) Check() error {
	if !holdsOnNothing(c.Root) {
		return nil
	}
	return errorAt(vacuousPart(c.Root),
		"the condition is true for a file with no findings at all: put NOT beside a term that must be found, as in a AND NOT b")
}

// holdsOnNothing is the value of a node for a file with no findings:
// every term and every function is false there.
func holdsOnNothing(n Node) bool {
	switch n := n.(type) {
	case *Not:
		return !holdsOnNothing(n.Operand)
	case *And:
		for _, child := range n.Children {
			if !holdsOnNothing(child) {
				return false
			}
		}
		return true
	case *Or:
		return firstVacuous(n) != nil
	}
	return false
}

// vacuousPart is the place to point at in a node that holds on an empty
// file: inside an OR, the first alternative that holds, followed down;
// else the node.
func vacuousPart(n Node) Span {
	if or, ok := n.(*Or); ok {
		return vacuousPart(firstVacuous(or))
	}
	return n.Span()
}

// firstVacuous is the first alternative of an OR that holds on an empty
// file, nil when none does.
func firstVacuous(or *Or) Node {
	for _, child := range or.Children {
		if holdsOnNothing(child) {
			return child
		}
	}
	return nil
}

// Resolved is a condition's operands resolved against a catalogue.
type Resolved struct {
	// Operands are every operand in written order, with the signatures it
	// names. The operands of a bracketed OR term share one Term.
	Operands []ResolvedOperand
	// SignatureIDs are the signatures some operand names, once each, in
	// catalogue order: what a scan for the condition must run.
	SignatureIDs []string
}

// ResolvedOperand is one operand and the signatures it names.
type ResolvedOperand struct {
	// Term is the Number of the operand's term.
	Term int
	// Operand is the operand.
	Operand Operand
	// SignatureIDs are the active signatures it names, one or more, in
	// catalogue order; a group or a tag names several.
	SignatureIDs []string
}
