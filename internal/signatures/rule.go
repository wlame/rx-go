package signatures

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/wlame/rx-go/internal/rules"
)

// maxRules is the most rules all user files may hold together. The file
// that passes it is refused whole.
const maxRules = 1000

// Rule is one loaded rule: a condition over the findings of several
// signatures, declared under `rules:` in a user file, with its defaults
// applied, its condition checked and its operands resolved against the
// catalogue. There are no built-in rules.
//
//	rules:
//	  - id: oom-then-disk
//	    name: Out of memory, then a full disk
//	    description: The disk fills within an hour of an out-of-memory kill.
//	    level: high
//	    condition: SEQUENCE(out-of-memory, ..1h, disk-full)
//
// A Rule is never changed after Load returns it, so it may be shared
// between goroutines.
type Rule struct {
	// ID is the kebab-case id. Rules and signatures share one namespace.
	ID, Name, Description string
	Level                 Level
	Tags, Links           []string
	Metadata              map[string]string
	// Condition is the condition, parsed and checked.
	Condition *rules.Condition
	// Resolved are the signatures each operand of the condition names.
	Resolved *rules.Resolved
	// Examples are texts the rule must match and must not match.
	Examples Examples
	Source   Source

	// conditionText is the condition as the file writes it, and
	// conditionLine the line of its value: an error of the condition
	// names its place by them.
	conditionText string
	conditionLine int
	// examplesLine is where a failing example is reported: the line of
	// the `examples` key, or of the rule without one.
	examplesLine int
}

// Canonical is the condition in canonical form: words and round
// brackets.
func (r *Rule) Canonical() string {
	return r.Condition.Canonical()
}

// SignatureIDs are the ids of every signature the condition names, in
// catalogue order: what a scan for the rule must run.
func (r *Rule) SignatureIDs() []string {
	return slices.Clone(r.Resolved.SignatureIDs)
}

// NeedsTimes reports whether the condition compares times: its findings
// then need their times, and a file without timestamps cannot be
// evaluated.
func (r *Rule) NeedsTimes() bool {
	return r.Condition.NeedsTimes()
}

// ruleEntry is one item of a file's `rules:` list: the rule it declares,
// not resolved yet, or the errors that refused it.
type ruleEntry struct {
	rule *Rule // nil when refused
	id   string
	line int
	errs []LoadError
}

// parseRules reads the `rules:` list. A problem of one item refuses that
// item only; a limit refuses the file. A built-in file holds no rule.
func parseRules(fd *fileDef, value *yaml.Node) *fieldError {
	if isNull(value) {
		return nil
	}
	items, err := sequenceItems(value, "rules")
	if err != nil {
		return err
	}
	if fd.builtin && len(items) > 0 {
		return newFieldError(value, "a built-in file cannot define rules")
	}
	for _, item := range items {
		e, fatal := parseRule(fd.name, item)
		if fatal != nil {
			return fatal
		}
		fd.rules = append(fd.rules, e)
	}
	return nil
}

// ruleParser gathers one rule while its fields are read.
type ruleParser struct {
	entryParser
	rule *Rule
}

// ruleFields are the keys a rule mapping may hold, each with the function
// that reads its value, in the order the refusal of an unknown key names
// them. A list rather than a map keeps that order.
var ruleFields = []struct {
	name     string
	required bool
	read     func(p *ruleParser, f pair)
}{
	{"id", true, readRuleID},
	{"name", true, func(p *ruleParser, f pair) { p.rule.Name = p.text(f, nonEmptyText) }},
	{"description", true, func(p *ruleParser, f pair) { p.rule.Description = p.text(f, nonEmptyText) }},
	{"condition", true, readCondition},
	{"level", false, func(p *ruleParser, f pair) { p.level(f, &p.rule.Level) }},
	{"tags", false, func(p *ruleParser, f pair) { p.tags(f, &p.rule.Tags) }},
	{"links", false, func(p *ruleParser, f pair) { p.links(f, &p.rule.Links) }},
	{"metadata", false, func(p *ruleParser, f pair) { p.metadata(f, &p.rule.Metadata) }},
	{"examples", false, readRuleExamples},
}

// parseRule reads one item of `rules:` as parseSignature reads a
// signature. The operands of its condition are resolved later, once every
// file is read, so a rule may name a signature of any file.
func parseRule(file string, n *yaml.Node) (ruleEntry, *fieldError) {
	e := ruleEntry{line: n.Line}
	pairs, err := mappingPairs(n, "a rule")
	if err != nil {
		e.id = findID(n)
		e.errs = []LoadError{{File: file, Line: err.line, ID: e.id, Message: err.msg}}
		return e, nil
	}
	p := &ruleParser{rule: &Rule{
		Level: LevelMedium, Tags: []string{}, Links: []string{}, Metadata: map[string]string{},
		Examples: Examples{Match: []string{}, NoMatch: []string{}},
		Source:   Source{File: file, Line: n.Line}, examplesLine: n.Line,
	}}
	given := map[string]bool{}
	for _, f := range pairs {
		given[f.key] = true
		p.readField(f)
	}
	for _, field := range ruleFields {
		if field.required && !given[field.name] {
			p.fail(newFieldError(n, "%q is missing", field.name))
		}
	}
	if p.fatal != nil {
		return e, p.fatal
	}
	e.id = p.rule.ID
	if len(p.errs) > 0 {
		e.errs = p.loadErrors(file, e.id)
		return e, nil
	}
	e.rule = p.rule
	return e, nil
}

