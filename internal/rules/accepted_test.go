package rules

import (
	"reflect"
	"slices"
	"testing"
)

// acceptedConditions are conditions the language takes, each with its
// canonical text.
var acceptedConditions = []struct{ text, canonical string }{
	// Operands.
	{"a", "a"},
	{"Out-Of-Memory", "out-of-memory"},
	{"group:secret", "group:secret"},
	{"GROUP:Secret", "group:secret"},
	{"tag:aws", "tag:aws"},
	{"404 AND x", "404 AND x"},
	// Every spelling of and.
	{"a AND b", "a AND b"},
	{"a and b", "a AND b"},
	{"a And b", "a AND b"},
	{"a & b", "a AND b"},
	{"a && b", "a AND b"},
	{"a ∧ b", "a AND b"},
	// Every spelling of or.
	{"a OR b", "a OR b"},
	{"a or b", "a OR b"},
	{"a | b", "a OR b"},
	{"a || b", "a OR b"},
	{"a ∨ b", "a OR b"},
	// Every spelling of not.
	{"a AND NOT b", "a AND NOT b"},
	{"a and not b", "a AND NOT b"},
	{"a & !b", "a AND NOT b"},
	{"a ∧ ¬b", "a AND NOT b"},
	{"NOT NOT a", "NOT NOT a"},
	// Precedence: not, then and, then or; left to right.
	{"a | b & c", "a OR b AND c"},
	{"(a | b) & c", "(a OR b) AND c"},
	{"!a & b", "NOT a AND b"},
	{"!(a & b) | c", "NOT (a AND b) OR c"},
	{"!(a | b)", "NOT (a OR b)"},
	// Nested groups; the fewest brackets that keep the meaning.
	{"((a))", "a"},
	{"a & (b & c)", "a AND b AND c"},
	{"a | (b | c) | d", "a OR b OR c OR d"},
	{"a & (b | (c & !d))", "a AND (b OR c AND NOT d)"},
	{"(a & b) | (c & d)", "a AND b OR c AND d"},
	// White space is free.
	{"  a\tAND\nb  ", "a AND b"},
	{"a&b|!c", "a AND b OR NOT c"},
	// SEQUENCE, by name and with square brackets.
	{"SEQUENCE(a, b)", "SEQUENCE(a, b)"},
	{"[a, b]", "SEQUENCE(a, b)"},
	{"sequence(a, 5, b)", "SEQUENCE(a, ..5, b)"},
	{"[a,..1h,b]", "SEQUENCE(a, ..1h, b)"},
	{"[a, 20.., b, ..4m, c, 1h]", "SEQUENCE(a, 20.., b, ..4m, c, ..1h)"},
	{"[a, 0, b]", "SEQUENCE(a, ..0, b)"},
	{"[a, b, a, ..1h]", "SEQUENCE(a, b, a, ..1h)"},
	{"[a, 20..50, b]", "SEQUENCE(a, 20..50, b)"},
	// The markers of the start and the end of the file, first and last.
	{"[START, 1h.., a]", "SEQUENCE(START, 1h.., a)"},
	{"sequence(start, ..50, a)", "SEQUENCE(START, ..50, a)"},
	{"[a, 100MB.., END]", "SEQUENCE(a, 100MB.., END)"},
	{"[Start, ..10m, a, ..5, b]", "SEQUENCE(START, ..10m, a, ..5, b)"},
	{"[START, a]", "SEQUENCE(START, a)"},
	{"[a, end]", "SEQUENCE(a, END)"},
	{"[START, a, END]", "SEQUENCE(START, a, END)"},
	{"[START, ..1h, a, ..1h, END]", "SEQUENCE(START, ..1h, a, ..1h, END)"},
	{"[START, a, b, ..1h]", "SEQUENCE(START, a, b, ..1h)"},
	{"[a, END, 10..]", "SEQUENCE(a, END, 10..)"},
	{"[START, 5, (a | b), 20.., END]", "SEQUENCE(START, ..5, (a OR b), 20.., END)"},
	{"x AND NOT [START, ..10, a]", "x AND NOT SEQUENCE(START, ..10, a)"},
	// WITHIN, by name and with curly brackets.
	{"WITHIN(a, b, 100)", "WITHIN(a, b, ..100)"},
	{"{a, b, c, 5s}", "WITHIN(a, b, c, ..5s)"},
	{"within(a, b, 10..20)", "WITHIN(a, b, 10..20)"},
	// COUNT.
	{"COUNT(a, 3)", "COUNT(a, 3)"},
	{"count(a, 10, 500ms)", "COUNT(a, 10, 500ms)"},
	{"COUNT(a, 5, 18KB)", "COUNT(a, 5, 18KB)"},
	{"COUNT(a, 5, 40)", "COUNT(a, 5, 40)"},
	// K OF, ALL OF, ONE OF.
	{"2 OF (a, b, c)", "2 OF (a, b, c)"},
	{"all of (a, b)", "ALL OF (a, b)"},
	{"One Of (a)", "ONE OF (a)"},
	{"3 of (a, b, c)", "3 OF (a, b, c)"},
	// Terms that are a bracketed or.
	{"[(a | b), c]", "SEQUENCE((a OR b), c)"},
	{"{(a or b or c), d, 1d}", "WITHIN((a OR b OR c), d, ..1d)"},
	{"[(a), b]", "SEQUENCE(a, b)"},
	{"[(404-error), b]", "SEQUENCE((404-error), b)"},
	{"COUNT((a | tag:x), 2)", "COUNT((a OR tag:x), 2)"},
	{"ONE OF ((a | b), c)", "ONE OF ((a OR b), c)"},
	// Every unit: lines, bytes, time.
	{"{a, b, 1024B}", "WITHIN(a, b, ..1KB)"},
	{"{a, b, 1536B}", "WITHIN(a, b, ..1536B)"},
	{"{a, b, 2048KB}", "WITHIN(a, b, ..2MB)"},
	{"{a, b, 3MB}", "WITHIN(a, b, ..3MB)"},
	{"{a, b, 1GB}", "WITHIN(a, b, ..1GB)"},
	{"{a, b, 0B}", "WITHIN(a, b, ..0B)"},
	{"{a, b, 512B}", "WITHIN(a, b, ..512B)"},
	{"{a, b, 500ms}", "WITHIN(a, b, ..500ms)"},
	{"{a, b, 60s}", "WITHIN(a, b, ..1m)"},
	{"{a, b, 90s}", "WITHIN(a, b, ..90s)"},
	{"{a, b, 1h30m}", "WITHIN(a, b, ..90m)"},
	{"{a, b, 1.5s}", "WITHIN(a, b, ..1500ms)"},
	{"{a, b, 24h}", "WITHIN(a, b, ..1d)"},
	{"{a, b, 0ms}", "WITHIN(a, b, ..0s)"},
	{"{a, b, 20m}", "WITHIN(a, b, ..20m)"},
	{"{a, b, 1KB..1MB}", "WITHIN(a, b, 1KB..1MB)"},
	{"{a, b, 1s..1m}", "WITHIN(a, b, 1s..1m)"},
	// A name and two functions joined by OR, all in short forms.
	{"aws-access-key | {slack-token, pii, 100} | [out-of-memory, ..1h, disk-full]", "aws-access-key OR WITHIN(slack-token, pii, ..100) OR SEQUENCE(out-of-memory, ..1h, disk-full)"},
}

