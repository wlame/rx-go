package rules

import (
	"errors"
	"math"
	"testing"
)

const (
	second = int64(1000)
	minute = 60 * second
	hour   = 60 * minute
	// nine is 2026-03-02 09:00:00 UTC.
	nine = int64(1_772_442_000_000)
)

// Each case is one sentence of the language's documentation: what matches
// and which findings the first match binds.
func TestEvaluate_MatchesAndBindsTheFirstMatch(t *testing.T) {
	for _, tc := range []struct {
		name string
		file bySignature
		// want are the bound terms by condition; no term: no match.
		want map[string][]bind
	}{
		{
			name: "AND NOT holds when the negated signature is absent, and a bare operand binds its first finding",
			file: bySignature{"a": found(at(9), at(5)), "c": found(at(20))},
			want: map[string][]bind{
				"a AND NOT b": {{1, "a", 5}},
				"a AND NOT c": nil,
			},
		},
		{
			name: "a match holds every true part that no NOT is above, by term number",
			file: bySignature{"a": found(at(3)), "c": found(at(7))},
			want: map[string][]bind{
				"(a OR b OR c) AND NOT d": {{1, "a", 3}, {3, "c", 7}},
				"c AND a":                 {{1, "c", 7}, {2, "a", 3}},
				"NOT NOT a":               nil,
			},
		},
		{
			name: "a distance runs from the end of a block to the start of the next finding",
			file: bySignature{"a": found(block(10, 39)), "b": found(at(42))},
			want: map[string][]bind{
				"[a, ..3, b]":   {{1, "a", 10}, {2, "b", 42}},
				"[a, ..2, b]":   nil,
				"[a, 4.., b]":   nil,
				"[a, ..20B, b]": {{1, "a", 10}, {2, "b", 42}},
				"[a, ..19B, b]": nil,
				"{b, a, 3..3}":  {{1, "b", 42}, {2, "a", 10}},
				"{b, a, 2}":     nil,
			},
		},
		{
			name: "findings that overlap are at distance 0",
			file: bySignature{"a": found(block(1, 50)), "b": found(at(30))},
			want: map[string][]bind{
				"[a, 0, b]":   {{1, "a", 1}, {2, "b", 30}},
				"{a, b, 0B}":  {{1, "a", 1}, {2, "b", 30}},
				"[a, 1.., b]": nil,
			},
		},
		{
			name: "the next line is 1 line and 0 bytes away",
			file: bySignature{"a": found(at(4)), "b": found(at(5))},
			want: map[string][]bind{
				"[a, 1..1, b]":   {{1, "a", 4}, {2, "b", 5}},
				"[a, 0, b]":      nil,
				"[a, 0B..0B, b]": {{1, "a", 4}, {2, "b", 5}},
			},
		},
		{
			name: "a sequence is decided exactly: only the second b is near c",
			file: bySignature{"a": found(at(1)), "b": found(at(5), at(9)), "c": found(at(14))},
			want: map[string][]bind{
				"[a, ..10, b, ..5, c]": {{1, "a", 1}, {2, "b", 9}, {3, "c", 14}},
				"[a, b, c]":            {{1, "a", 1}, {2, "b", 5}, {3, "c", 14}},
				"[a, c, b]":            nil,
			},
		},
		{
			name: "the bound on the whole match runs from the first finding to the last",
			file: bySignature{"a": found(at(1), at(40)), "b": found(at(45), at(70)), "c": found(at(48))},
			want: map[string][]bind{
				"[a, b, c, ..10]": {{1, "a", 40}, {2, "b", 45}, {3, "c", 48}},
				"[a, b, c, 40..]": {{1, "a", 1}, {2, "b", 45}, {3, "c", 48}},
				"[a, b, c, 48..]": nil,
			},
		},
		{
			name: "one finding is never two places of a function",
			file: bySignature{"a": found(at(4)), "b": found(at(4), at(6))},
			want: map[string][]bind{
				"[a, a]":      nil,
				"{a, a, 10}":  nil,
				"[b, b]":      {{1, "b", 4}, {2, "b", 6}},
				"2 OF (a, a)": {{1, "a", 4}, {2, "a", 4}},
			},
		},
		{
			name: "findings on one line stand in catalogue order, which WITHIN does not ask for",
			file: bySignature{"a": found(at(4)), "b": found(at(4))},
			want: map[string][]bind{
				"[a, b]":    {{1, "a", 4}, {2, "b", 4}},
				"[b, a]":    nil,
				"{b, a, 0}": {{1, "b", 4}, {2, "a", 4}},
			},
		},
		{
			name: "WITHIN holds in either order and takes the window that ends first, then the earliest findings",
			file: bySignature{"a": found(at(1), at(50)), "b": found(at(60)), "c": found(at(200))},
			want: map[string][]bind{
				"{a, b, 100}": {{1, "a", 1}, {2, "b", 60}},
				"{b, a, 20}":  {{1, "b", 60}, {2, "a", 50}},
				"{a, c, 100}": nil,
			},
		},
		{
			name: "a window with a lower end is at least that wide",
			file: bySignature{"a": found(at(10), at(30)), "b": found(at(12))},
			want: map[string][]bind{
				"{a, b, 15..25}": {{1, "a", 30}, {2, "b", 12}},
				"{a, b, 3..17}":  nil,
			},
		},
		{
			name: "COUNT with a window binds the first finding of the first window",
			file: bySignature{"a": found(at(1), at(20), at(24), at(27))},
			want: map[string][]bind{
				"COUNT(a, 3, 10)": {{1, "a", 20}},
				"COUNT(a, 3, 6)":  nil,
				"COUNT(a, 1, 0)":  {{1, "a", 1}},
				"COUNT(a, 4)":     {{1, "a", 1}},
				"COUNT(a, 5)":     nil,
			},
		},
		{
			name: "COUNT without a window counts the findings past the cap",
			file: bySignature{"a": capped(9000, at(1), at(2)), "b": found(at(3))},
			want: map[string][]bind{
				"COUNT(a, 9000)":       {{1, "a", 1}},
				"COUNT(a, 9001)":       nil,
				"COUNT((a | b), 9001)": {{1, "a", 1}},
			},
		},
		{
			name: "K OF binds the first K terms that have a finding",
			file: bySignature{"b": found(at(8)), "c": found(at(2)), "d": found(at(1))},
			want: map[string][]bind{
				"2 OF (a, b, c, d)":   {{2, "b", 8}, {3, "c", 2}},
				"ONE OF (a, d)":       {{2, "d", 1}},
				"ALL OF (a, b)":       nil,
				"ALL OF (d, b) AND c": {{1, "d", 1}, {2, "b", 8}, {3, "c", 2}},
			},
		},
		{
			name: "START is 0 lines and 0 bytes from line 1, so ..49 is the first 50 lines",
			file: bySignature{"a": found(at(1)), "b": found(at(50)), "c": found(at(51))},
			want: map[string][]bind{
				"[START, 0, a]":          {{1, "a", 1}},
				"[START, 0B, a]":         {{1, "a", 1}},
				"[START, 1.., a]":        nil,
				"[START, ..49, b]":       {{1, "b", 50}},
				"[START, ..49, c]":       nil,
				"[START, 50..50, c]":     {{1, "c", 51}},
				"[START, 500B..500B, c]": {{1, "c", 51}},
			},
		},
		{
			name: "END counts from a finding's last line and its last byte",
			file: bySignature{"a": found(at(textLines)), "b": found(block(10, textLines-2)), "c": found(at(textLines - 1))},
			want: map[string][]bind{
				"[a, 0, END]":           {{1, "a", textLines}},
				"[a, 0B, END]":          {{1, "a", textLines}},
				"[b, 2..2, END]":        {{1, "b", 10}},
				"[c, 10B..10B, END]":    {{1, "c", textLines - 1}},
				"[c, a, END, ..0]":      nil,
				"[c, a, END, 1..]":      {{1, "c", textLines - 1}, {2, "a", textLines}},
				"[START, a, END, ..22]": nil,
				"[START, a, END, 23..]": {{1, "a", textLines}},
			},
		},
		{
			name: "a marker binds nothing and takes no term number",
			file: bySignature{"a": found(at(3)), "b": found(at(5)), "d": found(at(1))},
			want: map[string][]bind{
				"d AND [START, a, ..5, b, END]": {{1, "d", 1}, {2, "a", 3}, {3, "b", 5}},
			},
		},
		{
			name: "a file without findings matches no marked sequence",
			file: nil,
			want: map[string][]bind{"[START, a]": nil, "[a, END]": nil, "[START, ..1h, a]": nil},
		},
		{
			name: "a time that goes backwards counts as no time passing",
			file: bySignature{"a": found(timed(1, nine)), "b": found(timed(5, nine-minute))},
			want: map[string][]bind{
				"[a, 0s, b]":     {{1, "a", 1}, {2, "b", 5}},
				"[a, 1ms.., b]":  nil,
				"{b, a, 0s..0s}": {{1, "b", 5}, {2, "a", 1}},
			},
		},
		{
			name: "a finding's time is the largest of the function's findings up to it",
			file: bySignature{"a": found(timed(1, nine-hour), timed(3, nine+2*hour)), "b": found(timed(5, nine+hour/2))},
			want: map[string][]bind{"[a, ..1h, b]": {{1, "a", 3}, {2, "b", 5}}},
		},
		{
			name: "only the function's own terms level its times",
			file: bySignature{"a": found(timed(1, nine-hour)), "b": found(timed(5, nine-hour/2)), "d": found(timed(3, nine+2*hour))},
			want: map[string][]bind{
				"[a, ..1h, b] OR COUNT(d, 5)": {{1, "a", 1}, {2, "b", 5}},
				"[a, ..1h, (b | d)]":          nil,
			},
		},
		{
			name: "a finding without a time is no end of a time distance, and may be any other place",
			file: bySignature{"a": found(at(1), timed(2, nine)), "b": found(at(3), timed(4, nine+minute)), "c": found(at(9))},
			want: map[string][]bind{
				"[a, ..1h, b] AND c": {{1, "a", 2}, {2, "b", 4}, {3, "c", 9}},
				"[a, b, ..1h]":       {{1, "a", 2}, {2, "b", 4}},
				"[a, b, ..1h, b]":    nil,
				"[a, ..9, b, c]":     {{1, "a", 1}, {2, "b", 3}, {3, "c", 9}},
				"COUNT(b, 2, 1h)":    nil,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for text, want := range tc.want {
				if text == "NOT NOT a" {
					// True, and nothing under a NOT is bound.
					got := answerOf(t, text, fileOf(tc.file))
					if !got.Matched || len(got.Terms) != 0 {
						t.Errorf("%q: %+v", text, got)
					}
					continue
				}
				checkBound(t, text, answerOf(t, text, fileOf(tc.file)), want...)
			}
		})
	}
}

