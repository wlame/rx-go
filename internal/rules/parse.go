package rules

import (
	"errors"
	"strconv"
	"strings"
)

// The parser reads tokens into a Condition by recursive descent over
// this grammar (keywords in any ASCII case):
//
//	condition = or
//	or        = and  { OR and }
//	and       = unary { AND unary }
//	unary     = NOT unary | primary
//	primary   = operand | function | "(" condition ")"
//	function  = "SEQUENCE" "(" steps ")"  |  "[" steps "]"
//	          | "WITHIN"   "(" window ")" |  "{" window "}"
//	          | "COUNT"    "(" term "," number [ "," distance ] ")"
//	          | ( number | "ALL" | "ONE" ) "OF" "(" term { "," term } ")"
//	steps     = [ "START" "," [ range "," ] ] term { "," [ range "," ] term }
//	            [ "," [ range "," ] "END" ] [ "," range ]
//	window    = term "," term { "," term } "," range
//	term      = operand | "(" operand { OR operand } ")"
//	operand   = word | "group:" word | "tag:" word
//	range     = distance | distance ".." [ distance ] | ".." distance
//
// START and END stand only first and last in a SEQUENCE, which needs at
// least two places and one term besides them. Inside a function a word
// that starts with a digit or a dot is a range or a number, never a
// name; a name that starts with a digit is written in brackets there,
// (404-error).
//
// INVARIANT: brackets and NOT nest at most MaxNestingDepth levels, so no
// text can exhaust the stack.

// The function names, as error texts write them.
const (
	nameSequence = "SEQUENCE"
	nameWithin   = "WITHIN"
	nameCount    = "COUNT"
	nameOf       = "K OF"
)

// The words of a selection an operand may start with or must not be.
const (
	groupPrefix = "group:"
	tagPrefix   = "tag:"
	wordDefault = "default"
)

// The refusals of a marker: START or END out of its place, and a
// SEQUENCE of markers alone.
const (
	startPlace  = "START marks the start of the file and stands only first in SEQUENCE, as [START, ..1h, a]"
	endPlace    = "END marks the end of the file and stands only last in SEQUENCE, as [a, 100MB.., END]"
	markersOnly = "SEQUENCE needs a signature term besides START and END, as [START, ..1h, a]"
)

// The refusals of a range or a number out of its place.
const (
	sequenceStartsWithTerm = "SEQUENCE starts with a term, as SEQUENCE(a, ..5, b)"
	twoRangesInARow        = "two ranges in a row: a range of SEQUENCE stands between two terms or after the last one"
	overallTakesOneEnd     = "the range after the last term of SEQUENCE bounds the whole match and takes one end, as ..1h or 10..; a range with both ends stands between two terms"
	withinRangeLast        = "WITHIN takes its range last, as WITHIN(a, b, 5m)"
	withinOneRange         = "WITHIN takes one range, after its terms"
	withinNeedsRange       = "WITHIN needs a range last, as WITHIN(a, b, 5m)"
	countTermFirst         = "COUNT takes a term first, as COUNT(a, 10)"
	countNeedsNumber       = "COUNT needs a number of findings after its term, as COUNT(a, 10)"
	countOneTerm           = "COUNT counts one term, as COUNT(a, 10, 5m)"
	countThreeArguments    = "COUNT takes a term, a number and a window, as COUNT(a, 10, 5m)"
	ofTermsOnly            = "K OF (…) takes terms only, as 2 OF (a, b, c)"
)

// expectedPrimary is what the grammar needs where a term of the boolean
// level starts.
const expectedPrimary = "a name, NOT, a bracket or a function"

// Parse reads a condition. Its operands stay unresolved, and the
// negation check is not run (see Compile).
//
// The error is an *Error at the first fault: a text over
// MaxConditionBytes, an empty text, a character or a word outside the
// language, a fault of the grammar, nesting past MaxNestingDepth, a
// distance or range that does not read, or a function whose arguments do
// not fit it.
func Parse(text string) (*Condition, error) {
	if len(text) > MaxConditionBytes {
		return nil, errorAt(Span{MaxConditionBytes, len(text)},
			"the condition is %d bytes; at most %d are taken", len(text), MaxConditionBytes)
	}
	toks, err := tokens(text)
	if err != nil {
		return nil, err
	}
	if len(toks) == 0 {
		return nil, errorAt(Span{0, len(text)}, "the condition is empty: name a signature, a group or a tag")
	}
	p := &parser{tokens: toks, end: len(text)}
	root, err := p.or(0)
	if err != nil {
		return nil, err
	}
	if t, ok := p.peek(); ok {
		switch t.kind {
		case tokenAnd, tokenOr, tokenComma, tokenRoundClose, tokenSquareClose, tokenCurlyClose:
			return nil, p.expected("AND, OR or the end of the condition")
		default:
			return nil, errorAt(t.at, "%s: write AND or OR between two terms", t.text)
		}
	}
	return newCondition(root), nil
}

