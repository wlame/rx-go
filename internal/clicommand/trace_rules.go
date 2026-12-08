package clicommand

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/wlame/rx-go/internal/findings"
	"github.com/wlame/rx-go/internal/output"
	"github.com/wlame/rx-go/internal/rules"
	"github.com/wlame/rx-go/internal/samples"
	"github.com/wlame/rx-go/internal/signatures"
	"github.com/wlame/rx-go/internal/sigscan"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// `rx trace --rule=…`: the rules of a run, compiled before any file is
// read, evaluated on each file right after its scan, and the answer's
// rules and rule_results with the exit code they decide.
//
// A value of --rule is a rule id (a rule of the user's signature files)
// or else a condition written on the command line. Nothing about a rule
// is cached: each run evaluates every rule again over the findings the
// scan gives (from the findings cache when it holds them).

// ruleFlag is the flag of `rx trace` that evaluates a rule on every file.
const ruleFlag = "rule"

// notScannedCode is the error code of a file whose scan, or the read of
// its first and last time, failed, so no rule could be evaluated on it.
// The other codes are the evaluator's (rules.FileError).
const notScannedCode = "not_scanned"

// ruleValues is the value of --rule: one condition or id per use, as
// written.
//
// Go note: pflag reads `--rule ID` (no "=") as a flag and its value only
// when the flag has no NoOptDefVal, and it takes an empty NoOptDefVal for
// "none". So a bare --rule stands for bareRule, which Set keeps as the
// empty value that compileRules refuses, and the next word stays a path.
type ruleValues []string

// bareRule is what pflag hands Set for a --rule without "=". No argument
// of a process can hold a NUL byte, so it is never a value a user gave.
const bareRule = "\x00"

// String implements pflag.Value.
func (v *ruleValues) String() string { return "" }

// Type implements pflag.Value: the name of the value in the help.
func (v *ruleValues) Type() string { return "stringArray" }

// Set implements pflag.Value: one use of the flag.
func (v *ruleValues) Set(value string) error {
	if value == bareRule {
		value = ""
	}
	*v = append(*v, value)
	return nil
}

// bindRuleFlag declares --rule=VALUE (repeatable) on cmd, bound to
// values.
func bindRuleFlag(cmd *cobra.Command, values *ruleValues) {
	cmd.Flags().Var(values, ruleFlag,
		"Evaluate a rule on every file and answer yes or no: a rule id, or a condition in "+
			"single quotes (--rule='error-line AND NOT retry-ok'); repeatable. Exit 8 when no "+
			"file matched. With it every positional is a path and a pattern goes with -e")
	flag := cmd.Flags().Lookup(ruleFlag)
	flag.NoOptDefVal = bareRule
	hideNoOptDefault(cmd, flag)
}

// hideNoOptDefault keeps flag's NoOptDefVal out of cmd's help: pflag
// writes it after the flag's name ("[=…]"), and bareRule is no value to
// show.
//
// Go note: cobra prints the help after it has parsed the command line, so
// taking the value away while the help is written changes no parse.
func hideNoOptDefault(cmd *cobra.Command, flag *pflag.Flag) {
	printHelp := cmd.HelpFunc()
	cmd.SetHelpFunc(func(c *cobra.Command, args []string) {
		kept := flag.NoOptDefVal
		flag.NoOptDefVal = ""
		defer func() { flag.NoOptDefVal = kept }()
		printHelp(c, args)
	})
}

// runRule is one rule of the run: a rule of the catalogue, or a condition
// given on the command line.
type runRule struct {
	// key names the rule in the answer: its id, or the canonical text of
	// an inline condition. The same text is what an equivalent command
	// gives --rule.
	key       string
	condition *rules.Condition
	resolved  *rules.Resolved
	// rule is the catalogue's rule; nil for an inline condition.
	rule *signatures.Rule
}