// A bound term names the first operand of a bracketed OR that names the
// signature found, as a selection writes it, and says which finding of the
// caller's list it is.
func TestEvaluate_NamesTheOperandAndTheFinding(t *testing.T) {
	file := fileOf(bySignature{"b": found(at(9)), "c": found(at(2), timed(4, 7*second))})
	got := answerOf(t, "[(a | group:g), (c | g)]", file)
	if len(got.Terms) != 2 {
		t.Fatalf("%+v", got)
	}
	first, next := got.Terms[0], got.Terms[1]
	if first.Operand != "group:g" || first.Signature != "c" || first.Index != 0 {
		t.Errorf("the first term is %+v", first)
	}
	if next.Operand != "c" || next.Signature != "c" || next.Index != 1 || *next.Finding.TimeMS != 7*second {
		t.Errorf("the second term is %+v", next)
	}
}

func TestEvaluate_TimesOfStartAndEnd(t *testing.T) {
	ms := func(v int64) *int64 { return &v }
	for _, tc := range []struct {
		text        string
		first, last *int64
		file        bySignature
		want        bool
	}{
		{"[START, 1h.., a]", ms(100 * second), nil, bySignature{"a": found(timed(5, 3700*second))}, true},
		{"[START, 1h1s.., a]", ms(100 * second), nil, bySignature{"a": found(timed(5, 3700*second))}, false},
		{"[a, 6s..6s, END]", nil, ms(10 * second), bySignature{"a": found(timed(5, 4*second))}, true},
		{"[a, 7s.., END]", nil, ms(10 * second), bySignature{"a": found(timed(5, 4*second))}, false},
		// The clock is below the first line's: START lifts both times to
		// its own, so no time passes between them.
		{"[a, 30s..30s, b]", ms(100 * second), nil, bySignature{"a": found(timed(3, 50*second)), "b": found(timed(6, 80*second))}, true},
		{"[START, a, 0s..0s, b]", ms(100 * second), nil, bySignature{"a": found(timed(3, 50*second)), "b": found(timed(6, 80*second))}, true},
		{"[START, a, 1ms.., b]", ms(100 * second), nil, bySignature{"a": found(timed(3, 50*second)), "b": found(timed(6, 80*second))}, false},
		// END's time is the last line's as written, below a's: 0 from it.
		{"[a, 0s..0s, END]", nil, ms(5 * second), bySignature{"a": found(timed(3, 8*second))}, true},
		{"[START, a, END, 4s..]", ms(second), ms(5 * second), bySignature{"a": found(timed(3, 8*second))}, true},
		{"[START, a, END, ..4s]", ms(second), ms(5 * second), bySignature{"a": found(timed(3, 8*second))}, true},
	} {
		file := fileOf(tc.file)
		file.Ends.FirstTimeMS, file.Ends.LastTimeMS = tc.first, tc.last
		if got := answerOf(t, tc.text, file); got.Matched != tc.want {
			t.Errorf("%q: matched %v, want %v", tc.text, got.Matched, tc.want)
		}
	}
}