// parser is the state of one parse: the tokens and the next one to read.
type parser struct {
	tokens []token
	// next is the index of the next token.
	next int
	// end is the text's length, the place of "the end of the condition".
	end int
}

// peek is the next token, not taken; false at the end of the text.
func (p *parser) peek() (token, bool) {
	if p.next < len(p.tokens) {
		return p.tokens[p.next], true
	}
	return token{}, false
}

// nextIs reports whether the next token is of a kind.
func (p *parser) nextIs(kind tokenKind) bool {
	t, ok := p.peek()
	return ok && t.kind == kind
}

// accept takes the next token when it is of a kind, and says whether it
// was.
func (p *parser) accept(kind tokenKind) (token, bool) {
	if !p.nextIs(kind) {
		return token{}, false
	}
	p.next++
	return p.tokens[p.next-1], true
}

// take takes the next token when it is of a kind, else it returns the
// error "expected what, found …".
func (p *parser) take(kind tokenKind, what string) error {
	if _, ok := p.accept(kind); !ok {
		return p.expected(what)
	}
	return nil
}

// expected is the error "expected what, found …" at the next token, or
// at the end of the text.
func (p *parser) expected(what string) error {
	at, found := Span{p.end, p.end}, "the end of the condition"
	if t, ok := p.peek(); ok {
		at, found = t.at, t.text
	}
	return errorAt(at, "expected %s, found %s", what, found)
}

// or = and { OR and }.
func (p *parser) or(depth int) (Node, error) {
	var children []Node
	for {
		child, err := p.and(depth)
		if err != nil {
			return nil, err
		}
		// a OR (b OR c) is one Or of three: the children of a bracketed Or
		// take its place.
		if inner, ok := child.(*Or); ok {
			children = append(children, inner.Children...)
		} else {
			children = append(children, child)
		}
		if _, more := p.accept(tokenOr); !more {
			break
		}
	}
	if len(children) == 1 {
		return children[0], nil
	}
	return &Or{Children: children, At: spanOf(children)}, nil
}

// and = unary { AND unary }.
func (p *parser) and(depth int) (Node, error) {
	var children []Node
	for {
		child, err := p.unary(depth)
		if err != nil {
			return nil, err
		}
		if inner, ok := child.(*And); ok {
			children = append(children, inner.Children...)
		} else {
			children = append(children, child)
		}
		if _, more := p.accept(tokenAnd); !more {
			break
		}
	}
	if len(children) == 1 {
		return children[0], nil
	}
	return &And{Children: children, At: spanOf(children)}, nil
}

// spanOf is from the first node's start to the last one's end.
func spanOf(nodes []Node) Span {
	return nodes[0].Span().to(nodes[len(nodes)-1].Span())
}

// unary = NOT unary | primary.
func (p *parser) unary(depth int) (Node, error) {
	not, ok := p.accept(tokenNot)
	if !ok {
		return p.primary(depth)
	}
	inner, err := deeper(depth, not.at)
	if err != nil {
		return nil, err
	}
	operand, err := p.unary(inner)
	if err != nil {
		return nil, err
	}
	return &Not{Operand: operand, At: not.at.to(operand.Span())}, nil
}

// primary = operand | function | "(" condition ")".
func (p *parser) primary(depth int) (Node, error) {
	t, ok := p.peek()
	if !ok {
		return nil, p.expected(expectedPrimary)
	}
	switch t.kind {
	case tokenRoundOpen:
		return p.bracketed(depth)
	case tokenSquareOpen:
		if err := p.enter(t, depth, ""); err != nil {
			return nil, err
		}
		return p.sequence(t, tokenSquareClose)
	case tokenCurlyOpen:
		if err := p.enter(t, depth, ""); err != nil {
			return nil, err
		}
		return p.within(t, tokenCurlyClose)
	case tokenSequence:
		if err := p.enter(t, depth, nameSequence); err != nil {
			return nil, err
		}
		return p.sequence(t, tokenRoundClose)
	case tokenWithin:
		if err := p.enter(t, depth, nameWithin); err != nil {
			return nil, err
		}
		return p.within(t, tokenRoundClose)
	case tokenCount:
		if err := p.enter(t, depth, nameCount); err != nil {
			return nil, err
		}
		return p.count(t)
	case tokenAll, tokenOne:
		return p.quantified(t, depth)
	case tokenStart, tokenEnd:
		return nil, markerOutOfPlace(t)
	case tokenWord:
		return p.word(t, depth)
	}
	return nil, p.expected(expectedPrimary)
}

