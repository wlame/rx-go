package clicommand

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/wlame/rx-go/internal/config"
	"github.com/wlame/rx-go/internal/findings"
	"github.com/wlame/rx-go/internal/output"
	"github.com/wlame/rx-go/internal/samples"
	"github.com/wlame/rx-go/internal/signatures"
	"github.com/wlame/rx-go/internal/sigscan"
	"github.com/wlame/rx-go/internal/trace"
	"github.com/wlame/rx-go/internal/webapi"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// signaturesFlag is the flag of `rx trace` that scans the files for
// signatures as well.
const signaturesFlag = "signatures"

// defaultSelection is what a bare --signatures selects: the default
// set.
const defaultSelection = "default"

// bindSignaturesFlag declares --signatures[=LIST] on cmd, bound to
// selection.
//
// Go note: NoOptDefVal is the value pflag gives a flag written without
// `=value`. So `--signatures` alone reads "default", `--signatures=a,b`
// reads "a,b", and `--signatures a,b` reads "default" followed by the
// positional "a,b": the list needs `=`, as for every long flag of rx.
// `rx logs trace` shares the other trace flags and not this one: log
// chains are not scanned for signatures.
func bindSignaturesFlag(cmd *cobra.Command, selection *string) {
	cmd.Flags().StringVar(selection, signaturesFlag, "",
		"Scan the files for signatures too: ids, groups, tags, all, default, -word to remove "+
			"(--signatures=traceback,sql); a bare --signatures is the default set. "+
			"With it every positional is a path and a pattern goes with -e")
	cmd.Flags().Lookup(signaturesFlag).NoOptDefVal = defaultSelection
}

// signatureSelection is the loaded catalogue, the signatures a
// --signatures value selected from it and the rules of --rule.
type signatureSelection struct {
	// expr is the selection as written, "default" for a bare flag, and
	// sigs what it selects. Both are empty without --signatures: a run
	// with rules only shows no findings.
	expr    string
	catalog *signatures.Catalogue
	sigs    []*signatures.Signature
	// rules are the rules of --rule, in command-line order.
	rules []*runRule
	// readTimes says whether the run reads times: it was asked to, or a
	// rule compares them.
	readTimes bool
}

// order is the ids of the selection in catalogue order; nil for no
// selection.
func (s *signatureSelection) order() []string {
	if s == nil {
		return nil
	}
	ids := make([]string, len(s.sigs))
	for i, sig := range s.sigs {
		ids[i] = sig.ID
	}
	return ids
}

// loadSignatureSelection loads the signatures (built-ins and the user's
// files, every example checked by the scan engine, as `rx signatures`
// loads them) and resolves expr. An empty expr is the default set, as
// a bare flag is. A selection that names an unknown or refused
// signature is a usage error (exit 2) with the selection's message: the
// word, the close names, the load errors. times says whether the run
// wants the times of its findings, which decides what the word default
// names.
func loadSignatureSelection(expr string, times signatures.Times) (*signatureSelection, error) {
	return resolveSelection(loadSearchCatalogue(), expr, times)
}

// loadSearchCatalogue loads the signatures and rules a scan of files
// runs, every example checked.
func loadSearchCatalogue() *signatures.Catalogue {
	return signatures.Load(signatures.LoadOptions{Examples: sigscan.Examples})
}

// loadTraceSelection loads the catalogue, compiles the rules of --rule
// and resolves the selection of --signatures, or returns nil for a run
// with neither flag. The rules come first: one that compares times makes
// the run read them, and that decides what the word default selects.
func loadTraceSelection(p traceParams) (*signatureSelection, error) {
	if !p.scansSignatures() {
		return nil, nil
	}
	cat := loadSearchCatalogue()
	compiled, err := compileRules(cat, p.rules)
	if err != nil {
		return nil, err
	}
	readTimes := p.readTimes || slices.ContainsFunc(compiled, func(r *runRule) bool { return r.condition.NeedsTimes() })
	sel := &signatureSelection{catalog: cat}
	if p.signatures != nil {
		if sel, err = resolveSelection(cat, *p.signatures, findingTimes(readTimes)); err != nil {
			return nil, err
		}
	}
	sel.rules, sel.readTimes = compiled, readTimes
	return sel, nil
}

// resolveSelection is loadSignatureSelection over a loaded catalogue.
func resolveSelection(cat *signatures.Catalogue, expr string, times signatures.Times) (*signatureSelection, error) {
	if expr == "" {
		expr = defaultSelection
	}
	sigs, err := cat.Resolve(expr, times)
	if err != nil {
		var selErr *signatures.SelectionError
		if errors.As(err, &selErr) {
			return nil, exitWithError(os.Stderr, ExitUsageError, "--signatures=%s: %s", expr, selErr.Error())
		}
		return nil, exitWithError(os.Stderr, ExitUsageError, "--signatures=%s: %s", expr, err.Error())
	}
	return &signatureSelection{expr: expr, catalog: cat, sigs: sigs}, nil
}

// signatureTrace is one `rx trace --signatures` run after its paths
// were checked.
type signatureTrace struct {
	// paths are the paths as the engine sees them, and patterns the
	// patterns (none is allowed).
	paths, patterns []string
	opts            trace.Options
	params          traceParams
	selection       *signatureSelection
	// spooled lists the temporary file piped stdin was copied to, as it
	// appears in paths (never cached).
	spooled []string
}