// The last line of a text may lack its line break: the text then ends one
// byte earlier, and so does a finding on that line.
func TestEvaluate_EndOfATextWithoutAFinalLineBreak(t *testing.T) {
	last := at(textLines)
	last.EndOffset--
	file := fileOf(bySignature{"a": found(last)})
	file.Ends.Bytes--
	for _, text := range []string{"[a, 0, END]", "[a, 0B, END]"} {
		if !answerOf(t, text, file).Matched {
			t.Errorf("%q does not hold", text)
		}
	}
}

// A file that cannot give the times a condition compares is an error,
// whatever else the condition holds, and always the same one.
func TestEvaluate_FileErrors(t *testing.T) {
	whole := fileOf(bySignature{"a": found(timed(1, 0)), "b": found(timed(2, 0))})
	noFirst, noLast, noEnds, noTimes := whole, whole, whole, whole
	noFirst.Ends.FirstTimeMS = nil
	noLast.Ends.LastTimeMS = nil
	noEnds.Ends.FirstTimeMS, noEnds.Ends.LastTimeMS = nil, nil
	noTimes.Ends, noTimes.HasTimestamps = noEnds.Ends, false
	for _, tc := range []struct {
		text string
		file FileFindings
		want error
	}{
		{"a OR {b, c, 1h}", noTimes, ErrNoTimestamps},
		{"[a, ..1h, b]", noTimes, ErrNoTimestamps},
		{"a AND NOT COUNT(a, 2, 5m)", noTimes, ErrNoTimestamps},
		{"[START, ..1h, a, END]", noTimes, ErrNoTimestamps},
		{"a OR {b, c, 10}", noTimes, nil},
		{"[START, a, ..50B, END]", noTimes, nil},
		{"a OR [START, ..1h, b]", noFirst, ErrNoFirstTime},
		{"[START, a, ..1h, b]", noFirst, ErrNoFirstTime},
		{"[START, a, END, ..1h]", noEnds, ErrNoFirstTime},
		{"[a, ..1h, END] OR [START, ..1h, a]", noEnds, ErrNoFirstTime},
		{"[a, ..1h, END]", noFirst, nil},
		{"a OR [b, ..1h, END]", noLast, ErrNoLastTime},
		{"[a, END, ..1h]", noLast, ErrNoLastTime},
		{"[a, ..50, END]", noEnds, nil},
		{"[START, 3KB.., a, ..1h, b, ..5, END]", noLast, nil},
	} {
		got, err := compileInvented(t, tc.text).Evaluate(tc.file)
		if !errors.Is(err, tc.want) {
			t.Errorf("%q: error %v, want %v", tc.text, err, tc.want)
		}
		if err != nil && (got.Matched || got.Terms != nil) {
			t.Errorf("%q: an answer beside the error: %+v", tc.text, got)
		}
	}
}