// wire is the rule as the answer's rules list it.
func (r *runRule) wire() rxtypes.RuleRef {
	ref := rxtypes.RuleRef{
		Condition: r.condition.Canonical(),
		// Appended to an empty list, so the member is never null.
		Signatures: append([]string{}, r.resolved.SignatureIDs...),
		NeedsTimes: r.condition.NeedsTimes(),
	}
	if r.rule != nil {
		id, level, name := r.rule.ID, string(r.rule.Level), r.rule.Name
		ref.ID, ref.Level, ref.Name = &id, &level, &name
	}
	return ref
}

// compileRules are the rules the values of --rule name, in command-line
// order, each once: a value that names a rule already listed, in any
// spelling, adds nothing. A value that cannot be taken is a usage error
// (exit 2), reported before any file is read.
func compileRules(cat *signatures.Catalogue, values []string) ([]*runRule, error) {
	var compiled []*runRule
	for _, value := range values {
		rule, err := compileRule(cat, value)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(compiled, func(r *runRule) bool { return r.key == rule.key }) {
			compiled = append(compiled, rule)
		}
	}
	return compiled, nil
}

// compileRule is one value of --rule: a rule id, or a condition.
func compileRule(cat *signatures.Catalogue, value string) (*runRule, error) {
	if !utf8.ValidString(value) {
		return nil, refuseRule(value, "a condition is UTF-8 text")
	}
	if strings.TrimSpace(value) == "" {
		return nil, exitWithError(os.Stderr, ExitUsageError, "--rule takes a value: write --rule=ID or --rule='CONDITION'")
	}
	if rule, ok := cat.LookupRule(value); ok {
		return &runRule{key: rule.ID, condition: rule.Condition, resolved: rule.Resolved, rule: rule}, nil
	}
	if refused := cat.RefusedRule(value); len(refused) > 0 {
		reason := "rule " + value + " was not loaded"
		for _, loadErr := range refused {
			reason += "; " + loadErr.Error()
		}
		return nil, refuseRule(value, reason)
	}
	condition, resolved, err := cat.CompileCondition(value)
	if err != nil {
		return nil, refuseCondition(value, err)
	}
	return &runRule{key: condition.Canonical(), condition: condition, resolved: resolved}, nil
}

// refuseRule is `--rule=VALUE: reason`, exit 2.
func refuseRule(value, reason string) error {
	return exitWithError(os.Stderr, ExitUsageError, "--rule=%s: %s", value, reason)
}

// refuseCondition reports a condition that does not compile: a hint when
// the value looks like a piece of a condition the shell split, else the
// reason, and under it the condition with carets at the place.
func refuseCondition(value string, err error) error {
	if hint := rules.QuotingHint(value); hint != "" {
		return refuseRule(value, hint)
	}
	var at *rules.Error
	if !errors.As(err, &at) {
		return refuseRule(value, err.Error())
	}
	sentence, place, _ := strings.Cut(at.Render(value), "\n")
	refusal := refuseRule(value, sentence)
	for _, line := range strings.Split(place, "\n") {
		// SECURITY: the condition is shown as the user wrote it, so its
		// control bytes are written out, as in the error line. A carriage
		// return that ends the line is the end of the line.
		_, _ = fmt.Fprintln(os.Stderr, output.PrintableMessage(strings.TrimSuffix(line, "\r")))
	}
	return refusal
}

// ruleSignatures are the signatures the rules name, each once, in
// catalogue order: what the scan of each file runs for them.
func ruleSignatures(cat *signatures.Catalogue, compiled []*runRule) []*signatures.Signature {
	named := map[string]bool{}
	for _, rule := range compiled {
		for _, id := range rule.resolved.SignatureIDs {
			named[id] = true
		}
	}
	return slices.DeleteFunc(cat.Signatures(), func(s *signatures.Signature) bool { return !named[s.ID] })
}

// ruleRun evaluates the rules of a run on each file the scan hands it. It
// is the findings.FileObserver of the trace, so its methods run one after
// another on the goroutine of the scan and need no lock.
type ruleRun struct {
	rules []*runRule
	// evaluators holds one evaluator per rule, built once for the run.
	evaluators []*rules.Evaluator
	// needsTimes says whether any rule compares times, and fileTimes
	// which of a file's times the markers START and END read, over every
	// rule of the run.
	needsTimes bool
	fileTimes  rules.FileTimes
	// index gives a file's line index, for its first and last time
	// (samples.NoIndex with --no-index).
	index samples.IndexLoader
	// results holds each rule's answers, in rule order, a file after the
	// other.
	results [][]rxtypes.RuleResult
	// times is each bound term's time as its log writes it, for the human
	// output.
	times map[output.RuleTermKey]int64
}

