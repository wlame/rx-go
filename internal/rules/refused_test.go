package rules

import (
	"errors"
	"strings"
	"testing"
)

// The refusals that several rows share.
const (
	wantStartPlace  = "START marks the start of the file and stands only first in SEQUENCE, as [START, ..1h, a]"
	wantEndPlace    = "END marks the end of the file and stands only last in SEQUENCE, as [a, 100MB.., END]"
	wantMarkersOnly = "SEQUENCE needs a signature term besides START and END, as [START, ..1h, a]"
)

// refusedConditions are conditions the language refuses: the text, the
// sentence, and the bytes the error points at.
var refusedConditions = []struct {
	text, message string
	at            Span
}{
	{"", "the condition is empty: name a signature, a group or a tag", Span{0, 0}},
	{"   ", "the condition is empty: name a signature, a group or a tag", Span{0, 3}},
	{"a + b", "'+' is not part of a condition: write names, AND, OR, NOT (or & | !), brackets and commas", Span{2, 3}},
	{"a BY b", "BY is reserved for a later version", Span{2, 4}},
	{"[a, b] by x", "BY is reserved for a later version", Span{7, 9}},
	{"NOT", "expected a name, NOT, a bracket or a function, found the end of the condition", Span{3, 3}},
	{"a AND", "expected a name, NOT, a bracket or a function, found the end of the condition", Span{5, 5}},
	{"a b", "b: write AND or OR between two terms", Span{2, 3}},
	{"a [b, c]", "[: write AND or OR between two terms", Span{2, 3}},
	{"(a", "expected AND, OR or ), found the end of the condition", Span{2, 2}},
	{"a)", "expected AND, OR or the end of the condition, found )", Span{1, 2}},
	{"a, b", "expected AND, OR or the end of the condition, found ,", Span{1, 2}},
	{"OF (a)", "expected a name, NOT, a bracket or a function, found OF", Span{0, 2}},
	{"default", "default is a selection word; a condition names signatures, groups and tags", Span{0, 7}},
	{"all", "ALL is written ALL OF (a, b, ...)", Span{0, 3}},
	{"ALL (a, b)", "ALL is written ALL OF (a, b, ...)", Span{0, 3}},
	{"-a", "-a is not a signature, group or tag name; a condition leaves a signature out with AND NOT", Span{0, 2}},
	{"a_b", "a_b is not a signature, group or tag name", Span{0, 3}},
	{"group:", "group: is not a signature, group or tag name", Span{0, 6}},
	{"a.b", "a.b is not a signature, group or tag name", Span{0, 3}},
	{"..1h AND a", "..1h is a distance; it stands only inside SEQUENCE, WITHIN or COUNT", Span{0, 4}},
	// Functions with too few terms or ranges out of place.
	{"[a]", "SEQUENCE needs at least 2 terms", Span{0, 3}},
	{"[]", "SEQUENCE needs at least 2 terms", Span{0, 2}},
	{"SEQUENCE()", "SEQUENCE needs at least 2 terms", Span{0, 10}},
	{"[a, ..1h]", "SEQUENCE needs at least 2 terms", Span{0, 9}},
	{"{a, 5m}", "WITHIN needs at least 2 terms", Span{0, 7}},
	{"{a, b}", "WITHIN needs a range last, as WITHIN(a, b, 5m)", Span{5, 6}},
	{"{a, 5m, b}", "WITHIN takes its range last, as WITHIN(a, b, 5m)", Span{8, 9}},
	{"{a, b, 1m, 2m}", "WITHIN takes one range, after its terms", Span{11, 13}},
	{"[..5, a, b]", "SEQUENCE starts with a term, as SEQUENCE(a, ..5, b)", Span{1, 4}},
	{"[a, 5, 6, b]", "two ranges in a row: a range of SEQUENCE stands between two terms or after the last one", Span{7, 8}},
	{"[a, b, 10..50]", "the range after the last term of SEQUENCE bounds the whole match and takes one end, as ..1h or 10..; a range with both ends stands between two terms", Span{7, 13}},
	{"SEQUENCE(a, ..5, b, c, 1m..1h)", "the range after the last term of SEQUENCE bounds the whole match and takes one end, as ..1h or 10..; a range with both ends stands between two terms", Span{23, 29}},
	{"[START, a, END, 1h..2h]", "the range after the last term of SEQUENCE bounds the whole match and takes one end, as ..1h or 10..; a range with both ends stands between two terms", Span{16, 22}},
	// The markers stand only first (START) and last (END) in SEQUENCE.
	{"START", wantStartPlace, Span{0, 5}},
	{"a AND end", wantEndPlace, Span{6, 9}},
	{"NOT START", wantStartPlace, Span{4, 9}},
	{"[a, START]", wantStartPlace, Span{4, 9}},
	{"[a, ..5, START, b]", wantStartPlace, Span{9, 14}},
	{"[START, START, a]", wantStartPlace, Span{8, 13}},
	{"[END, a]", wantEndPlace, Span{1, 4}},
	{"[a, END, b]", wantEndPlace, Span{4, 7}},
	{"[a, END, ..1h, b]", wantEndPlace, Span{4, 7}},
	{"{START, a, 5}", wantStartPlace, Span{1, 6}},
	{"WITHIN(a, END, 5)", wantEndPlace, Span{10, 13}},
	{"COUNT(START, 3)", wantStartPlace, Span{6, 11}},
	{"2 OF (a, END)", wantEndPlace, Span{9, 12}},
	{"[(a | START), b]", wantStartPlace, Span{6, 11}},
	{"[(END), b]", wantEndPlace, Span{2, 5}},
	{"[START, END]", wantMarkersOnly, Span{0, 12}},
	{"[START, ..5]", wantMarkersOnly, Span{0, 12}},
	{"[START]", wantMarkersOnly, Span{0, 7}},
	{"SEQUENCE(END)", wantMarkersOnly, Span{0, 13}},
	{"[a, NOT b]", "a term of SEQUENCE is a name or a bracketed OR of names, as (a | b)", Span{4, 7}},
	{"[a, (b AND c)]", "a term of SEQUENCE is a name or a bracketed OR of names, as (a | b)", Span{7, 10}},
	{"[a, [b, c]]", "functions do not nest: a term of SEQUENCE is a name or a bracketed OR of names", Span{4, 5}},
	{"{a, COUNT(b, 2), 5m}", "functions do not nest: a term of WITHIN is a name or a bracketed OR of names", Span{4, 9}},
	{"[a, 2 OF (b, c)]", "functions do not nest: a term of SEQUENCE is a name or a bracketed OR of names", Span{4, 5}},
	{"SEQUENCE a, b", "expected ( after SEQUENCE, found a", Span{9, 10}},
	{"[a, b)", "expected , or ], found )", Span{5, 6}},
	{"{a, b, 5m]", "expected , or }, found ]", Span{9, 10}},
	// Distances and ranges.
	{"[a, 18K, b]", "18K: write 18KB for bytes", Span{4, 7}},
	{"[a, 18kb, b]", "18kb: write 18KB for bytes", Span{4, 8}},
	{"[a, 1M, b]", "1M: write 1MB for bytes; 1m, in lower case, is minutes", Span{4, 6}},
	{"[a, 2g, b]", "2g: write 2GB for bytes", Span{4, 6}},
	{"[a, 512b, b]", "512b: write 512B for bytes", Span{4, 8}},
	{"[a, 0.1ms, b]", "0.1ms is not a whole number of milliseconds: a finding's time is kept in milliseconds", Span{4, 9}},
	{"[a, 1h..50, b]", "1h..50: both ends of a range count one unit, and these count time and lines", Span{8, 10}},
	{"[a, 50..20, b]", "50..20: the lower end is above the upper end", Span{4, 10}},
	{"[a, 1m..1s, b]", "1m..1s: the lower end is above the upper end", Span{4, 10}},
	{"[a, .., b]", "..: a range needs an end, as 20.., ..50 or 20..50", Span{4, 6}},
	{"[a, 1..2..3, b]", "1..2..3: a range has one ..", Span{4, 11}},
	{"[a, 5x, b]", "5x is not a distance: write lines as 50, bytes as 18KB, or a time as 500ms, 20m or 1d", Span{4, 6}},
	{"[a, 4000d, b]", "\"4000d\" is longer than 3650d", Span{4, 9}},
	{"[a, 99999999999999999999, b]", "99999999999999999999 is too large", Span{4, 24}},
	{"[a, 404-error, b]", "404-error is not a signature, group or tag name; inside a function a name that starts with a digit is written in brackets, as (404-error)", Span{4, 13}},
	// COUNT.
	{"COUNT(a, 0)", "0: COUNT needs a whole number of findings, 1 or more, as COUNT(a, 10)", Span{9, 10}},
	{"COUNT(a, 1.5)", "1.5: COUNT needs a whole number of findings, 1 or more, as COUNT(a, 10)", Span{9, 12}},
	{"COUNT(a, 3KB)", "3KB: COUNT needs a whole number of findings, 1 or more, as COUNT(a, 10)", Span{9, 12}},
	{"COUNT(a)", "COUNT needs a number of findings after its term, as COUNT(a, 10)", Span{7, 8}},
	{"COUNT(a, b)", "COUNT needs a number of findings after its term, as COUNT(a, 10)", Span{9, 10}},
	{"COUNT(a, 3, ..5m)", "..5m: the window of COUNT is one distance, as COUNT(a, 10, 5m)", Span{12, 16}},
	{"COUNT(a, 3, 5m, 6)", "COUNT takes a term, a number and a window, as COUNT(a, 10, 5m)", Span{16, 17}},
	{"COUNT(5, a)", "COUNT takes a term first, as COUNT(a, 10)", Span{6, 7}},
	{"COUNT()", "COUNT needs at least 1 term", Span{0, 7}},
	// K OF.
	{"0 OF (a, b)", "0 OF needs K from 1 to the number of its terms, 2", Span{0, 1}},
	{"3 OF (a, b)", "3 OF needs K from 1 to the number of its terms, 2", Span{0, 1}},
	{"x OF (a)", "expected a whole number, ALL or ONE before OF, found x", Span{0, 1}},
	{"2 OF (a, 5m)", "K OF (…) takes terms only, as 2 OF (a, b, c)", Span{9, 11}},
	{"ONE OF ()", "K OF needs at least 1 term", Span{0, 9}},
	{"2 OF a, b", "expected ( after OF, found a", Span{5, 6}},
	// Characters outside the language, as the sentence writes them.
	{"a 'b'", `'\'' is not part of a condition: write names, AND, OR, NOT (or & | !), brackets and commas`, Span{2, 3}},
	{"é", `'é' is not part of a condition: write names, AND, OR, NOT (or & | !), brackets and commas`, Span{0, 2}},
	{"a\x01", `'\u{1}' is not part of a condition: write names, AND, OR, NOT (or & | !), brackets and commas`, Span{1, 2}},
	{"a\u0301", `'\u{301}' is not part of a condition: write names, AND, OR, NOT (or & | !), brackets and commas`, Span{1, 3}},
	{"a\u3164", `'\u{3164}' is not part of a condition: write names, AND, OR, NOT (or & | !), brackets and commas`, Span{1, 4}},
	{`a \ b`, `'\\' is not part of a condition: write names, AND, OR, NOT (or & | !), brackets and commas`, Span{2, 3}},
	// A number past 64 bits, and one that a byte unit takes past them.
	{"[a, 18014398509481984KB, b]", "18014398509481984KB is too large", Span{4, 23}},
	{"99999999999999999999 OF (a)", "99999999999999999999 OF needs K from 1 to the number of its terms, 1", Span{0, 20}},
	{"COUNT(a, 3, b)", "COUNT counts one term, as COUNT(a, 10, 5m)", Span{12, 13}},
	// A word with a dash that reads as two distances is a range still.
	{"[a, 5s..-0h, b]", "5s..-0h: the lower end is above the upper end", Span{4, 11}},
}