// bracketed is "(" condition ")", the bracket not yet taken.
func (p *parser) bracketed(depth int) (Node, error) {
	open := p.tokens[p.next]
	p.next++
	inner, err := deeper(depth, open.at)
	if err != nil {
		return nil, err
	}
	n, err := p.or(inner)
	if err != nil {
		return nil, err
	}
	if err := p.take(tokenRoundClose, "AND, OR or )"); err != nil {
		return nil, err
	}
	return n, nil
}

// enter takes the opening of a function, its first token first: a
// bracket alone when name is "", else the name and its "(". A function
// is one level of nesting.
func (p *parser) enter(first token, depth int, name string) error {
	p.next++
	if name != "" {
		if err := p.take(tokenRoundOpen, "( after "+name); err != nil {
			return err
		}
	}
	_, err := deeper(depth, first.at)
	return err
}

// word is what a plain word starts at the boolean level: K OF (…), or a
// bare operand.
func (p *parser) word(t token, depth int) (Node, error) {
	if following := p.next + 1; following < len(p.tokens) && p.tokens[following].kind == tokenOf {
		if !isAllDigits(t.text) {
			return nil, errorAt(t.at, "expected a whole number, ALL or ONE before OF, found %s", t.text)
		}
		return p.quantified(t, depth)
	}
	p.next++
	if t.text[0] == '.' || strings.Contains(t.text, rangeMark) {
		return nil, errorAt(t.at, "%s is a distance; it stands only inside SEQUENCE, WITHIN or COUNT", t.text)
	}
	return operandTerm(t)
}

// quantified is K OF (…), ALL OF (…) or ONE OF (…), starting at the
// quantity first, not yet taken.
func (p *parser) quantified(first token, depth int) (Node, error) {
	p.next++
	if _, ok := p.accept(tokenOf); !ok {
		quantity := strings.ToUpper(first.text)
		return nil, errorAt(first.at, "%s is written %s OF (a, b, ...)", quantity, quantity)
	}
	if err := p.take(tokenRoundOpen, "( after OF"); err != nil {
		return nil, err
	}
	if _, err := deeper(depth, first.at); err != nil {
		return nil, err
	}
	return p.of(first)
}

// argKind is what an argument of a function is, before the function
// sorts it.
type argKind int

const (
	// argTerm is a term.
	argTerm argKind = iota
	// argMeasure is a word to be read as a range, a distance or a number.
	argMeasure
	// argStart and argEnd are the markers; only SEQUENCE takes one.
	argStart
	argEnd
)

// arg is one argument of a function: the token it starts with, where it
// was written, and the term of an argTerm.
type arg struct {
	kind argKind
	from token
	at   Span
	term *Term
}

// args are the arguments of a function up to its closing bracket, which
// is taken, and that bracket's place. An empty list is no error here:
// each function says how many terms it needs.
func (p *parser) args(name string, closing tokenKind) ([]arg, Span, error) {
	if t, ok := p.accept(closing); ok {
		return nil, t.at, nil
	}
	var args []arg
	terms := 0
	for {
		a, err := p.arg(name)
		if err != nil {
			return nil, Span{}, err
		}
		if a.kind == argTerm {
			if terms++; terms > MaxFunctionTerms {
				return nil, Span{}, errorAt(a.at, "%s has more than %d terms", name, MaxFunctionTerms)
			}
		}
		args = append(args, a)
		if t, ok := p.accept(closing); ok {
			return args, t.at, nil
		}
		if err := p.take(tokenComma, ", or "+closingText[closing]); err != nil {
			return nil, Span{}, err
		}
	}
}

// closingText is each closing bracket as an error text writes it.
var closingText = map[tokenKind]string{
	tokenRoundClose:  ")",
	tokenSquareClose: "]",
	tokenCurlyClose:  "}",
}

