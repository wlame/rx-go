package signatures

import (
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// jobSignatures are two signatures and a group the rules below name. It
// has 17 lines before the line a `rules:` key after it stands on.
const jobSignatures = `groups:
  - name: team
    description: Events of the team.
signatures:
  - id: job-failed
    name: Job failed
    group: team
    description: A job failed.
    tags: [jobs]
    regex: 'job failed'
  - id: job-retried
    name: Job retried
    group: team
    description: A job was retried.
    tags: [jobs]
    regex: 'job retried'
`

// ruleYAML is a rule entry with the four required fields and more lines.
func ruleYAML(id, condition string, more ...string) string {
	out := fmt.Sprintf("  - id: %s\n    name: Rule %s\n    description: The rule %s.\n    condition: %s\n", id, id, id, condition)
	for _, line := range more {
		out += "    " + line + "\n"
	}
	return out
}

// loadRules loads jobSignatures followed by the rule entries, in one
// file, and returns the catalogue and the file's path.
func loadRules(t *testing.T, entries ...string) (*Catalogue, string) {
	t.Helper()
	path := writeSignatureFile(t, t.TempDir(), "team.yml", jobSignatures+"rules:\n"+strings.Join(entries, ""))
	return loadFiles(path), path
}

// errorTexts are the load errors as "line: id: message".
func errorTexts(cat *Catalogue) []string {
	out := []string{}
	for _, e := range cat.Errors() {
		out = append(out, fmt.Sprintf("%d: %s: %s", e.Line, e.ID, e.Message))
	}
	return out
}

// wantErrors fails the test unless the load errors are exactly want.
func wantErrors(t *testing.T, cat *Catalogue, want ...string) {
	t.Helper()
	if got := errorTexts(cat); !slices.Equal(got, append([]string{}, want...)) {
		t.Errorf("load errors\n  %s\nwant\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// ruleIDs are the ids of the loaded rules, in order.
func ruleIDs(cat *Catalogue) []string {
	out := []string{}
	for _, r := range cat.Rules() {
		out = append(out, r.ID)
	}
	return out
}

// A rule loads with its fields, the defaults of those it leaves out, its
// condition in canonical form and the signatures the condition names.
func TestLoadRules_Fields(t *testing.T) {
	cat, path := loadRules(t,
		ruleYAML("fail-then-retry", "'[job-failed, ..5, job-retried]'", "level: high", "tags: [jobs, ops]",
			"links: [https://runbooks.example.com/jobs]", "metadata: {owner: team}"),
		ruleYAML("any-failure", "job-failed"))
	requireNoErrors(t, cat)
	if got := ruleIDs(cat); !slices.Equal(got, []string{"fail-then-retry", "any-failure"}) {
		t.Fatalf("rules %v", got)
	}
	full, _ := cat.LookupRule("fail-then-retry")
	type fields struct {
		name, description, canonical string
		level                        Level
		tags, links, signatures      []string
		metadata                     map[string]string
		needsTimes                   bool
		source                       Source
	}
	of := func(r *Rule) fields {
		return fields{r.Name, r.Description, r.Canonical(), r.Level, r.Tags, r.Links, r.SignatureIDs(), r.Metadata, r.NeedsTimes(), r.Source}
	}
	want := fields{"Rule fail-then-retry", "The rule fail-then-retry.", "SEQUENCE(job-failed, ..5, job-retried)", LevelHigh,
		[]string{"jobs", "ops"}, []string{"https://runbooks.example.com/jobs"}, []string{"job-failed", "job-retried"},
		map[string]string{"owner": "team"}, false, Source{File: path, Line: 18}}
	if got := of(full); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	short, _ := cat.LookupRule("any-failure")
	want = fields{"Rule any-failure", "The rule any-failure.", "job-failed", LevelMedium,
		[]string{}, []string{}, []string{"job-failed"}, map[string]string{}, false, Source{File: path, Line: 26}}
	if got := of(short); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

// A rule may name a group and a tag of the user's, a signature of a later
// file, and the rules keep the order of the files, then of the lines.
func TestLoadRules_OperandsOfEveryFileAndLoadOrder(t *testing.T) {
	dir := t.TempDir()
	a := writeSignatureFile(t, dir, "a.yml", "rules:\n"+ruleYAML("r-b", "late-sig")+ruleYAML("r-a", "'late AND tag:late-tag'"))
	b := writeSignatureFile(t, dir, "b.yml", "groups:\n  - {name: late, description: Late.}\n"+
		"rules:\n"+ruleYAML("r-c", "late-sig")+
		"signatures:\n  - {id: late-sig, name: Late, group: late, description: Late., tags: [late-tag], regex: late}\n")
	cat := loadFiles(a, b)
	requireNoErrors(t, cat)
	if got := ruleIDs(cat); !slices.Equal(got, []string{"r-b", "r-a", "r-c"}) {
		t.Errorf("rules %v", got)
	}
	r, _ := cat.LookupRule("r-a")
	if got := r.SignatureIDs(); !slices.Equal(got, []string{"late-sig"}) {
		t.Errorf("signatures %v", got)
	}
}

// A file with rules only, an empty list and an empty key load; a
// catalogue without rules has none.
func TestLoadRules_EmptyLists(t *testing.T) {
	dir := t.TempDir()
	cat := loadFiles(writeSignatureFile(t, dir, "a.yml", "rules: []\n"), writeSignatureFile(t, dir, "b.yml", "rules:\n"))
	requireNoErrors(t, cat)
	if _, ok := cat.LookupRule("anything"); ok || len(cat.Rules()) != 0 {
		t.Errorf("rules %v", ruleIDs(cat))
	}
	requireNoErrors(t, loadFiles(writeSignatureFile(t, dir, "c.yml", "rules:\n"+ruleYAML("only", "blank-run"))))
}

// Every fault of an entry refuses that rule with the fault's line, and
// the good rule beside it loads.
func TestLoadRules_RefusedEntries(t *testing.T) {
	const required = "  - id: r\n    name: R\n    description: D.\n    condition: job-failed\n"
	const unknownField = `unknown field %q of a rule: a rule has id, name, description, condition, level, tags, links, metadata and examples`
	reserved := `is reserved: all, default, and, or, not, of, sequence, within, count, one, by, start and end are words of selections and rule conditions`
	cases := []struct {
		label, entry string
		want         []string
	}{
		{"a group", required + "    group: team\n", []string{"5: r: " + fmt.Sprintf(unknownField, "group")}},
		{"a default", required + "    default: false\n", []string{"5: r: " + fmt.Sprintf(unknownField, "default")}},
		{"a redact", required + "    redact: true\n", []string{"5: r: " + fmt.Sprintf(unknownField, "redact")}},
		{"keywords", required + "    keywords: [job]\n", []string{"5: r: " + fmt.Sprintf(unknownField, "keywords")}},
		{"a field twice", "  - id: r\n    name: R\n    name: S\n    description: D.\n    condition: job-failed\n", []string{`3: r: "name" is given twice`}},
		{"no id", "  - name: R\n    description: D.\n    condition: job-failed\n", []string{`1: : "id" is missing`}},
		{"an id alone", "  - id: r\n", []string{`1: r: "name" is missing`, `1: r: "description" is missing`, `1: r: "condition" is missing`}},
		{"a bad id", "  - id: Bad_Id\n    name: R\n    description: D.\n    condition: job-failed\n",
			[]string{`1: Bad_Id: id "Bad_Id" is not kebab-case (lower-case letters and digits joined by single dashes)`}},
		{"a reserved id", "  - id: within\n    name: R\n    description: D.\n    condition: job-failed\n", []string{`1: within: id "within" ` + reserved}},
		{"an empty id", "  - id: ''\n    name: R\n    description: D.\n    condition: job-failed\n", []string{"1: : id is empty"}},
		{"a bad level", required + "    level: urgent\n", []string{`5: r: level "urgent" is not one of info, low, medium, high, critical`}},
		{"two bad tags", required + "    tags: [Ok, one]\n", []string{
			`5: r: tag "Ok" is not kebab-case (lower-case letters and digits joined by single dashes)`, `5: r: tag "one" ` + reserved}},
		{"two bad links", required + "    links: [ftp://a, b]\n", []string{
			`5: r: link "ftp://a" is not an http or https URL`, `5: r: link "b" is not an http or https URL`}},
		{"a metadata list", required + "    metadata: [x]\n", []string{"5: r: metadata must be a mapping of fields"}},
		{"an examples key", required + "    examples: {maybe: [x]}\n", []string{`5: r: unknown field "maybe" of examples: examples has match and no_match`}},
		{"an examples text", required + "    examples: x\n", []string{"5: r: examples must be a mapping of fields"}},
		{"an empty condition", "  - id: r\n    name: R\n    description: D.\n    condition: ''\n", []string{"4: r: condition is empty"}},
		{"a null condition", "  - id: r\n    name: R\n    description: D.\n    condition:\n", []string{"4: r: condition must be text"}},
		{"a list", "  - id: r\n    name: R\n    description: D.\n    condition: [job-failed, ..1h, job-retried]\n",
			[]string{"4: r: condition is a list in YAML: put it in quotes, or write SEQUENCE(...)"}},
		{"a mapping", "  - id: r\n    name: R\n    description: D.\n    condition: {job-failed, job-retried, 1h}\n",
			[]string{"4: r: condition is a mapping in YAML: put it in quotes, or write WITHIN(...)"}},
		{"a cut condition", "  - id: r\n    name: R\n    description: D.\n    condition: 'job-failed AND job-retried AND'\n",
			[]string{"4: r: condition: expected a name, NOT, a bracket or a function, found the end of the condition (column 31)"}},
		{"a pure negation", "  - id: r\n    name: R\n    description: D.\n    condition: 'job-failed OR NOT job-retried'\n",
			[]string{"4: r: condition: the condition is true for a file with no findings at all: put NOT beside a term that must be found, as in a AND NOT b (column 15)"}},
		{"several lines", "  - id: r\n    name: R\n    description: D.\n    condition: |\n      job-failed AND\n      job-faild\n",
			[]string{`4: r: condition: unknown signature, group or tag "job-faild"; close names: job-failed (line 2, column 1 of the condition)`}},
		{"not a mapping", "  - [r]\n", []string{"1: : a rule must be a mapping of fields"}},
		{"every fault at once", "  - id: r\n    shade: red\n    level: urgent\n    condition: 'a b'\n", []string{
			"1: r: \"name\" is missing", "1: r: \"description\" is missing", "2: r: " + fmt.Sprintf(unknownField, "shade"),
			`3: r: level "urgent" is not one of info, low, medium, high, critical`,
			"4: r: condition: b: write AND or OR between two terms (column 3)"}},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			cat, _ := loadRules(t, tc.entry, ruleYAML("good", "job-failed"))
			want := make([]string, len(tc.want))
			for i, w := range tc.want {
				want[i] = shiftLine(t, w, 17)
			}
			wantErrors(t, cat, want...)
			if got := ruleIDs(cat); !slices.Equal(got, []string{"good"}) {
				t.Errorf("rules %v, want the good one", got)
			}
		})
	}
}

// shiftLine adds by to the line number text starts with.
func shiftLine(t *testing.T, text string, by int) string {
	t.Helper()
	var line int
	if _, err := fmt.Sscanf(text, "%d:", &line); err != nil {
		t.Fatal(err)
	}
	_, rest, _ := strings.Cut(text, ":")
	return fmt.Sprintf("%d:%s", line+by, rest)
}

// An operand that names an unknown, disabled or refused signature refuses
// the rule with the reason a selection gives, and so does the id of a
// rule.
func TestLoadRules_OperandsThatNameNoSignature(t *testing.T) {
	path := writeSignatureFile(t, t.TempDir(), "team.yml", jobSignatures+`  - id: broken-sig
    name: Broken
    group: team
    description: Broken.
    regex: '('
disable: [blank-run]
rules:
`+ruleYAML("loads", "job-failed")+ruleYAML("unknown", "job-faild")+ruleYAML("disabled", "blank-run")+
		ruleYAML("refused", "broken-sig")+ruleYAML("names-a-rule", "loads"))
	cat := loadFiles(path)
	wantErrors(t, cat,
		"21: broken-sig: regex: error parsing regexp: missing closing ): `(`",
		`31: unknown: condition: unknown signature, group or tag "job-faild"; close names: job-failed (column 1)`,
		"35: disabled: condition: signature blank-run is disabled by "+path+":22 (column 1)",
		"39: refused: condition: signature broken-sig was not loaded; "+path+":21: broken-sig: regex: error parsing regexp: missing closing ): `(` (column 1)",
		`43: names-a-rule: condition: "loads" is a rule, not a signature, group or tag; write --rule=loads (column 1)`)
	if got := ruleIDs(cat); !slices.Equal(got, []string{"loads"}) {
		t.Errorf("rules %v", got)
	}
	if got := cat.RefusedRule("unknown"); len(got) != 1 || got[0].Line != 31 {
		t.Errorf("RefusedRule(unknown) = %v", got)
	}
	if got := cat.RefusedRule("loads"); len(got) != 0 {
		t.Errorf("RefusedRule(loads) = %v for a loaded rule", got)
	}
}

// Rules and signatures share one namespace: a rule whose id an earlier
// signature holds is refused, whether that signature is the user's, a
// built-in or a disabled built-in.
func TestLoadRules_IDOfAnEarlierSignature(t *testing.T) {
	path := writeSignatureFile(t, t.TempDir(), "team.yml", jobSignatures+"disable: [blank-run]\nrules:\n"+
		ruleYAML("job-failed", "job-retried")+ruleYAML("aws-access-key", "job-retried")+ruleYAML("blank-run", "job-retried"))
	cat := loadFiles(path)
	const suffix = ": rules and signatures share one namespace"
	wantErrors(t, cat,
		"19: job-failed: id job-failed is the id of a signature (defined at "+path+":5)"+suffix,
		"23: aws-access-key: id aws-access-key is the id of a signature (a built-in)"+suffix,
		"27: blank-run: id blank-run is the id of a signature (a built-in)"+suffix)
	if len(cat.Rules()) != 0 {
		t.Errorf("rules %v", ruleIDs(cat))
	}
	mustLookup(t, cat, "job-failed")
}

// Of a rule and a signature with one id the later is refused: the one of
// the later file, and in one file the one on the later line, whatever the
// order of the two keys.
func TestLoadRules_TheLaterOfARuleAndASignatureIsRefused(t *testing.T) {
	const signature = "signatures:\n  - {id: shared-id, name: S, group: severity, description: D., regex: x}\n"
	rule := "rules:\n" + ruleYAML("shared-id", "blank-run")
	dir := t.TempDir()
	a := writeSignatureFile(t, dir, "a.yml", rule)
	b := writeSignatureFile(t, dir, "b.yml", signature)
	one := writeSignatureFile(t, dir, "one.yml", rule+signature)
	for _, tc := range []struct {
		paths []string
		want  string
	}{
		{[]string{a, b}, "2: shared-id: id shared-id is the id of a rule (defined at " + a + ":2): rules and signatures share one namespace"},
		{[]string{b, a}, "2: shared-id: id shared-id is the id of a signature (defined at " + b + ":2): rules and signatures share one namespace"},
		{[]string{one}, "7: shared-id: id shared-id is the id of a rule (defined at " + one + ":2): rules and signatures share one namespace"},
	} {
		wantErrors(t, loadFiles(tc.paths...), tc.want)
	}
}

// A rule id given twice is an error of the later definition, and the
// first keeps running.
func TestLoadRules_DuplicateID(t *testing.T) {
	cat, path := loadRules(t, ruleYAML("twice", "job-failed"), ruleYAML("twice", "job-retried"))
	wantErrors(t, cat, "22: twice: duplicate id: twice is defined already at "+path+":18")
	r, ok := cat.LookupRule("twice")
	if !ok || r.Canonical() != "job-failed" || len(cat.RefusedRule("twice")) != 0 {
		t.Errorf("the first definition: %v, refused %v", r, cat.RefusedRule("twice"))
	}
}

// A refused definition holds no id, so a later one with the id loads.
func TestLoadRules_ARefusedRuleHoldsNoID(t *testing.T) {
	cat, _ := loadRules(t, ruleYAML("again", "'job-failed AND'"), ruleYAML("again", "job-failed"))
	if r, ok := cat.LookupRule("again"); !ok || r.Source.Line != 22 || len(cat.RefusedRule("again")) != 0 {
		t.Errorf("rules %v, errors %v", ruleIDs(cat), errorTexts(cat))
	}
}

// A condition over 4,096 bytes refuses the whole file, and one of 4,096
// does not.
func TestLoadRules_ConditionOverTheLimitRefusesTheFile(t *testing.T) {
	atLimit := "job-failed" + strings.Repeat(" ", 4096-len("job-failed OR job-failed")) + " OR job-failed"
	cat, _ := loadRules(t, ruleYAML("long", "'"+atLimit+"'"))
	requireNoErrors(t, cat)
	cat, _ = loadRules(t, ruleYAML("good", "job-failed"), ruleYAML("long", "' "+atLimit+"'"))
	wantErrors(t, cat, "25: : condition: the condition is 4097 bytes, over the limit of 4096 bytes; the whole file is refused")
	if _, ok := cat.Lookup("job-failed"); ok || len(cat.Rules()) != 0 {
		t.Error("a definition of the refused file loaded")
	}
}

// More than 1,000 rules: the file that passes the limit is refused, at its
// first rule past it, and a later file that fits loads.
func TestLoadRules_TooManyRules(t *testing.T) {
	dir := t.TempDir()
	many := func(prefix string, n int) string {
		var b strings.Builder
		b.WriteString("rules:\n")
		for i := range n {
			b.WriteString(ruleYAML(fmt.Sprintf("%s-%d", prefix, i), "blank-run"))
		}
		return writeSignatureFile(t, dir, prefix+".yml", b.String())
	}
	cat := loadFiles(many("a", 999), many("b", 2), many("c", 1))
	wantErrors(t, cat, "6: : more than 1000 rules: this file brings the count to 1001; the whole file is refused")
	if got := cat.Errors()[0].File; got != filepath.Join(dir, "b.yml") {
		t.Errorf("the error is of %s", got)
	}
	if _, ok := cat.LookupRule("b-0"); ok || len(cat.Rules()) != 1000 {
		t.Errorf("%d rules, b-0 loaded: %v", len(cat.Rules()), ok)
	}
}

// The refusals of an unknown key and of a top level that is not a mapping
// list the four keys.
func TestLoadRules_TopLevelKeysInRefusals(t *testing.T) {
	dir := t.TempDir()
	wantErrors(t, loadFiles(writeSignatureFile(t, dir, "a.yml", "rule: []\n")),
		`1: : unknown top-level key "rule": a signature file holds signatures, rules, disable and groups; the whole file is refused`)
	wantErrors(t, loadFiles(writeSignatureFile(t, dir, "b.yml", "- rules\n")),
		"1: : the top level must be a mapping of signatures, rules, disable and groups; the whole file is refused")
	wantErrors(t, loadFiles(writeSignatureFile(t, dir, "c.yml", "rules: {id: r}\n")), "1: : rules must be a list; the whole file is refused")
}

// A built-in file may hold no rule.
func TestParseFile_ABuiltinFileHoldsNoRule(t *testing.T) {
	_, refusal := parseFile("builtin/x.yml", []byte("rules:\n"+ruleYAML("r", "blank-run")), true)
	if refusal == nil || refusal.Message != "a built-in file cannot define rules; the whole file is refused" {
		t.Errorf("refusal %v", refusal)
	}
}

// An inline condition compiles and resolves against the catalogue; each
// of the two can refuse it.
func TestCompileCondition(t *testing.T) {
	cat, _ := loadRules(t)
	c, resolved, err := cat.CompileCondition("{job-failed, team, 50}")
	if err != nil {
		t.Fatal(err)
	}
	if c.Canonical() != "WITHIN(job-failed, team, ..50)" || !slices.Equal(resolved.SignatureIDs, []string{"job-failed", "job-retried"}) {
		t.Errorf("%s over %v", c, resolved.SignatureIDs)
	}
	for _, text := range []string{"job-faild", "NOT job-failed", "job-failed AND"} {
		if _, _, err := cat.CompileCondition(text); err == nil {
			t.Errorf("%q compiled", text)
		}
	}
}

// A selection word that is a rule's id is refused with the flag that runs
// a rule, and no close names; a signature, group or tag of the name wins.
func TestResolve_TheIDOfARule(t *testing.T) {
	cat, _ := loadRules(t, ruleYAML("failed-twice", "COUNT(job-failed, 2)"), ruleYAML("jobs", "job-failed"))
	requireNoErrors(t, cat)
	const want = `"failed-twice" is a rule, not a signature, group or tag; write --rule=failed-twice`
	if _, err := cat.Resolve("job-failed,Failed-Twice", TimesWanted); err == nil || err.Error() != want {
		t.Errorf("got %v\nwant %s", err, want)
	}
	if got, err := cat.Resolve("jobs", TimesWanted); err != nil || len(got) != 2 {
		t.Errorf("the tag jobs: %v, %v", got, err)
	}
}