// wantRefusal fails the test unless err is an *Error with the sentence
// and the place.
func wantRefusal(t *testing.T, text string, err error, message string, at Span) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Errorf("%q: error %v, want %q", text, err, message)
		return
	}
	if e.Error() != message || e.At != at {
		t.Errorf("%q: %q at %v, want %q at %v", text, e.Error(), e.At, message, at)
	}
}

func TestParse_RefusesWithASentenceAndAPlace(t *testing.T) {
	for _, tc := range refusedConditions {
		_, err := Parse(tc.text)
		wantRefusal(t, tc.text, err, tc.message, tc.at)
	}
}

// The grammar takes a condition that is true for a file with no
// findings; the negation check refuses it, at the part that is.
func TestCompile_RefusesAConditionTrueOnAnEmptyFile(t *testing.T) {
	const message = "the condition is true for a file with no findings at all: put NOT beside a term that must be found, as in a AND NOT b"
	for text, at := range map[string]Span{
		"NOT a":                     {0, 5},
		"NOT [START, ..10, a]":      {0, 20},
		"a OR NOT [b, END]":         {5, 17},
		"a OR NOT b":                {5, 10},
		"NOT (a OR b)":              {0, 11},
		"NOT a AND NOT b":           {0, 15},
		"NOT [a, b]":                {0, 10},
		"a OR b OR NOT c AND NOT d": {10, 25},
		"!a":                        {0, 2},
	} {
		mustParse(t, text)
		_, err := Compile(text)
		wantRefusal(t, text, err, message, at)
	}
}