// arg is one argument of the function name.
func (p *parser) arg(name string) (arg, error) {
	t, ok := p.peek()
	if !ok {
		return arg{}, p.expected("a term")
	}
	switch t.kind {
	case tokenWord:
		p.next++
		if looksLikeDistance(t.text) {
			if p.nextIs(tokenOf) {
				return arg{}, nestedFunction(t, name)
			}
			return arg{kind: argMeasure, from: t, at: t.at}, nil
		}
		term, err := operandTerm(t)
		if err != nil {
			return arg{}, err
		}
		return arg{kind: argTerm, from: t, at: t.at, term: term}, nil
	case tokenRoundOpen:
		p.next++
		term, err := p.orTerm(t, name)
		if err != nil {
			return arg{}, err
		}
		return arg{kind: argTerm, from: t, at: term.At, term: term}, nil
	case tokenStart:
		p.next++
		return arg{kind: argStart, from: t, at: t.at}, nil
	case tokenEnd:
		p.next++
		return arg{kind: argEnd, from: t, at: t.at}, nil
	case tokenSquareOpen, tokenCurlyOpen, tokenSequence, tokenWithin, tokenCount, tokenAll, tokenOne:
		return arg{}, nestedFunction(t, name)
	case tokenNot, tokenAnd, tokenOr:
		return arg{}, termNotAName(t, name)
	}
	return arg{}, p.expected("a term")
}

// orTerm is "(" operand { OR operand } ")" in the function name, the (
// already taken. Here any word is a name, one that starts with a digit
// too.
func (p *parser) orTerm(open token, name string) (*Term, error) {
	term := &Term{}
	for {
		t, ok := p.peek()
		if !ok {
			return nil, p.expected("a name")
		}
		switch t.kind {
		case tokenWord:
			p.next++
			operand, err := readOperand(t)
			if err != nil {
				return nil, err
			}
			term.Operands = append(term.Operands, operand)
		case tokenNot, tokenAnd, tokenOr, tokenRoundOpen, tokenSquareOpen, tokenCurlyOpen:
			return nil, termNotAName(t, name)
		case tokenStart, tokenEnd:
			return nil, markerOutOfPlace(t)
		case tokenOf, tokenAll, tokenOne, tokenSequence, tokenWithin, tokenCount:
			return nil, nestedFunction(t, name)
		default:
			return nil, p.expected("a name")
		}
		if t, ok := p.accept(tokenRoundClose); ok {
			term.At = open.at.to(t.at)
			return term, nil
		}
		if _, ok := p.accept(tokenOr); !ok {
			if t, _ := p.peek(); t.kind == tokenAnd || t.kind == tokenNot {
				return nil, termNotAName(t, name)
			}
			return nil, p.expected("OR or )")
		}
	}
}

// sequence is steps up to the bracket closing, the function opened at
// first.
func (p *parser) sequence(first token, closing tokenKind) (Node, error) {
	args, end, err := p.args(nameSequence, closing)
	if err != nil {
		return nil, err
	}
	s := &Sequence{At: first.at.to(end)}
	lastPlace := lastPlaceOf(args)
	places := 0
	// pending is the range written since the last place: the step to the
	// next place, or after the last one the bound on the whole match.
	var pending *Range
	for i, a := range args {
		if a.kind == argMeasure {
			switch {
			case places == 0:
				return nil, errorAt(a.at, sequenceStartsWithTerm)
			case pending != nil:
				return nil, errorAt(a.at, twoRangesInARow)
			}
			r, err := readRange(a.from)
			if err != nil {
				return nil, err
			}
			pending = &r
			continue
		}
		if a.kind == argStart && places > 0 || a.kind == argEnd && i != lastPlace {
			return nil, markerOutOfPlace(a.from)
		}
		if places > 0 {
			s.Steps = append(s.Steps, pending)
			pending = nil
		}
		places++
		switch a.kind {
		case argStart:
			s.Start = &args[i].at
		case argEnd:
			s.End = &args[i].at
		default:
			s.Terms = append(s.Terms, a.term)
		}
	}
	if len(s.Terms) == 0 && places > 0 {
		return nil, errorAt(s.At, markersOnly)
	}
	if places < 2 {
		return nil, fewTerms(s.At, nameSequence, 2)
	}
	if err := refuseTwoEndedOverall(pending); err != nil {
		return nil, err
	}
	s.Overall = pending
	return s, nil
}

// lastPlaceOf is the index of the last argument that is a place (a term
// or a marker), where alone END may stand; -1 when there is none.
func lastPlaceOf(args []arg) int {
	for i := len(args) - 1; i >= 0; i-- {
		if args[i].kind != argMeasure {
			return i
		}
	}
	return -1
}