// newRuleRun is the run of compiled, which may be empty.
func newRuleRun(compiled []*runRule, index samples.IndexLoader) *ruleRun {
	run := &ruleRun{
		rules: compiled, index: index,
		results: make([][]rxtypes.RuleResult, len(compiled)),
		times:   map[output.RuleTermKey]int64{},
	}
	for _, rule := range compiled {
		run.evaluators = append(run.evaluators, rules.NewEvaluator(rule.condition, rule.resolved))
		run.needsTimes = run.needsTimes || rule.condition.NeedsTimes()
		times := rule.condition.FileTimes()
		run.fileTimes.First = run.fileTimes.First || times.First
		run.fileTimes.Last = run.fileTimes.Last || times.Last
	}
	return run
}

// FileScanned evaluates every rule on a file the scan has just answered.
func (run *ruleRun) FileScanned(ctx context.Context, file findings.ScannedFile) {
	ends, err := run.timeEnds(ctx, file)
	if err != nil {
		run.FileSkipped(file.ID, err.Error())
		return
	}
	found := rules.FileFindings{
		BySignature:   sigscan.RuleFindings(file.Answer.BySignature),
		HasTimestamps: ends.HasTimestamps,
		Ends: rules.FileEnds{
			Lines: file.Answer.TextLines, Bytes: file.Answer.TextBytes,
			FirstTimeMS: ends.FirstMS, LastTimeMS: ends.LastMS,
		},
	}
	for i, evaluator := range run.evaluators {
		evaluation, err := evaluator.Evaluate(found)
		if err != nil {
			run.results[i] = append(run.results[i], notEvaluated(run.rules[i].key, file.ID, fileErrorOf(err)))
			continue
		}
		run.results[i] = append(run.results[i], run.answered(run.rules[i].key, file, evaluation))
	}
}

// FileSkipped gives every rule the error of a file whose scan failed.
func (run *ruleRun) FileSkipped(fileID, reason string) {
	failure := rxtypes.RuleFileError{Code: notScannedCode, Message: reason}
	for i, rule := range run.rules {
		run.results[i] = append(run.results[i], notEvaluated(rule.key, fileID, failure))
	}
}

// timeEnds reads what the rules need to know of the file's times: whether
// it has timestamps, and its first and last time where a marker needs
// them. A run whose rules compare no times reads nothing. One without
// such a marker reads the head of the text alone, for its timestamp
// format; only a marker's time is worth loading an index for.
func (run *ruleRun) timeEnds(ctx context.Context, file findings.ScannedFile) (samples.StoredTimeEnds, error) {
	if !run.needsTimes {
		return samples.StoredTimeEnds{}, nil
	}
	index := samples.NoIndex
	if run.fileTimes.First || run.fileTimes.Last {
		index = run.index
	}
	return samples.StoredTimeEndsOf(ctx, samples.StoredTimeEndsRequest{
		Source: file.File.Pinned(), Kind: file.File.Kind(), IndexLoader: index, LastWanted: run.fileTimes.Last,
	})
}

// answered is a rule's answer for a file, as the evaluator gave it.
func (run *ruleRun) answered(key string, file findings.ScannedFile, evaluation rules.Evaluation) rxtypes.RuleResult {
	result := rxtypes.RuleResult{
		Rule: key, File: file.ID, Matched: evaluation.Matched, Complete: evaluation.Complete,
		UntimedFindings: evaluation.UntimedFindings, Matches: []rxtypes.RuleMatch{},
	}
	if !evaluation.Matched {
		return result
	}
	terms := make([]rxtypes.RuleTerm, len(evaluation.Terms))
	for i, bound := range evaluation.Terms {
		terms[i] = run.boundTerm(key, file, bound)
	}
	result.Matches = append(result.Matches, rxtypes.RuleMatch{Terms: terms})
	return result
}

