package rules

import (
	"cmp"
	"reflect"
	"slices"
	"testing"
)

// An invented catalogue of four signatures, a, b, c and d, in that order,
// and invented files whose every line is 10 bytes long, so that line n
// starts at offset 10(n-1).

// signatureIDs are the invented signatures in catalogue order.
var signatureIDs = []string{"a", "b", "c", "d"}

// groupsOf are the operand words that name several signatures. Every
// other word names the signature of that id.
var groupsOf = map[string][]string{"g": {"b", "c"}, "h": {"a", "d"}}

// lineBytes is the length of every invented line, its line break
// included; textLines how many of them a file has when a test does not
// say.
const lineBytes, textLines = 10, 24

// resolveInvented resolves a condition against the invented catalogue.
func resolveInvented(c *Condition) *Resolved {
	out := &Resolved{}
	for _, term := range c.Terms() {
		for _, operand := range term.Operands {
			ids, isGroup := groupsOf[operand.Name]
			if !isGroup {
				ids = []string{operand.Name}
			}
			out.Operands = append(out.Operands, ResolvedOperand{Term: term.Number, Operand: operand, SignatureIDs: ids})
		}
	}
	for _, id := range signatureIDs {
		if slices.ContainsFunc(out.Operands, func(o ResolvedOperand) bool { return slices.Contains(o.SignatureIDs, id) }) {
			out.SignatureIDs = append(out.SignatureIDs, id)
		}
	}
	return out
}

// block is a finding from line start to line end, without a time.
func block(start, end int64) Finding {
	return Finding{StartLine: start, EndLine: end, StartOffset: (start - 1) * lineBytes, EndOffset: end * lineBytes}
}

// at is a finding on one line, without a time.
func at(line int64) Finding { return block(line, line) }

// timed is a finding on one line with a time.
func timed(line, ms int64) Finding {
	f := at(line)
	f.TimeMS = &ms
	return f
}

// found are the findings of one signature, all of them kept.
func found(findings ...Finding) SignatureFindings {
	slices.SortStableFunc(findings, func(x, y Finding) int {
		return cmp.Or(cmp.Compare(x.StartLine, y.StartLine), cmp.Compare(x.EndLine, y.EndLine))
	})
	return SignatureFindings{Findings: findings, Count: int64(len(findings))}
}

// capped are the first findings of a signature that has count of them.
func capped(count int64, findings ...Finding) SignatureFindings {
	s := found(findings...)
	s.Count = count
	return s
}

// bySignature shortens the files of the tests.
type bySignature = map[string]SignatureFindings

// fileOf is a file with timestamps that holds these findings: textLines
// lines, its first time 0 and its last time 10 seconds.
func fileOf(findings bySignature) FileFindings {
	first, last := int64(0), int64(10_000)
	return FileFindings{
		BySignature: findings, HasTimestamps: true,
		Ends: FileEnds{Lines: textLines, Bytes: textLines * lineBytes, FirstTimeMS: &first, LastTimeMS: &last},
	}
}

// compileInvented compiles a condition and prepares its evaluator.
func compileInvented(t *testing.T, text string) *Evaluator {
	t.Helper()
	c, err := Compile(text)
	if err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return NewEvaluator(c, resolveInvented(c))
}

// answerOf is the answer of a condition for a file that can give one.
func answerOf(t *testing.T, text string, file FileFindings) Evaluation {
	t.Helper()
	got, err := compileInvented(t, text).Evaluate(file)
	if err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return got
}

// bind is a bound term as the tables write it: its number, the signature
// found and the finding's first line.
type bind struct {
	term      int
	signature string
	line      int64
}

// checkBound compares the terms of a match with those wanted; none wanted
// means that the condition must not hold.
func checkBound(t *testing.T, text string, got Evaluation, want ...bind) {
	t.Helper()
	if got.Matched != (len(want) > 0) {
		t.Errorf("%q: matched %v, want %v", text, got.Matched, len(want) > 0)
	}
	var bound []bind
	for _, b := range got.Terms {
		bound = append(bound, bind{b.Term, b.Signature, b.Finding.StartLine})
	}
	if !reflect.DeepEqual(bound, want) {
		t.Errorf("%q: bound %v, want %v", text, bound, want)
	}
}