// refuseTwoEndedOverall refuses a bound on the whole match (the range
// after the last place of a SEQUENCE) that has both a lower end above 0
// and an upper end. With one end the evaluator decides the whole match
// from the earliest and the latest last finding each first finding can
// reach; with both it would have to ask whether some reachable last
// finding falls inside a window, and that set of findings has gaps, so
// no such shortcut exists. A lower end of 0 bounds nothing.
func refuseTwoEndedOverall(overall *Range) error {
	if overall != nil && overall.Min > 0 && overall.HasMax {
		return errorAt(overall.At, overallTakesOneEnd)
	}
	return nil
}

// within is window up to the bracket closing, the function opened at
// first.
func (p *parser) within(first token, closing tokenKind) (Node, error) {
	args, end, err := p.args(nameWithin, closing)
	if err != nil {
		return nil, err
	}
	if err = refuseMarkers(args); err != nil {
		return nil, err
	}
	w := &Within{At: first.at.to(end)}
	hasWindow := false
	for _, a := range args {
		switch {
		case a.kind == argTerm && hasWindow:
			return nil, errorAt(a.at, withinRangeLast)
		case a.kind == argTerm:
			w.Terms = append(w.Terms, a.term)
		case hasWindow:
			return nil, errorAt(a.at, withinOneRange)
		default:
			if w.Window, err = readRange(a.from); err != nil {
				return nil, err
			}
			hasWindow = true
		}
	}
	if len(w.Terms) < 2 {
		return nil, fewTerms(w.At, nameWithin, 2)
	}
	if !hasWindow {
		return nil, errorAt(end, withinNeedsRange)
	}
	return w, nil
}

// count is term "," number [ "," distance ] ")", the function opened at
// first.
func (p *parser) count(first token) (Node, error) {
	args, end, err := p.args(nameCount, tokenRoundClose)
	if err != nil {
		return nil, err
	}
	if err = refuseMarkers(args); err != nil {
		return nil, err
	}
	c := &Count{At: first.at.to(end)}
	switch {
	case len(args) == 0:
		return nil, fewTerms(c.At, nameCount, 1)
	case args[0].kind != argTerm:
		return nil, errorAt(args[0].at, countTermFirst)
	case len(args) == 1:
		return nil, errorAt(end, countNeedsNumber)
	case args[1].kind != argMeasure:
		return nil, errorAt(args[1].at, countNeedsNumber)
	}
	c.Term = args[0].term
	number, ok := wholeNumber(args[1].from.text)
	if !ok || number == 0 {
		return nil, errorAt(args[1].at,
			"%s: COUNT needs a whole number of findings, 1 or more, as COUNT(a, 10)", args[1].from.text)
	}
	c.AtLeast = number
	if len(args) == 2 {
		return c, nil
	}
	if c.Window, err = countWindow(args[2]); err != nil {
		return nil, err
	}
	if len(args) > 3 {
		return nil, errorAt(args[3].at, countThreeArguments)
	}
	return c, nil
}