// mustParse is the tree of a text that must parse.
func mustParse(t *testing.T, text string) *Condition {
	t.Helper()
	c, err := Parse(text)
	if err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return c
}

// withoutPositions clears every Span of a condition in place and returns
// it: two conditions with the same meaning and the same written order of
// terms are then equal under reflect.DeepEqual.
func withoutPositions(c *Condition) *Condition {
	clearSpans(reflect.ValueOf(c))
	return c
}

// clearSpans sets every Span below a value to its zero.
func clearSpans(v reflect.Value) {
	if v.Type() == reflect.TypeFor[Span]() {
		v.SetZero()
		return
	}
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			clearSpans(v.Elem())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			clearSpans(v.Field(i))
		}
	case reflect.Slice:
		for i := range v.Len() {
			clearSpans(v.Index(i))
		}
	}
}

func TestCanonical_OfEveryAcceptedCondition(t *testing.T) {
	for _, tc := range acceptedConditions {
		if got := mustParse(t, tc.text).Canonical(); got != tc.canonical {
			t.Errorf("%q prints %q, want %q", tc.text, got, tc.canonical)
		}
	}
}

// The canonical text reads as the same tree and prints as itself.
func TestCanonical_ReadsAsTheSameTree(t *testing.T) {
	for _, tc := range acceptedConditions {
		want := withoutPositions(mustParse(t, tc.text))
		got := withoutPositions(mustParse(t, tc.canonical))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q and %q are two trees", tc.canonical, tc.text)
		}
		if again := got.Canonical(); again != tc.canonical {
			t.Errorf("%q prints as %q", tc.canonical, again)
		}
	}
}

