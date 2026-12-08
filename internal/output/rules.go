package output

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/wlame/rx-go/pkg/rxtypes"
)

// RulesFormatOptions are the settings of FormatRulesCLI.
type RulesFormatOptions struct {
	// Colorize colors each rule's name by its level, the paths and the
	// places.
	Colorize bool
	// Times is each bound term's time as its log writes it, in
	// milliseconds read as UTC, of the terms that have one.
	Times map[RuleTermKey]int64
}

// RuleTermKey names one bound term of a trace answer: the rule's key in
// the answer's rules, the file's id and the term's number.
type RuleTermKey struct {
	Rule, File string
	Term       int
}

// FormatRulesCLI renders the rules of a trace answer for a terminal,
// after the matches and the findings: one block per rule, its count line
// and the files worth reading.
//
//	Rule oom-then-disk: 1 of 3 files (1 no, 1 error)
//
//	logs/app.log  yes
//	  1  out-of-memory  line 812         offset 40112  2026-03-02 09:00:05
//	  2  disk-full      lines 1040-1042  offset 51877  2026-03-02 09:41:10
//	logs/notes.txt  error: the file has no timestamps, and the rule compares times
//
// A file that answers no is counted and not listed, as `grep -l` lists
// only the files that match, unless its answer may change (a signature
// reached the cap of kept findings); --json holds every file's answer. A
// trace without rules renders nothing.
func FormatRulesCLI(resp *rxtypes.TraceResponse, opts RulesFormatOptions) string {
	if resp == nil || resp.Rules == nil {
		return ""
	}
	var b strings.Builder
	for _, key := range ruleOrder(resp) {
		var results, listed []*rxtypes.RuleResult
		for i := range resp.RuleResults {
			r := &resp.RuleResults[i]
			if r.Rule != key {
				continue
			}
			results = append(results, r)
			if r.Matched || r.Error != nil || !r.Complete {
				listed = append(listed, r)
			}
		}
		b.WriteString("\n" + ruleCountLine(key, resp.Rules[key], results, opts.Colorize) + "\n")
		if len(listed) > 0 {
			b.WriteString("\n")
		}
		for _, r := range listed {
			writeRuleResult(&b, resp.Files[r.File], r, opts)
		}
	}
	return b.String()
}

// ruleOrder is the keys of the answer's rules in the order their results
// come (the command line's), then those without a result (a run that
// covered no file) by key.
func ruleOrder(resp *rxtypes.TraceResponse) []string {
	var order []string
	seen := map[string]bool{}
	add := func(key string) {
		if !seen[key] {
			seen[key] = true
			order = append(order, key)
		}
	}
	for i := range resp.RuleResults {
		add(resp.RuleResults[i].Rule)
	}
	for _, key := range slices.Sorted(maps.Keys(resp.Rules)) {
		add(key)
	}
	return order
}

// ruleCountLine is "Rule KEY: N of M files (K no, E errors)": N the files
// that matched, M every file evaluated or failed. A condition given
// inline is quoted, so a colon in it (group:memory) is not read as the
// end of the name.
func ruleCountLine(key string, rule rxtypes.RuleRef, results []*rxtypes.RuleResult, colorize bool) string {
	matched, failed := 0, 0
	for _, r := range results {
		switch {
		case r.Error != nil:
			failed++
		case r.Matched:
			matched++
		}
	}
	var extra []string
	if no := len(results) - matched - failed; no > 0 {
		extra = append(extra, strconv.Itoa(no)+" no")
	}
	if failed > 0 {
		extra = append(extra, plural(failed, "error"))
	}
	counts := ""
	if len(extra) > 0 {
		counts = " (" + strings.Join(extra, ", ") + ")"
	}
	name := key
	if rule.ID == nil {
		name = "'" + key + "'"
	}
	level, reset := "", ""
	if colorize && rule.Level != nil {
		level = levelColors[*rule.Level]
	}
	if level != "" {
		reset = ColorReset
	}
	return fmt.Sprintf("Rule %s%s%s: %d of %s%s", level, name, reset, matched, plural(len(results), "file"), counts)
}

// writeRuleResult writes one listed file: its path and answer with the
// notes about it, then the bound terms of a match, one per line.
func writeRuleResult(b *strings.Builder, path string, r *rxtypes.RuleResult, opts RulesFormatOptions) {
	c := palette(opts.Colorize)
	answer := "no"
	switch {
	case r.Error != nil:
		answer = "error: " + r.Error.Message
	case r.Matched:
		answer = "yes"
	}
	fmt.Fprintf(b, "%s%s%s  %s", c.cyan, Printable(path), c.reset, answer)
	if !r.Complete {
		b.WriteString("  (may change: a signature reached the cap of kept findings)")
	}
	if r.UntimedFindings > 0 {
		fmt.Fprintf(b, "  (%s without a time took no part)", plural(r.UntimedFindings, "finding"))
	}
	b.WriteString("\n")
	if len(r.Matches) > 0 {
		writeBoundTerms(b, r, r.Matches[0].Terms, opts.Times, c)
	}
}

// writeBoundTerms writes the terms in columns: the term's number, the
// signature found, its lines, the offset of its first line and, when the
// run read times and the finding has one, the time its log line writes.
func writeBoundTerms(b *strings.Builder, r *rxtypes.RuleResult, terms []rxtypes.RuleTerm, times map[RuleTermKey]int64, c tracePalette) {
	places := make([]string, len(terms))
	var numbers, ids, placeWidth, offsets int
	for i, t := range terms {
		places[i] = termPlace(t)
		numbers = max(numbers, len(strconv.Itoa(t.Term)))
		ids = max(ids, len(t.Signature))
		placeWidth = max(placeWidth, len(places[i]))
		offsets = max(offsets, len(strconv.FormatInt(t.StartOffset, 10)))
	}
	for i, t := range terms {
		// The color goes around the place and the padding after it, so a
		// colored column is as wide as a plain one.
		fmt.Fprintf(b, "  %*d  %-*s  %s%s%s%s  offset ", numbers, t.Term, ids, t.Signature,
			c.yellow, places[i], c.reset, strings.Repeat(" ", placeWidth-len(places[i])))
		written, ok := times[RuleTermKey{Rule: r.Rule, File: r.File, Term: t.Term}]
		if t.TimeMS == nil || !ok {
			fmt.Fprintf(b, "%d\n", t.StartOffset)
			continue
		}
		fmt.Fprintf(b, "%-*d  %s\n", offsets, t.StartOffset, writtenTime(written))
	}
}

// termPlace is "line N", or "lines A-B" for a finding of several lines.
func termPlace(t rxtypes.RuleTerm) string {
	if t.StartLine == t.EndLine {
		return fmt.Sprintf("line %d", t.StartLine)
	}
	return fmt.Sprintf("lines %d-%d", t.StartLine, t.EndLine)
}