// A text at the limit parses; a longer one is refused before it is read,
// so the bad character at its end is never named.
func TestParse_HoldsTheTextToItsLimit(t *testing.T) {
	atLimit := "a" + strings.Repeat(" OR a", (MaxConditionBytes-1)/5)
	atLimit += strings.Repeat(" ", MaxConditionBytes-len(atLimit))
	if len(atLimit) != MaxConditionBytes {
		t.Fatalf("%d bytes", len(atLimit))
	}
	mustParse(t, atLimit)
	_, err := Parse(atLimit + "+")
	wantRefusal(t, "4097 bytes", err, "the condition is 4097 bytes; at most 4096 are taken", Span{4096, 4097})
}

func TestParse_HoldsAFunctionToItsTermLimit(t *testing.T) {
	terms := strings.Repeat("t, ", MaxFunctionTerms-1) + "t"
	mustParse(t, "["+terms+"]")
	// The markers are no terms.
	mustParse(t, "[START, "+terms+", END]")
	text := "[" + terms + ", last]"
	_, err := Parse(text)
	wantRefusal(t, text, err, "SEQUENCE has more than 64 terms", Span{len(text) - 5, len(text) - 1})
}

// Nesting past the limit is an error at the bracket or NOT that passes
// it, also for a text as deep as the size limit allows: the recursion
// stops at the limit, so no text exhausts the stack.
func TestParse_HoldsNestingToItsLimit(t *testing.T) {
	const message = "the condition nests brackets and NOT deeper than 64 levels"
	at := Span{MaxNestingDepth, MaxNestingDepth + 1}
	mustParse(t, strings.Repeat("(", MaxNestingDepth)+"a"+strings.Repeat(")", MaxNestingDepth))
	mustParse(t, strings.Repeat("!", MaxNestingDepth)+"a")
	for _, text := range []string{
		strings.Repeat("(", MaxNestingDepth+1) + "a" + strings.Repeat(")", MaxNestingDepth+1),
		strings.Repeat("!", MaxNestingDepth+1) + "a",
		strings.Repeat("(", MaxConditionBytes),
		strings.Repeat("!", MaxConditionBytes),
		// A function's bracket is one level.
		strings.Repeat("(", MaxNestingDepth) + "[a, b]",
	} {
		_, err := Parse(text)
		wantRefusal(t, text[:min(len(text), 80)], err, message, at)
	}
}