// countWindow is the window of a COUNT, its third argument: one
// distance, not a range.
func countWindow(a arg) (*Distance, error) {
	if a.kind != argMeasure {
		return nil, errorAt(a.at, countOneTerm)
	}
	if strings.Contains(a.from.text, rangeMark) {
		return nil, errorAt(a.at, "%s: the window of COUNT is one distance, as COUNT(a, 10, 5m)", a.from.text)
	}
	d, err := parseDistance(a.from.text, a.at)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

// of is term { "," term } ")" after the quantity first and its OF (.
func (p *parser) of(first token) (Node, error) {
	args, end, err := p.args(nameOf, tokenRoundClose)
	if err != nil {
		return nil, err
	}
	if err = refuseMarkers(args); err != nil {
		return nil, err
	}
	o := &Of{At: first.at.to(end)}
	for _, a := range args {
		if a.kind != argTerm {
			return nil, errorAt(a.at, ofTermsOnly)
		}
		o.Terms = append(o.Terms, a.term)
	}
	if len(o.Terms) == 0 {
		return nil, fewTerms(o.At, nameOf, 1)
	}
	switch first.kind {
	case tokenAll:
		o.Quantity = AllOf
	case tokenOne:
		o.Quantity = OneOf
	default:
		// A number past 64 bits is out of every K's range, as 0 is.
		o.K, _ = wholeNumber(first.text)
		if o.K == 0 || o.K > uint64(len(o.Terms)) {
			return nil, errorAt(first.at, "%s OF needs K from 1 to the number of its terms, %d", first.text, len(o.Terms))
		}
	}
	return o, nil
}

// deeper is the depth one level below depth, or the error at a place
// when that passes MaxNestingDepth.
func deeper(depth int, at Span) (int, error) {
	if depth >= MaxNestingDepth {
		return 0, errorAt(at, "the condition nests brackets and NOT deeper than %d levels", MaxNestingDepth)
	}
	return depth + 1, nil
}

// markerOutOfPlace is the error of a START or an END where it may not
// stand.
func markerOutOfPlace(t token) error {
	if t.kind == tokenStart {
		return errorAt(t.at, startPlace)
	}
	return errorAt(t.at, endPlace)
}

// refuseMarkers is the error of the first marker among the arguments of
// a function that takes none, nil when there is none.
func refuseMarkers(args []arg) error {
	for _, a := range args {
		if a.kind == argStart || a.kind == argEnd {
			return markerOutOfPlace(a.from)
		}
	}
	return nil
}

// nestedFunction is the error of a function, starting at t, as an
// argument of the function name.
func nestedFunction(t token, name string) error {
	return errorAt(t.at, "functions do not nest: a term of %s is a name or a bracketed OR of names", name)
}

// termNotAName is the error of NOT, AND or a group of them, starting at
// t, as an argument of the function name.
func termNotAName(t token, name string) error {
	return errorAt(t.at, "a term of %s is a name or a bracketed OR of names, as (a | b)", name)
}

// fewTerms is the error of a function with fewer than least terms.
func fewTerms(at Span, name string, least int) error {
	noun := "terms"
	if least == 1 {
		noun = "term"
	}
	return errorAt(at, "%s needs at least %d %s", name, least, noun)
}

// operandTerm is the term of one operand, the word t.
func operandTerm(t token) (*Term, error) {
	operand, err := readOperand(t)
	if err != nil {
		return nil, err
	}
	return &Term{Operands: []Operand{operand}, At: t.at}, nil
}

// readOperand reads the operand the word t writes: in lower case, as a
// selection lowers its words, and its group: or tag: prefix apart.
func readOperand(t token) (Operand, error) {
	o := Operand{Name: strings.ToLower(t.text), At: t.at}
	if name, ok := strings.CutPrefix(o.Name, groupPrefix); ok {
		o.Kind, o.Name = GroupName, name
	} else if name, ok := strings.CutPrefix(o.Name, tagPrefix); ok {
		o.Kind, o.Name = TagName, name
	}
	switch {
	case o.Kind == AnyName && o.Name == wordDefault:
		return Operand{}, errorAt(t.at, "%s is a selection word; a condition names signatures, groups and tags", t.text)
	case strings.HasPrefix(o.Name, "-"):
		return Operand{}, notAName(t, "; a condition leaves a signature out with AND NOT")
	case !isName(o.Name):
		return Operand{}, notAName(t, "")
	}
	return o, nil
}

// isName reports whether a lower-case word can name a signature, a group
// or a tag: one or more ASCII letters, digits and dashes.
func isName(word string) bool {
	return word != "" && !strings.ContainsFunc(word, func(c rune) bool {
		return (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-'
	})
}

// notAName is the error of the word t where a name must stand; hint is
// what follows the sentence.
func notAName(t token, hint string) error {
	return errorAt(t.at, "%s is not a signature, group or tag name%s", t.text, hint)
}

// readRange reads the range a word inside a function writes. A word with
// a - in it that is no distance is a name that starts with a digit: the
// error says how to write it.
func readRange(t token) (Range, error) {
	r, err := parseRange(t.text, t.at)
	var fault *Error
	if errors.As(err, &fault) && fault.unreadDistance && strings.Contains(t.text, "-") {
		return Range{}, notAName(t, "; inside a function a name that starts with a digit is written in brackets, as (404-error)")
	}
	return r, err
}

// isAllDigits reports whether a word is ASCII digits only.
func isAllDigits(word string) bool {
	return strings.Trim(word, "0123456789") == ""
}

// wholeNumber reads a word of ASCII digits; false for any other word and
// for a number past 64 bits.
func wholeNumber(word string) (uint64, bool) {
	// Go note: in base 10 ParseUint takes digits only, no sign, no
	// underscore and no empty text.
	n, err := strconv.ParseUint(word, 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}
