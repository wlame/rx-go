package rules

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// caseGenerator makes conditions over the invented catalogue and files to
// evaluate them on.
//
// Go note: it embeds generator, so it has its random numbers; its own
// methods hide those of the same name.
type caseGenerator struct {
	generator
	// timesOnly makes every range a time, with more steps and more
	// markers: what leveling does shows only where a condition compares
	// many times.
	timesOnly bool
}

// word is an operand word of the invented catalogue.
func (g caseGenerator) word() string {
	return pick(g.generator, "a", "b", "c", "d", "g", "h")
}

// functionTerm is a word or a bracketed OR of two.
func (g caseGenerator) functionTerm() string {
	if g.IntN(4) == 0 {
		return "(" + g.word() + " | " + g.word() + ")"
	}
	return g.word()
}

// amounts are distances of one kind that the invented files reach, in
// rising order, and one that no file reaches.
func (g caseGenerator) amounts(kind DistanceKind) []string {
	switch kind {
	case Lines:
		return []string{"0", "1", "2", "3", "4", "6", "9", "13", "18446744073709551615"}
	case Bytes:
		return []string{"0B", "5B", "10B", "15B", "20B", "40B", "85B", "130B", "9223372036854775809B"}
	}
	return []string{"0ms", "1ms", "250ms", "500ms", "1s", "1500ms", "3s", "6s", "3650d"}
}

func (g caseGenerator) kind() DistanceKind {
	if g.timesOnly {
		return Time
	}
	return pick(g.generator, Lines, Bytes, Time)
}

// oneEnded is a range with one end; anyRange may have both.
func (g caseGenerator) oneEnded() string {
	// The last amount, which nothing reaches, is drawn one time in six.
	amount := pick(g.generator, g.amounts(g.kind())[:8+g.IntN(6)/5]...)
	return pick(g.generator, amount, ".."+amount, amount+"..")
}

func (g caseGenerator) anyRange() string {
	if g.IntN(4) > 0 {
		return g.oneEnded()
	}
	amounts := g.amounts(g.kind())
	low, high := g.IntN(len(amounts)), g.IntN(len(amounts))
	return amounts[min(low, high)] + ".." + amounts[max(low, high)]
}

// list joins least or more terms, each step with a range now and then.
func (g caseGenerator) list(least int, steps bool) []string {
	var parts []string
	for i := range least + g.IntN(3) {
		if steps && i > 0 && (g.timesOnly || g.IntN(2) == 0) {
			parts = append(parts, g.anyRange())
		}
		parts = append(parts, g.functionTerm())
	}
	return parts
}

