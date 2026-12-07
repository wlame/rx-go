package sigscan

import (
	"reflect"
	"testing"

	"github.com/wlame/rx-go/internal/rules"
)

// What a scan of a text finds answers a rule over it: the lines, offsets
// and times of the findings, and the count past the cap, all reach the
// rule, and a bound term leads back to the scan's own finding.
func TestRuleFindings_AnswerARuleOverAScannedText(t *testing.T) {
	sigs := loadSigs(t, sigFile(
		kindSig("dump", "block", `start: '^dump'`, `continue: '^ '`),
		regexSig("word-x", `zzx`),
	), "dump", "word-x")
	const text = "2026-03-02 09:00:00 INFO start\n" +
		"2026-03-02 09:00:01 INFO next\n" +
		"dump\n" +
		" one\n" +
		"2026-03-02 09:00:02 INFO next\n" +
		"2026-03-02 09:00:03 INFO zzx\n" +
		"2026-03-02 09:00:04 INFO zzx\n" +
		"2026-03-02 09:00:05 INFO zzx"
	res := scanOne(t, text, sigs, Options{Cap: 2, LookbackBytes: 1 << 10})

	// The block ends on line 4 and takes the time of line 2.
	condition, err := rules.Compile("[START, 2..2, dump, 2..2, word-x, 1s..1s, word-x, END, ..8] AND COUNT(word-x, 3)")
	if err != nil {
		t.Fatal(err)
	}
	resolved := &rules.Resolved{SignatureIDs: []string{"dump", "word-x"}}
	for _, term := range condition.Terms() {
		resolved.Operands = append(resolved.Operands, rules.ResolvedOperand{
			Term: term.Number, Operand: term.Operands[0], SignatureIDs: []string{term.Operands[0].Name},
		})
	}
	first := *res.BySignature["dump"].Findings[0].TimeMS - 1000
	got, err := rules.NewEvaluator(condition, resolved).Evaluate(rules.FileFindings{
		BySignature:   RuleFindings(res.BySignature),
		HasTimestamps: true,
		Ends:          rules.FileEnds{Lines: res.TextLines, Bytes: res.TextBytes, FirstTimeMS: &first},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Matched || !got.Complete || len(got.Terms) != 4 {
		t.Fatalf("the answer is %+v", got)
	}
	for i, want := range []struct {
		signature string
		index     int
		line      int64
	}{{"dump", 0, 3}, {"word-x", 0, 6}, {"word-x", 1, 7}, {"word-x", 0, 6}} {
		term := got.Terms[i]
		own := res.BySignature[want.signature].Findings[want.index]
		if term.Signature != want.signature || term.Index != want.index || own.StartLine != want.line ||
			!reflect.DeepEqual(term.Finding, rules.Finding{
				StartLine: own.StartLine, EndLine: own.EndLine,
				StartOffset: own.StartOffset, EndOffset: own.EndOffset, TimeMS: own.TimeMS,
			}) {
			t.Errorf("term %d is %+v, want finding %d of %s on line %d", i+1, term, want.index, want.signature, want.line)
		}
	}
}
