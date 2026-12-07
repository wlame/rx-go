package sigscan

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/wlame/rx-go/internal/config"
	"github.com/wlame/rx-go/internal/filekind"
	"github.com/wlame/rx-go/internal/index"
	"github.com/wlame/rx-go/internal/rules"
	"github.com/wlame/rx-go/internal/signatures"
)

// Examples is the examples check of this engine, as
// signatures.LoadOptions.Examples takes it: the commands that load
// signature files pass it. The loader cannot call the engine itself, since
// this package imports it.
var Examples signatures.ExamplesChecker = examplesChecker{}

// examplesChecker is the type of Examples. It holds nothing; it gives the
// two functions of this package the shape of the interface.
type examplesChecker struct{}

// CheckSignature is CheckExamples.
func (examplesChecker) CheckSignature(sig *signatures.Signature) error {
	return CheckExamples(sig)
}

// CheckRule is CheckRuleExamples.
func (examplesChecker) CheckRule(rule *signatures.Rule, cat *signatures.Catalogue) error {
	return CheckRuleExamples(rule, cat)
}

// CheckRuleExamples runs a rule over its own examples: each text is
// scanned as a file of its own for the signatures the rule's condition
// names, and the condition is evaluated over what the scan found. Every
// `match` text must give yes and every `no_match` text no. Times are read
// when the condition compares times; a text that cannot be evaluated then
// (it has no timestamps) fails with that reason, whichever list it is in.
//
// cat is the catalogue the rule was resolved against.
func CheckRuleExamples(rule *signatures.Rule, cat *signatures.Catalogue) error {
	check := ruleCheck{
		evaluator:  rules.NewEvaluator(rule.Condition, rule.Resolved),
		needsTimes: rule.NeedsTimes(),
		fileTimes:  rule.Condition.FileTimes(),
	}
	for _, id := range rule.SignatureIDs() {
		if sig, ok := cat.Lookup(id); ok {
			check.sigs = append(check.sigs, sig)
		}
	}
	lists := []struct {
		name  string
		texts []string
		want  bool
	}{{"match", rule.Examples.Match, true}, {"no_match", rule.Examples.NoMatch, false}}
	for _, list := range lists {
		for i, text := range list.texts {
			got, err := check.evaluate([]byte(text))
			// Go note: errors.As asks whether err is a *rules.FileError, a
			// reason the text cannot be evaluated; any other error is the
			// scan's own.
			var unfit *rules.FileError
			switch {
			case errors.As(err, &unfit):
				return fmt.Errorf("%s example %d: %w", list.name, i+1, err)
			case err != nil:
				return err
			case list.want && !got.Matched:
				return fmt.Errorf("%s example %d is not matched", list.name, i+1)
			case !list.want && got.Matched:
				return fmt.Errorf("%s example %d is matched, its first finding on line %d", list.name, i+1, firstLine(got))
			}
		}
	}
	return nil
}

// firstLine is the lowest first line among the findings of a match.
func firstLine(e rules.Evaluation) int64 {
	var first int64
	for i, term := range e.Terms {
		if i == 0 || term.Finding.StartLine < first {
			first = term.Finding.StartLine
		}
	}
	return first
}

// ruleCheck is a rule prepared to be evaluated over texts held in memory.
type ruleCheck struct {
	evaluator  *rules.Evaluator
	sigs       []*signatures.Signature
	needsTimes bool
	fileTimes  rules.FileTimes
}

// evaluate answers the rule for one text. The text is the file: START is
// its first line, END its end, and their times those of its first and last
// stamped line. The lookback is the default of RX_TIMESTAMP_LOOKBACK_KB,
// not the environment's value, so a file that loads on one machine loads
// on every other.
func (c *ruleCheck) evaluate(text []byte) (rules.Evaluation, error) {
	opts := Options{Workers: 1, TimeMode: TimesOff, LookbackBytes: config.DefaultTimestampLookbackKB * 1024}
	if c.needsTimes {
		opts.TimeMode = TimesOnDemand
	}
	res, err := scanBytes(context.Background(), text, c.sigs, opts)
	if err != nil {
		return rules.Evaluation{}, err
	}
	file := rules.FileFindings{
		BySignature: RuleFindings(res.BySignature),
		Ends:        rules.FileEnds{Lines: res.TextLines, Bytes: res.TextBytes},
	}
	if c.needsTimes {
		times, err := textTimes(text)
		if err != nil {
			return rules.Evaluation{}, err
		}
		file.HasTimestamps = times != nil
		if times != nil && (c.fileTimes.First || c.fileTimes.Last) {
			file.Ends.FirstTimeMS, file.Ends.LastTimeMS = times.ends(text)
		}
	}
	return c.evaluator.Evaluate(file)
}

// textTimes reads the timestamp format of a text held in memory, as
// scanBytes does; nil when its head has none rx knows.
func textTimes(text []byte) (*timeSource, error) {
	return detectTimes(bytes.NewReader(text), int64(len(text)), filekind.Kind{}, 0, 0)
}

// ends are the times of the first and the last stamped line of text, nil
// when no line has one. It reads every line between the ends and the
// stamps: an example is a short text.
func (t *timeSource) ends(text []byte) (first, last *int64) {
	// Go note: SplitAfter keeps each line's "\n"; index.StampWindow takes
	// the line ending off, as the scan does.
	lines := bytes.SplitAfter(text, []byte{'\n'})
	for _, line := range lines {
		if ms, _, ok := t.stampOfWindow(index.StampWindow(line)); ok {
			first = &ms
			break
		}
	}
	for i := len(lines) - 1; i >= 0 && first != nil; i-- {
		if ms, _, ok := t.stampOfWindow(index.StampWindow(lines[i])); ok {
			last = &ms
			break
		}
	}
	return first, last
}