// Complete says whether the findings past a cap could change the answer.
func TestEvaluate_Complete(t *testing.T) {
	many := int64(9000)
	for _, tc := range []struct {
		name, text        string
		file              bySignature
		matched, complete bool
	}{
		{"a no over a capped signature", "[a, b]", bySignature{"a": found(at(500)), "b": capped(many, at(1), at(2))}, false, false},
		{"a yes among the kept findings", "[a, b]", bySignature{"a": found(at(1)), "b": capped(many, at(2), at(3))}, true, true},
		{"a no whose own signatures were kept whole", "[a, b] OR c", bySignature{"a": found(at(5)), "b": found(at(1)), "d": capped(many, at(1))}, false, true},
		{"existence is known under a cap", "a AND NOT b", bySignature{"a": found(at(1)), "b": capped(many, at(2))}, false, true},
		{"NOT over an open function", "a AND NOT [b, c]", bySignature{"a": found(at(1)), "b": found(at(5)), "c": capped(many, at(2))}, true, false},
		{"an OR with a final yes", "a OR [b, c]", bySignature{"a": found(at(1)), "b": found(at(5)), "c": capped(many, at(2))}, true, true},
		{"an AND with a final no", "d AND [b, c]", bySignature{"b": found(at(5)), "c": capped(many, at(2))}, false, true},
		{"the count is exact", "a AND NOT COUNT(b, 9001)", bySignature{"a": found(at(1)), "b": capped(many, at(2))}, true, true},
		{"a count in a window is not", "COUNT(b, 3, 5)", bySignature{"b": capped(many, at(2))}, false, false},
		// An unkept finding of a, after line 2, could raise b's time.
		{"a time after the last kept finding", "[a, ..1h, b]", bySignature{"a": capped(many, timed(2, 0)), "b": found(timed(9, 0))}, true, false},
		{"a time up to the last kept finding", "[a, ..1h, b]", bySignature{"a": capped(many, timed(2, 0), timed(9, 0)), "b": found(timed(9, 0))}, true, true},
		{"START and END are known under a cap", "[START, ..1h, a] AND [a, ..1h, END]", bySignature{"a": capped(many, timed(2, second))}, true, true},
	} {
		got := answerOf(t, tc.text, fileOf(tc.file))
		if got.Matched != tc.matched || got.Complete != tc.complete {
			t.Errorf("%s: %q: matched %v, complete %v; want %v, %v",
				tc.name, tc.text, got.Matched, got.Complete, tc.matched, tc.complete)
		}
	}
}