// Words, symbols and the short brackets are spellings of one condition.
func TestParse_EverySpellingGivesOneTree(t *testing.T) {
	const canonical = "aws-access-key OR slack-token AND pii OR WITHIN(out-of-memory, disk-full, ..1h) OR SEQUENCE(a, ..5, b)"
	want := withoutPositions(mustParse(t, canonical))
	for _, text := range []string{
		"aws-access-key OR (slack-token AND pii) OR WITHIN(out-of-memory, disk-full, 1h) OR SEQUENCE(a, ..5, b)",
		"aws-access-key | (slack-token & pii) | {out-of-memory, disk-full, 1h} | [a, 5, b]",
		"aws-access-key || (slack-token && pii) || {out-of-memory, disk-full, ..1h} || [a, ..5, b]",
		"aws-access-key ∨ (slack-token ∧ pii) ∨ within(out-of-memory, disk-full, 1h) ∨ sequence(a, 5, b)",
		"Aws-Access-Key or (Slack-Token and PII) or {Out-Of-Memory, Disk-Full, 60m} or [A, 5, B]",
	} {
		got := mustParse(t, text)
		if got.Canonical() != canonical {
			t.Errorf("%q prints %q", text, got.Canonical())
		}
		if !reflect.DeepEqual(withoutPositions(got), want) {
			t.Errorf("%q gives another tree", text)
		}
	}
}