// runSignatureTrace runs a trace with signatures (findings.Search): the
// search of the patterns over the paths (none when there is no
// pattern), then a scan of every file the search covered for the
// selection, through the findings cache, and the answer's cli_command.
//
// Every setting reaches the scan and the cache through their options:
// RX_WORKERS, RX_SIGNATURES_LINE_BYTES, RX_FINDINGS_MAX_PER_SIGNATURE,
// RX_TIMESTAMP_LOOKBACK_KB and RX_LOG_TZ (findingsScanOptions),
// RX_MAX_LINE_TEXT_BYTES, RX_FINDINGS_TEXT_MAX_BYTES and
// RX_MAX_SIGNATURE_SCANS here, the masking mode (--mask-secrets, else
// RX_MASK_SECRETS) and whether times are read (--time, else RX_TIME).
// --no-cache also skips the findings
// cache, --no-index the line index the text reads may use,
// --max-results caps the matches only, and the context window
// (-B, -A, --context) adds lines around each finding too.
//
// The rules of --rule are evaluated on each file right after its scan,
// which covers their signatures beside the selection; the answer's rules
// and rule_results hold what they gave.
func runSignatureTrace(ctx context.Context, engine *trace.Engine, run signatureTrace) (*rxtypes.TraceResponse, answerMarks, error) {
	findings.SetMaxScans(config.MaxSignatureScans())
	sel := run.selection
	opts := signatureTraceOptions(run.params)
	ruled := newRuleRun(sel.rules, opts.IndexLoader)
	resp, marks, err := findings.SearchWithMarks(ctx, engine, findings.SearchRequest{
		Paths: run.paths, Patterns: run.patterns, Search: run.opts, Spooled: run.spooled,
		Catalogue: sel.catalog, Selection: sel.sigs, Findings: opts,
		Scanned: ruleSignatures(sel.catalog, sel.rules), Observer: ruled,
	})
	if err != nil {
		return nil, answerMarks{}, err
	}
	ruled.finish(resp)
	cli := webapi.BuildCLICommand("trace", signatureCLIParams(run))
	resp.CLICommand = &cli
	return resp, answerMarks{findings: marks, ruleTimes: ruled.times}, nil
}

// answerMarks is what the human output shows beside the members of an
// answer with signatures or rules.
type answerMarks struct {
	findings output.FindingMarks
	// ruleTimes is each bound term's time as its log writes it.
	ruleTimes map[output.RuleTermKey]int64
}

// signatureTraceOptions reads the settings of the findings of a trace
// from the environment (webapi.FindingsOptionsFromEnv) and the flags.
// With masking on, every loaded redacting signature masks every excerpt
// and line, the selected ones and the others alike; internal/findings
// picks that set from the catalogue (the flag only says the mode).
func signatureTraceOptions(p traceParams) findings.TraceOptions {
	opts := webapi.FindingsOptionsFromEnv()
	opts.Scan.NoCache = p.noCache
	opts.Scan.MaskSecrets = p.maskSecrets
	opts.Scan.Times = findingTimes(p.readTimes)
	opts.IndexLoader = samples.StoredIndex
	if p.noIndex {
		opts.IndexLoader = samples.NoIndex
	}
	opts.Before = resolveBefore(p)
	opts.After = resolveAfter(p)
	return opts
}

// signatureCLIParams are the values the equivalent command of a trace
// with signatures is written from (cli_command): the paths (piped stdin
// as "-"), the patterns with --regexp, the context window as the run
// resolved it, the flags the user gave, and the selection spelled out
// (a bare flag as --signatures=default), --mask-secrets when the run
// masks, whether the flag or RX_MASK_SECRETS turned it on, each rule by
// its id or in canonical form, and --time when the run read times,
// because of the flag, of RX_TIME or of a rule, so the command gives the
// same answer. A generated request id and the
// RX_HOOK_* fallbacks are left out, as the HTTP API leaves them out.
func signatureCLIParams(run signatureTrace) map[string]any {
	p := run.params
	ruleValues := make([]string, len(run.selection.rules))
	for i, rule := range run.selection.rules {
		ruleValues[i] = rule.key
	}
	paths := make([]string, len(run.paths))
	for i, path := range run.paths {
		paths[i] = path
		if slices.Contains(run.spooled, path) {
			paths[i] = "-"
		}
	}
	before, after := resolveBefore(p), resolveAfter(p)
	return map[string]any{
		"path":             paths,
		"regexp":           run.patterns,
		"matching_flags":   p.matchingFlagNames,
		"max_results":      run.opts.MaxResults,
		"before_context":   &before,
		"after_context":    &after,
		"no_cache":         p.noCache,
		"no_index":         p.noIndex,
		"no_recursive":     p.noRecursive,
		"request_id":       p.requestID,
		"hook_on_file":     p.hookOnFile,
		"hook_on_match":    p.hookOnMatch,
		"hook_on_complete": p.hookOnComplete,
		"signatures":       run.selection.expr,
		"mask_secrets":     p.maskSecrets,
		"rule":             ruleValues,
		"time":             p.readTimes,
	}
}

// selectionHint is the line printed under a path-not-found error when
// the missing path is a word the catalogue would take as a selection
// (an id, a group, a tag, all, default, or a comma list of them): the
// user most likely wrote `--signatures WORD`, which reads as a bare
// --signatures (the default set) followed by the path WORD, since the
// flag needs its value joined with "=". "" when the word is no
// selection, so a misspelled path gets no hint.
func selectionHint(cat *signatures.Catalogue, word string) string {
	if cat == nil || word == "" {
		return ""
	}
	// Only whether the word is a selection matters here, and that does
	// not depend on the run's choice of times.
	if _, err := cat.Resolve(word, signatures.TimesWanted); err != nil {
		return ""
	}
	return fmt.Sprintf("Hint: %s is a signature selection, not a path; write --signatures=%s", word, word)
}
