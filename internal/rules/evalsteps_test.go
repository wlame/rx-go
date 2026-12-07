package rules

import (
	"math/bits"
	"testing"
)

// The work of every function grows as n log n in the number of findings:
// the evaluator counts its steps (comparisons, search steps, tree nodes,
// matching steps), and the count stays within a small multiple of
// n log2 n. A step that looked at every pair of findings would pass the
// limit more than a hundred times over.
func TestEvaluate_StepsGrowAsNLogN(t *testing.T) {
	t.Parallel()
	const perSignature, factor = 5_000, 8
	// One finding every 7 lines, each fifth a block of three lines, timed
	// a second per line with a step back of 5 seconds every 97 lines.
	every7Lines := func(from int64) SignatureFindings {
		findings := make([]Finding, perSignature)
		for i := range findings {
			line := from + 7*int64(i)
			f := at(line)
			if i%5 == 0 {
				f = block(line, line+2)
			}
			ms := line * second
			if line%97 == 0 {
				ms -= 5 * second
			}
			f.TimeMS = &ms
			findings[i] = f
		}
		return SignatureFindings{Findings: findings, Count: perSignature}
	}
	// a, b and c take turns from line 1 on; d lies far after them, and
	// its last line is 5 lines before the end of the text.
	file := fileOf(bySignature{
		"a": every7Lines(1), "b": every7Lines(3), "c": every7Lines(5), "d": every7Lines(10_000_000),
	})
	lines := int64(10_034_998)
	first, last := second, lines*second
	file.Ends = FileEnds{Lines: lines, Bytes: lines * lineBytes, FirstTimeMS: &first, LastTimeMS: &last}

	const n = 4 * perSignature
	limit := factor * n * bits.Len(n)
	for text, want := range map[string]bool{
		"[a, ..5, b, ..1h, c, ..2h]":      true,
		"[a, 2..3, b, 1..2, c, 4..]":      true,
		"[a, 2..3, b, 1..2, c, 40..]":     false,
		"[a, b, c, d, ..1h]":              false,
		"[d, a]":                          false,
		"[g, h, g, (a | b | c), ..1]":     false,
		"[START, 5.., a, ..2, b, ..2, c]": true,
		"[a, 2..3, b, ..10, END]":         false,
		"[c, d, ..5, END]":                true,
		"[c, d, ..4, END]":                false,
		"[START, 1h.., d, ..5s, END]":     true,
		"[START, a, b, c, d, END, ..1h]":  false,
		"{a, b, c, 10}":                   true,
		"{a, g, 5..50}":                   true,
		"{a, d, 100}":                     false,
		"{a, h, 6s..8s}":                  true,
		"{a, h, 3s..4s}":                  false,
		"{a, a, b, c, 4}":                 false,
		"COUNT(a, 3, 20)":                 true,
		"COUNT(a, 50, 20)":                false,
		// A b whose own time steps back takes the time of the c before
		// it, so two findings of g do fall within a second; three never.
		"COUNT(g, 2, 1s)":   true,
		"COUNT(g, 3, 1s)":   false,
		"2 OF (a, b, c, d)": true,
		"a AND NOT d":       false,
	} {
		var steps probe
		got, err := compileInvented(t, text).evaluate(file, &steps)
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		if got.Matched != want {
			t.Errorf("%q: matched %v, want %v", text, got.Matched, want)
		}
		t.Logf("%9d steps of %d: %s", steps.steps, limit, text)
		if steps.steps > limit {
			t.Errorf("%q: %d steps, over the limit of %d", text, steps.steps, limit)
		}
	}
}