// The place of an error in a text of several lines: both numbers from 1,
// the column in characters, and a place past the end is the end.
func TestPosition_CountsLinesAndCharacters(t *testing.T) {
	text := "a AND\n∧b"
	for _, tc := range []struct{ at, line, column int }{
		{0, 1, 1}, {4, 1, 5}, {6, 2, 1},
		{7, 2, 1}, // inside the three bytes of ∧
		{9, 2, 2}, {len(text), 2, 3}, {len(text) + 5, 2, 3},
	} {
		line, column := (&Error{At: Span{Start: tc.at}}).Position(text)
		if line != tc.line || column != tc.column {
			t.Errorf("byte %d: line %d column %d, want %d and %d", tc.at, line, column, tc.line, tc.column)
		}
	}
}

func TestRender_PointsAtTheErrorUnderTheCondition(t *testing.T) {
	for _, tc := range []struct{ label, text, want string }{
		{"the end of the text", "a AND (b",
			"expected AND, OR or ), found the end of the condition\n  a AND (b\n          ^"},
		{"columns count characters", "a ∧ +",
			"'+' is not part of a condition: write names, AND, OR, NOT (or & | !), brackets and commas\n  a ∧ +\n      ^"},
		{"only the line of the error, a caret per character", "a AND\n[b, 18K, c]\nAND d",
			"18K: write 18KB for bytes\n  [b, 18K, c]\n      ^^^"},
		{"a tab is one column", "a\tb",
			"b: write AND or OR between two terms\n  a b\n    ^"},
		{"a place that ends on a later line", "[a,\n b]\tb OR NOT x",
			"b: write AND or OR between two terms\n   b] b OR NOT x\n      ^"},
		{"an error over two lines", "[a,\n5]",
			"SEQUENCE needs at least 2 terms\n  [a,\n  ^^^"},
	} {
		_, err := Parse(tc.text)
		var e *Error
		if !errors.As(err, &e) {
			t.Errorf("%s: %v", tc.label, err)
			continue
		}
		if got := e.Render(tc.text); got != tc.want {
			t.Errorf("%s:\n%s\nwant:\n%s", tc.label, got, tc.want)
		}
	}
}