// boundTerm is one bound term as the wire carries it. Its time is the
// time_ms of the finding as the answer gives it (an instant), not the
// stored one the evaluator compared; the time the log writes goes to
// run.times for the human output.
func (run *ruleRun) boundTerm(key string, file findings.ScannedFile, bound rules.BoundTerm) rxtypes.RuleTerm {
	term := rxtypes.RuleTerm{
		Term: bound.Term, Operand: bound.Operand, Signature: bound.Signature,
		StartLine: bound.Finding.StartLine, EndLine: bound.Finding.EndLine,
		StartOffset: bound.Finding.StartOffset, EndOffset: bound.Finding.EndOffset,
	}
	place := rxtypes.Finding{File: file.ID, StartLine: term.StartLine, EndLine: term.EndLine, Signature: term.Signature}
	// The file's wire findings are in the one order of every carrier, so a
	// binary search finds the bound one.
	at, found := slices.BinarySearchFunc(file.Findings, &place, func(f rxtypes.Finding, want *rxtypes.Finding) int {
		return rxtypes.CompareFindings(&f, want)
	})
	if found {
		term.TimeMS = file.Findings[at].TimeMS
	}
	if written, ok := file.FileTimes[output.KeyOf(&place)]; ok {
		run.times[output.RuleTermKey{Rule: key, File: file.ID, Term: term.Term}] = written
	}
	return term
}

// notEvaluated is a rule's answer for a file it could not be evaluated
// on. It is complete: no finding past a cap would change it.
func notEvaluated(key, fileID string, failure rxtypes.RuleFileError) rxtypes.RuleResult {
	return rxtypes.RuleResult{Rule: key, File: fileID, Complete: true, Matches: []rxtypes.RuleMatch{}, Error: &failure}
}

// fileErrorOf is the evaluator's error as the wire carries it.
//
// Go note: the evaluator returns the error interface; errors.As gives
// back its *rules.FileError, which holds the code.
func fileErrorOf(err error) rxtypes.RuleFileError {
	var failure *rules.FileError
	if errors.As(err, &failure) {
		return rxtypes.RuleFileError{Code: failure.Code, Message: failure.Message}
	}
	return rxtypes.RuleFileError{Code: notScannedCode, Message: err.Error()}
}

// finish sets the answer's rules and rule_results (by rule in
// command-line order, then by file in the run's order). A run without
// rules leaves both out.
func (run *ruleRun) finish(resp *rxtypes.TraceResponse) {
	if len(run.rules) == 0 {
		return
	}
	resp.Rules = make(map[string]rxtypes.RuleRef, len(run.rules))
	for _, rule := range run.rules {
		resp.Rules[rule.key] = rule.wire()
	}
	// Not slices.Concat, which gives nil for no results: the member is
	// then missing from the document instead of empty.
	resp.RuleResults = []rxtypes.RuleResult{}
	for _, results := range run.results {
		resp.RuleResults = append(resp.RuleResults, results...)
	}
}

// ruleExitCode is the exit code the rules of a printed answer decide: 1
// when a file could not be evaluated (the others were), else 0 when a
// rule matched a file, else 8. An answer without rules is 0.
func ruleExitCode(resp *rxtypes.TraceResponse) int {
	if resp.Rules == nil {
		return ExitSuccess
	}
	code := ExitNoRuleMatch
	for i := range resp.RuleResults {
		if resp.RuleResults[i].Error != nil {
			return ExitGenericError
		}
		if resp.RuleResults[i].Matched {
			code = ExitSuccess
		}
	}
	return code
}

// ruleOutcome ends a run whose answer is printed with the exit code its
// rules decide. Nothing more is written: the answer says which file
// matched or failed.
func ruleOutcome(resp *rxtypes.TraceResponse) error {
	code := ruleExitCode(resp)
	if code == ExitSuccess {
		// Go note: a plain nil, not a nil *ExitError, which as an error
		// value would not compare equal to nil.
		return nil
	}
	outcome := NewExitError(code, errors.New("the rules decided the exit code"))
	outcome.Reported = true
	return outcome
}