// readField reads one field of the rule with its reader.
func (p *ruleParser) readField(f pair) {
	names := make([]string, len(ruleFields))
	for i, field := range ruleFields {
		if field.name == f.key {
			field.read(p, f)
			return
		}
		names[i] = field.name
	}
	last := len(names) - 1
	p.fail(newFieldError(f.keyAt, "unknown field %q of a rule: a rule has %s and %s", f.key,
		strings.Join(names[:last], ", "), names[last]))
}

// readRuleID reads the id: a valid name that is not a reserved word, as a
// signature's.
func readRuleID(p *ruleParser, f pair) {
	p.rule.ID = p.text(f, nonEmptyText)
	if problem := nameProblem(p.rule.ID); p.rule.ID != "" && problem != "" {
		p.fail(newFieldError(f.value, "id %q %s", p.rule.ID, problem))
	}
}

// readRuleExamples reads the examples, as a signature's.
func readRuleExamples(p *ruleParser, f pair) {
	p.rule.examplesLine = f.keyAt.Line
	p.exampleTexts(f, &p.rule.Examples)
}

// unquotedConditions are the YAML shapes a condition in its short form
// has when it is not quoted, with what the refusal says: `[a, ..1h, b]`
// is a YAML list and `{a, b, 1h}` a YAML mapping.
var unquotedConditions = map[yaml.Kind]string{
	yaml.SequenceNode: "condition is a list in YAML: put it in quotes, or write SEQUENCE(...)",
	yaml.MappingNode:  "condition is a mapping in YAML: put it in quotes, or write WITHIN(...)",
}

// readCondition reads the condition: a YAML string of at most
// rules.MaxConditionBytes that compiles. A longer one refuses the whole
// file, as a regex over its limit does.
func readCondition(p *ruleParser, f pair) {
	p.rule.conditionLine = f.value.Line
	if refusal, unquoted := unquotedConditions[resolve(f.value).Kind]; unquoted {
		p.fail(newFieldError(f.value, "%s", refusal))
		return
	}
	text := p.text(f, nonEmptyText)
	if text == "" {
		return
	}
	if len(text) > rules.MaxConditionBytes {
		p.fail(&fieldError{line: f.value.Line, wholeFile: true, msg: fmt.Sprintf(
			"condition: the condition is %d bytes, over the limit of %d bytes", len(text), rules.MaxConditionBytes)})
		return
	}
	condition, err := rules.Compile(text)
	if err != nil {
		p.fail(newFieldError(f.value, "%s", conditionProblem(err, text)))
		return
	}
	p.rule.Condition, p.rule.conditionText = condition, text
}

// conditionProblem is the one-line message of a condition that does not
// compile or resolve: the reason and the column it points at, with the
// line inside the condition when the condition has several.
func conditionProblem(err error, text string) string {
	// Go note: errors.As looks through err for a *rules.Error, the only
	// kind that knows its place, and sets at to it.
	var at *rules.Error
	if !errors.As(err, &at) {
		return "condition: " + err.Error()
	}
	line, column := at.Position(text)
	place := fmt.Sprintf("column %d", column)
	if strings.Contains(text, "\n") {
		place = fmt.Sprintf("line %d, column %d of the condition", line, column)
	}
	return fmt.Sprintf("condition: %s (%s)", err, place)
}

// Rules returns the loaded rules in load order: user files in
// search-path order, then line.
func (c *Catalogue) Rules() []*Rule {
	return slices.Clone(c.rules)
}

// LookupRule returns the loaded rule with the given id.
func (c *Catalogue) LookupRule(id string) (*Rule, bool) {
	r, ok := c.rulesByID[id]
	return r, ok
}

// RefusedRule returns the errors that refused every definition of the
// rule id, when no loaded rule has that id; nil otherwise.
func (c *Catalogue) RefusedRule(id string) []LoadError {
	return slices.Clone(c.refusedRules[id])
}

// CompileCondition compiles text as a condition and resolves its operands
// against the catalogue: what a rule given on the command line needs
// before any file is read. The error is a *rules.Error; its Render points
// at the fault in text.
func (c *Catalogue) CompileCondition(text string) (*rules.Condition, *rules.Resolved, error) {
	condition, err := rules.Compile(text)
	if err != nil {
		return nil, nil, err
	}
	resolved, err := c.ResolveCondition(condition)
	if err != nil {
		return nil, nil, err
	}
	return condition, resolved, nil
}