// Terms are numbered from 1 in written order, across functions and the
// boolean level; the operands of a bracketed OR share one number, and a
// name that stands twice has two.
func TestTerms_AreNumberedInWrittenOrder(t *testing.T) {
	type numbered struct {
		number int
		words  []string
	}
	for _, tc := range []struct {
		text string
		want []numbered
	}{
		{"[a, (b | c)] AND d OR COUNT(e, 2) OR 2 OF (f, group:g)", []numbered{
			{1, []string{"a"}}, {2, []string{"b", "c"}}, {3, []string{"d"}},
			{4, []string{"e"}}, {5, []string{"f"}}, {6, []string{"group:g"}},
		}},
		{"[a, b, a]", []numbered{{1, []string{"a"}}, {2, []string{"b"}}, {3, []string{"a"}}}},
		// A marker has no number.
		{"[START, a, END] AND NOT {b, c, 5}", []numbered{{1, []string{"a"}}, {2, []string{"b"}}, {3, []string{"c"}}}},
	} {
		var got []numbered
		for _, term := range mustParse(t, tc.text).Terms() {
			n := numbered{number: term.Number}
			for _, o := range term.Operands {
				n.words = append(n.words, o.Word())
			}
			got = append(got, n)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%q: terms %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestOperands_KeepTheirKindAndPlace(t *testing.T) {
	const text = "Group:Secret AND tag:aws AND x"
	type seen struct {
		kind          OperandKind
		name, written string
	}
	var got []seen
	for _, term := range mustParse(t, text).Terms() {
		o := term.Operands[0]
		got = append(got, seen{o.Kind, o.Name, text[o.At.Start:o.At.End]})
	}
	want := []seen{{GroupName, "secret", "Group:Secret"}, {TagName, "aws", "tag:aws"}, {AnyName, "x", "x"}}
	if !slices.Equal(got, want) {
		t.Errorf("operands %v, want %v", got, want)
	}
}

// A sequence's steps stand between its places, the markers among them.
func TestSequence_PlacesAndSteps(t *testing.T) {
	const text = "[START, 1h.., a, (b | c), ..50, END, 10..]"
	s := mustParse(t, text).Root.(*Sequence)
	var places []PlaceKind
	for _, p := range s.Places() {
		places = append(places, p.Kind)
		if (p.Kind == PlaceTerm) != (p.Term != nil) {
			t.Errorf("place %+v", p)
		}
	}
	if want := []PlaceKind{PlaceStart, PlaceTerm, PlaceTerm, PlaceEnd}; !slices.Equal(places, want) {
		t.Errorf("places %v, want %v", places, want)
	}
	if got := text[s.Start.Start:s.Start.End] + " " + text[s.End.Start:s.End.End]; got != "START END" {
		t.Errorf("the markers stand at %q", got)
	}
	if len(s.Steps) != 3 || s.Steps[1] != nil {
		t.Fatalf("steps %v, want a range, none and a range", s.Steps)
	}
	for _, tc := range []struct {
		got  *Range
		want Range
	}{
		{s.Steps[0], Range{Kind: Time, Min: 3_600_000, HasMin: true, At: Span{8, 12}}},
		{s.Steps[2], Range{Kind: Lines, Max: 50, HasMax: true, At: Span{26, 30}}},
		{s.Overall, Range{Kind: Lines, Min: 10, HasMin: true, At: Span{37, 41}}},
	} {
		if *tc.got != tc.want {
			t.Errorf("range %+v, want %+v", *tc.got, tc.want)
		}
	}
}

func TestOf_LeastNumberOfTerms(t *testing.T) {
	for text, want := range map[string]int{"2 OF (a, b, c)": 2, "ALL OF (a, b, c)": 3, "ONE OF (a, b, c)": 1} {
		if got := mustParse(t, text).Root.(*Of).Least(); got != want {
			t.Errorf("%q needs %d terms, want %d", text, got, want)
		}
	}
}

func TestNeedsTimes_OnlyForATimeRangeOrWindow(t *testing.T) {
	for text, want := range map[string]bool{
		"a":                       false,
		"a AND NOT b":             false,
		"[a, ..1h, b]":            true,
		"[a, b, ..1d]":            true,
		"[a, 5, b]":               false,
		"{a, b, 100}":             false,
		"{a, b, 18KB}":            false,
		"{a, b, 5s}":              true,
		"COUNT(a, 3)":             false,
		"COUNT(a, 3, 5m)":         true,
		"COUNT(a, 3, 5KB)":        false,
		"a AND NOT [b, c, 1d]":    true,
		"2 OF (a, b)":             false,
		"[START, ..50, a]":        false,
		"[a, 100MB.., END]":       false,
		"[START, 1h.., a]":        true,
		"[a, END, ..1d]":          true,
		"{a, b, 5s} OR {a, b, 5}": true,
	} {
		if got := mustParse(t, text).NeedsTimes(); got != want {
			t.Errorf("%q: needs times %v, want %v", text, got, want)
		}
	}
}

// The file's own times are asked for only where a marker meets a time.
func TestFileTimes_OnlyWhereAMarkerMeetsATime(t *testing.T) {
	for text, want := range map[string]FileTimes{
		"a":                 {},
		"[a, ..1h, b]":      {},
		"[START, ..50, a]":  {},
		"[a, 100MB.., END]": {},
		"[START, 1h.., a]":  {First: true},
		"[a, 1h.., END]":    {Last: true},
		// START's time takes part in leveling whenever its sequence
		// compares times; END's only enters a distance that touches it.
		"[START, ..50, a, ..1h, b]":                     {First: true},
		"[a, ..1h, b, ..50, END]":                       {},
		"[START, a, ..1h]":                              {First: true},
		"[a, END, ..1h]":                                {Last: true},
		"[START, a, END, ..1d]":                         {First: true, Last: true},
		"x AND NOT [START, ..1h, a] AND [b, ..2h, END]": {First: true, Last: true},
	} {
		if got := mustParse(t, text).FileTimes(); got != want {
			t.Errorf("%q: file times %+v, want %+v", text, got, want)
		}
	}
}

// A condition that is false for a file with no findings passes the
// negation check.
func TestCompile_TakesAConditionFalseOnAnEmptyFile(t *testing.T) {
	for _, text := range []string{
		"a AND NOT b",
		"NOT NOT a",
		"a AND (NOT b OR c)",
		"NOT {a, b, 1h} AND c",
		"[a, b] AND NOT COUNT(c, 3)",
	} {
		if _, err := Compile(text); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
}

func TestQuotingHint_NamesALoneDistanceOrRange(t *testing.T) {
	for value, want := range map[string]string{
		"1h":        "1h is a distance: was the condition quoted?",
		"50":        "50 is a distance: was the condition quoted?",
		" 18KB ":    "18KB is a distance: was the condition quoted?",
		"20..50":    "20..50 is a range: was the condition quoted?",
		"..1h":      "..1h is a range: was the condition quoted?",
		"":          "",
		"a":         "",
		"18K":       "",
		"404-error": "",
		"a AND b":   "",
	} {
		if got := QuotingHint(value); got != want {
			t.Errorf("QuotingHint(%q) = %q, want %q", value, got, want)
		}
	}
}