// Untimed findings are those of the terms at an end of a time distance,
// each counted once.
func TestEvaluate_UntimedFindings(t *testing.T) {
	file := fileOf(bySignature{
		"a": found(at(1), timed(2, 0)), "b": found(at(3), at(4)), "c": found(at(5)), "d": found(at(6)),
	})
	for text, want := range map[string]int{
		"[a, ..1h, b] AND c":           3,
		"[a, ..5, b]":                  0,
		"[a, ..1h, b, ..5, c, d]":      3,
		"[a, b, c, ..1h]":              2,
		"[START, a, c, ..1h]":          1,
		"[START, ..1h, a, ..5, b]":     1,
		"[a, ..5, b, ..1h, END]":       2,
		"{a, g, 1h} OR [b, ..1h, c]":   4,
		"a AND NOT COUNT(h, 2, 1h)":    2,
		"COUNT(b, 2) OR 2 OF (a, b)":   0,
		"[a, ..1h, b] OR [c, 1h.., b]": 4,
	} {
		if got := answerOf(t, text, file).UntimedFindings; got != want {
			t.Errorf("%q: %d untimed findings, want %d", text, got, want)
		}
	}
}

// An amount past what a file can hold, up to the largest 64-bit number,
// is a distance no two findings reach.
func TestEvaluate_AmountsPastEveryFile(t *testing.T) {
	file := fileOf(bySignature{
		"a": found(timed(1, math.MinInt64/2-10)), "b": found(timed(9, math.MaxInt64/2+10)),
	})
	const most = "18446744073709551615"
	for text, want := range map[string]bool{
		"[a, .." + most + ", b]":          true,
		"[a, " + most + ".., b]":          false,
		"{a, b, " + most + "B}":           true,
		"{a, b, " + most + "B..}":         false,
		"COUNT((a | b), 2, " + most + ")": true,
		"COUNT(a, " + most + ")":          false,
		"COUNT(a, " + most + ", 5)":       false,
		// The time between the two does not fit in 64 bits.
		"[a, 3650d.., b]": true,
		"[a, ..3650d, b]": false,
		"{a, b, 3650d}":   false,
	} {
		if got := answerOf(t, text, file).Matched; got != want {
			t.Errorf("%q: matched %v, want %v", text, got, want)
		}
	}
}