func (g caseGenerator) sequence() string {
	start, end := g.IntN(4) == 0 || g.timesOnly && g.IntN(2) == 0, g.IntN(4) == 0
	least := 2
	if start || end {
		least = 1
	}
	parts := g.list(least, true)
	if start {
		parts = append([]string{"START"}, slices.Concat(pick(g.generator, nil, []string{g.anyRange()}), parts)...)
	}
	if end {
		parts = append(append(parts, pick(g.generator, nil, []string{g.anyRange()})...), "END")
	}
	if g.IntN(3) == 0 {
		parts = append(parts, g.oneEnded())
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

func (g caseGenerator) function() string {
	switch g.IntN(6) {
	case 0, 1, 2:
		return g.sequence()
	case 3:
		return "{" + strings.Join(append(g.list(2, false), g.anyRange()), ", ") + "}"
	case 4:
		if g.IntN(3) == 0 {
			return fmt.Sprintf("COUNT(%s, %d)", g.functionTerm(), 1+g.IntN(8))
		}
		return fmt.Sprintf("COUNT(%s, %d, %s)", g.functionTerm(), 1+g.IntN(4), pick(g.generator, g.amounts(g.kind())...))
	}
	terms := g.list(1, false)
	quantity := pick(g.generator, "ALL", "ONE", fmt.Sprint(1+g.IntN(len(terms))))
	return quantity + " OF (" + strings.Join(terms, ", ") + ")"
}

// conditionText is a condition of functions and bare operands, joined at
// most depth levels deep.
func (g caseGenerator) conditionText(depth int) string {
	if depth == 0 || g.IntN(3) == 0 {
		if g.IntN(4) == 0 {
			return g.word()
		}
		return g.function()
	}
	left, right := g.conditionText(depth-1), g.conditionText(depth-1)
	return "(" + left + pick(g.generator, " AND ", " AND ", " OR ", " AND NOT ", " OR NOT ") + right + ")"
}

// files is an invented file, and the same file as a scan with a cap
// keeps it. Up to five findings of each signature start on lines 1 to
// 20, some of them blocks of up to four lines, and take the time of
// their first line; line times rise, now and then step back, and some
// lines have none.
func (g caseGenerator) files() (whole, kept FileFindings) {
	const lines = 24
	times := make([]*int64, lines+1)
	var first, last *int64
	clock := int64(1_000_000)
	for line := 1; line <= lines; line++ {
		clock += 250 * g.Int64N(7)
		if g.IntN(5) == 0 {
			clock -= 250 * g.Int64N(16)
		}
		if line == 2 && g.IntN(2) == 0 {
			// The first line's clock was far ahead of the next lines'.
			clock -= 8000
		}
		if g.IntN(6) > 0 {
			at := clock
			times[line], last = &at, &at
			if first == nil {
				first = &at
			}
		}
	}
	if g.IntN(6) == 0 {
		first = nil
	}
	if g.IntN(6) == 0 {
		last = nil
	}
	whole = FileFindings{
		BySignature:   bySignature{},
		HasTimestamps: g.IntN(12) > 0,
		Ends:          FileEnds{Lines: lines, Bytes: lines * lineBytes, FirstTimeMS: first, LastTimeMS: last},
	}
	kept = whole
	kept.BySignature = bySignature{}
	for _, id := range signatureIDs {
		var findings []Finding
		for _, line := range g.Perm(20)[:g.IntN(6)] {
			f := block(int64(line+1), int64(line+1+pick(g.generator, 0, 0, 0, 1, 2, 4)))
			f.TimeMS = times[line+1]
			findings = append(findings, f)
		}
		all := found(findings...)
		whole.BySignature[id], kept.BySignature[id] = all, all
		if len(findings) >= 2 && g.IntN(3) == 0 {
			cut := all
			cut.Findings = all.Findings[:1+g.IntN(len(findings)-1)]
			kept.BySignature[id] = cut
		}
		if len(findings) == 0 && g.IntN(2) == 0 {
			delete(kept.BySignature, id)
		}
	}
	return whole, kept
}

// describeFile is a file as a person can read it in a failure.
func describeFile(file FileFindings) string {
	ms := func(t *int64) string {
		if t == nil {
			return "-"
		}
		return fmt.Sprint(*t)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "timestamps %v, first %s, last %s\n", file.HasTimestamps, ms(file.Ends.FirstTimeMS), ms(file.Ends.LastTimeMS))
	for _, id := range slices.Sorted(maps.Keys(file.BySignature)) {
		s := file.BySignature[id]
		fmt.Fprintf(&b, "%s (count %d):", id, s.Count)
		for _, f := range s.Findings {
			fmt.Fprintf(&b, " %d-%d@%s", f.StartLine, f.EndLine, ms(f.TimeMS))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// often is how many times the generated cases must reach each kind of
// verdict, and now and then how many times each misreading of the
// documentation must give another answer.
const often, nowAndThen = 50, 20

// The evaluator and the oracle agree on every field of the answer, on
// generated conditions and small files. The test also holds its cases to
// account: every kind of function must often hold, often not hold and
// often be left open by a cap, every error must come up, and every
// misreading of the documentation must give another answer now and then.
func TestEvaluate_AgreesWithTryingEveryCombination(t *testing.T) {
	t.Parallel()
	g := caseGenerator{generator: newGenerator(6)}
	reached := map[string]int{}
	for range 15_000 {
		g.timesOnly = g.IntN(3) == 0
		depth := g.IntN(3)
		if g.timesOnly {
			depth = 2
		}
		text := g.conditionText(depth)
		whole, kept := g.files()
		c, err := Compile(text)
		if err != nil {
			// The negation check refuses some, as NOT can stand anywhere.
			continue
		}
		resolved := resolveInvented(c)
		got, gotErr := NewEvaluator(c, resolved).Evaluate(kept)
		before := reached[overstated]
		want, wantErr := ask(c, resolved, kept, asDocumented, reached)
		isOverstated := reached[overstated] > before
		if gotErr != wantErr || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s\n%sgot  %+v, %v\nwant %+v, %v", c.Canonical(), describeFile(kept), got, gotErr, want, wantErr)
		}
		if wantErr != nil {
			reached[wantErr.(*FileError).Code]++
			continue
		}
		reached[fmt.Sprintf("matched %v, complete %v", want.Matched, want.Complete)]++
		if want.UntimedFindings > 0 {
			reached["untimed findings"]++
		}
		// What is complete stays true over every finding.
		truth, _ := ask(c, resolved, whole, asDocumented, nil)
		if want.Complete && truth.Matched != want.Matched && !isOverstated {
			t.Fatalf("%s is said to be complete\n%sand over every finding it is not\n%s",
				c.Canonical(), describeFile(kept), describeFile(whole))
		}
		for _, m := range misreadings {
			if other, _ := ask(c, resolved, kept, m, nil); !reflect.DeepEqual(other, want) {
				reached["misread: "+string(m)]++
			}
		}
	}

	expected := []string{
		"matched true, complete true", "matched true, complete false",
		"matched false, complete true", "matched false, complete false",
		"untimed findings", "no_timestamps", "no_first_time", "no_last_time",
		"K OF: yes", "K OF: no", "COUNT without a window: yes", "COUNT without a window: no",
	}
	for _, function := range []string{
		"SEQUENCE", "SEQUENCE from START", "SEQUENCE to END", "a step in lines", "a step in bytes", "a step in time",
		"a whole match of at most", "a whole match of at least",
		"WITHIN in lines", "WITHIN in bytes", "WITHIN in time", "WITHIN with a lower end",
		"COUNT in a window of lines", "COUNT in a window of bytes", "COUNT in a window of time",
	} {
		expected = append(expected, function+": yes", function+": no", function+": not final")
	}
	enough := func(what string, least int) {
		t.Logf("%6d  %s", reached[what], what)
		if reached[what] < least {
			t.Errorf("the generated cases reach %q %d times, want %d or more", what, reached[what], least)
		}
	}
	for _, what := range expected {
		enough(what, often)
	}
	for _, m := range misreadings {
		enough("misread: "+string(m), nowAndThen)
	}
}
