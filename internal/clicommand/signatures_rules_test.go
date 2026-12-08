package clicommand

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/signatures"
	"github.com/wlame/rx-go/internal/sigscan"
)

// Two invented signatures of a user group, and two rules over them: one
// that loads and one whose example it does not match.
const (
	teamSignatures = `groups:
  - name: team
    description: Events of the team.
signatures:
  - id: job-failed
    name: Job failed
    group: team
    description: A job failed.
    regex: 'job failed'
  - id: job-retried
    name: Job retried
    group: team
    description: A job was retried.
    regex: 'job retried'
`
	goodRule = `rules:
  - id: fail-then-retry
    name: A failed job, then a retry
    description: A retry within 5 lines after a failed job.
    level: high
    tags: [jobs-rule]
    condition: '[job-failed, ..5, job-retried]'
    examples:
      match: ["job failed\njob retried"]
      no_match: ['job failed']
`
	brokenRule = `  - id: broken-example
    name: Broken example
    description: Its example does not satisfy it.
    condition: job-failed AND job-retried
    examples:
      match: ['job failed only']
`
)

// teamFile writes body as team.yml in a new directory and returns its
// path.
func teamFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "team.yml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// runWithRules runs `rx signatures ARGS` as the binary does, every
// example run by the scan engine, with path as the search path. It returns
// the standard output and the error.
func runWithRules(t *testing.T, path string, args ...string) (string, error) {
	t.Helper()
	t.Setenv("RX_SIGNATURES_PATH", path)
	var out strings.Builder
	cmd := NewSignaturesCommand(&out, sigscan.Examples)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

// mustRun is runWithRules for a command that must succeed.
func mustRun(t *testing.T, path string, args ...string) string {
	t.Helper()
	out, err := runWithRules(t, path, args...)
	if err != nil {
		t.Fatalf("rx signatures %v: %v\n%s", args, err, out)
	}
	return out
}

// rulesSection is the part of a listing from the blank line before
// "Rules (" to the line before the next blank one, "" without it.
func rulesSection(listing string) string {
	_, rest, found := strings.Cut(listing, "\nRules (")
	if !found {
		return ""
	}
	body, _, _ := strings.Cut(rest, "\n\n")
	return "\nRules (" + body + "\n"
}

// The listing has a section with a row per loaded rule, its columns
// padded, between the groups and the errors. A condition of more than 60
// characters is cut to 60, the last 3 of them dots.
func TestSignaturesList_Rules(t *testing.T) {
	path := teamFile(t, teamSignatures+goodRule+brokenRule+
		"  - {id: long, name: N, description: D., condition: job-failed OR job-retried OR job-failed OR job-retried OR job-failed}\n")
	out := mustRun(t, path)
	want := "\nRules (2)\n" +
		"  fail-then-retry  high    " + path + ":16  SEQUENCE(job-failed, ..5, job-retried)\n" +
		"  long             medium  " + path + ":31  job-failed OR job-retried OR job-failed OR job-retried OR...\n"
	if got := rulesSection(out); got != want {
		t.Errorf("section\n%s\nwant\n%s", got, want)
	}
	team, rules, errs := strings.Index(out, "team  2 signatures"), strings.Index(out, "\nRules (2)\n"), strings.Index(out, "\nErrors (1)\n")
	if team < 0 || team > rules || rules > errs {
		t.Errorf("the group at %d, the rules at %d, the errors at %d:\n%s", team, rules, errs, out)
	}
	if want := "  " + path + ":29: broken-example: examples: match example 1 is not matched\n"; !strings.Contains(out, want) {
		t.Errorf("the listing lacks %q:\n%s", want, out)
	}
}

// cutCondition keeps 60 characters as they are and cuts one more,
// counting characters, not bytes.
func TestCutCondition(t *testing.T) {
	sixty := strings.Repeat("é", 60)
	if got := cutCondition(sixty); got != sixty {
		t.Errorf("60 characters became %q", got)
	}
	if got, want := cutCondition(sixty+"é"), strings.Repeat("é", 57)+"..."; got != want {
		t.Errorf("61 characters became %q, want %q", got, want)
	}
}

// A listing without rules has no section; with one, it differs by the
// section alone.
func TestSignaturesList_WithoutRulesIsAsBefore(t *testing.T) {
	plainFile, ruledFile := teamFile(t, teamSignatures), teamFile(t, teamSignatures+goodRule)
	plain, ruled := mustRun(t, plainFile), mustRun(t, ruledFile)
	if strings.Contains(plain, "Rules (") {
		t.Errorf("a Rules section without a rule:\n%s", plain)
	}
	section := rulesSection(ruled)
	if section == "" {
		t.Fatalf("no Rules section:\n%s", ruled)
	}
	without := strings.ReplaceAll(strings.Replace(ruled, section, "", 1), ruledFile, "FILE")
	if want := strings.ReplaceAll(plain, plainFile, "FILE"); without != want {
		t.Errorf("without its section the listing is\n%s\nwant\n%s", without, want)
	}
}

// --tag keeps the rules with the tag and takes a tag only a rule has;
// --group keeps none. --json narrows its rules in the same way, and an
// unknown tag is refused, a rule's tag among its close names.
func TestSignaturesList_FilterRules(t *testing.T) {
	path := teamFile(t, teamSignatures+goodRule)
	for _, tc := range []struct {
		filter string
		want   int
	}{{"--tag=jobs-rule", 1}, {"--tag=disk", 0}, {"--group=team", 0}} {
		if got := rulesSection(mustRun(t, path, tc.filter)) != ""; got != (tc.want > 0) {
			t.Errorf("%s: a Rules section: %v", tc.filter, got)
		}
		var doc struct{ Rules []map[string]any }
		if err := json.Unmarshal([]byte(mustRun(t, path, tc.filter, "--json")), &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Rules == nil || len(doc.Rules) != tc.want {
			t.Errorf("%s --json: rules %v, want %d", tc.filter, doc.Rules, tc.want)
		}
	}
	_, err := runWithRules(t, path, "--tag=jobs-rulz")
	if want := `unknown tag "jobs-rulz"; close names: jobs-rule`; exitCode(err) != ExitUsageError || err.Error() != want {
		t.Errorf("exit %d, %v, want %s", exitCode(err), err, want)
	}
}

// show of a rule prints comment lines and its definition, which loads
// again into the same rule.
func TestSignaturesShow_Rule(t *testing.T) {
	path := teamFile(t, teamSignatures+goodRule)
	out := mustRun(t, path, "show", "fail-then-retry")
	want := "# source: " + path + `:16
# signatures: job-failed, job-retried
# needs times: no
# examples: 1 match, 1 no_match, all pass
id: fail-then-retry
name: A failed job, then a retry
description: A retry within 5 lines after a failed job.
level: high
tags: [jobs-rule]
links: []
metadata: {}
condition: SEQUENCE(job-failed, ..5, job-retried)
examples:
  match:
    - |-
      job failed
      job retried
  no_match:
    - job failed
`
	if out != want {
		t.Errorf("show prints\n%s\nwant\n%s", out, want)
	}
	// As an entry of a `rules:` list: the first line after "- ", the
	// others under it.
	entry := "rules:\n  - " + strings.ReplaceAll(strings.TrimSuffix(out, "\n"), "\n", "\n    ") + "\n"
	again := teamFile(t, teamSignatures+entry)
	first := signatures.Load(signatures.LoadOptions{Paths: []string{path}, Examples: sigscan.Examples})
	second := signatures.Load(signatures.LoadOptions{Paths: []string{again}, Examples: sigscan.Examples})
	if errs := second.Errors(); len(errs) > 0 {
		t.Fatalf("the printed definition does not load: %v\n%s", errs, entry)
	}
	a, _ := first.LookupRule("fail-then-retry")
	b, _ := second.LookupRule("fail-then-retry")
	same := a.Name == b.Name && a.Description == b.Description && a.Level == b.Level && slices.Equal(a.Tags, b.Tags) &&
		a.Canonical() == b.Canonical() && reflect.DeepEqual(a.Examples, b.Examples)
	if !same {
		t.Errorf("loaded again: %+v, want %+v", b, a)
	}
}

// show of a rule that compares times says so; a rule without examples and
// a build without the examples check are named too.
func TestSignaturesShow_RuleHeader(t *testing.T) {
	path := teamFile(t, teamSignatures+"rules:\n  - {id: timed, name: N, description: D., condition: 'WITHIN(job-failed, job-retried, 1h)'}\n")
	out := mustRun(t, path, "show", "timed")
	for _, want := range []string{
		"\n# needs times: yes (a file without timestamps cannot be evaluated)\n", "\n# examples: none\n",
		"\ncondition: WITHIN(job-failed, job-retried, ..1h)\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	t.Setenv("RX_SIGNATURES_PATH", path)
	var unchecked strings.Builder
	cmd := NewSignaturesCommand(&unchecked, nil)
	cmd.SetArgs([]string{"show", "timed"})
	if err := cmd.Execute(); err != nil || !strings.Contains(unchecked.String(), "\n# examples: not checked in this build\n") {
		t.Errorf("without a checker (%v):\n%s", err, unchecked.String())
	}
}

// show of a refused rule is a usage error with its load errors, and an
// unknown id has the ids of rules among its close names.
func TestSignaturesShow_RefusedRuleAndCloseNames(t *testing.T) {
	path := teamFile(t, teamSignatures+goodRule+brokenRule)
	for id, want := range map[string]string{
		"broken-example":  "rule broken-example was not loaded: " + path + ":29: broken-example: examples: match example 1 is not matched",
		"fail-then-retyr": `unknown signature "fail-then-retyr"; close names: fail-then-retry`,
	} {
		_, err := runWithRules(t, path, "show", id)
		if exitCode(err) != ExitUsageError || err.Error() != want {
			t.Errorf("show %s: exit %d, %v\nwant %s", id, exitCode(err), err, want)
		}
	}
}

// show --json of a rule is the document `rx signatures --json` lists.
func TestSignaturesShow_RuleJSON(t *testing.T) {
	path := teamFile(t, teamSignatures+goodRule)
	var one map[string]any
	if err := json.Unmarshal([]byte(mustRun(t, path, "show", "fail-then-retry", "--json")), &one); err != nil {
		t.Fatal(err)
	}
	var all struct{ Rules []map[string]any }
	if err := json.Unmarshal([]byte(mustRun(t, path, "--json")), &all); err != nil {
		t.Fatal(err)
	}
	if len(all.Rules) != 1 || !reflect.DeepEqual(one, all.Rules[0]) || one["condition"] != "SEQUENCE(job-failed, ..5, job-retried)" {
		t.Errorf("show --json %v\nlisted %v", one, all.Rules)
	}
}

// check counts the loaded rules, names a refused one with its file and
// line, and exits 1.
func TestSignaturesCheck_Rules(t *testing.T) {
	path := teamFile(t, teamSignatures+goodRule+brokenRule)
	out, err := runWithRules(t, path, "check", path)
	want := path + ":29: broken-example: error: examples: match example 1 is not matched\n" +
		"examples: checked\n1 file, 2 signatures, 1 rule: 1 error, 0 warnings\n"
	if exitCode(err) != ExitGenericError || out != want {
		t.Errorf("exit %d\n%s\nwant\n%s", exitCode(err), out, want)
	}
	clean := teamFile(t, teamSignatures)
	if out := mustRun(t, clean, "check", clean); out != "examples: checked\n1 file, 2 signatures, 0 rules: 0 errors, 0 warnings\n" {
		t.Errorf("without rules:\n%s", out)
	}
}

// The template ends with a rule over its own signatures: the printed file
// loads with no error, and the rule's examples pass.
func TestSignaturesTemplate_Rule(t *testing.T) {
	printed := mustRun(t, "", "template")
	path := teamFile(t, printed)
	out := mustRun(t, path, "check", path)
	if !strings.HasSuffix(out, "examples: checked\n1 file, 4 signatures, 1 rule: 0 errors, 0 warnings\n") {
		t.Errorf("check of the template:\n%s", out)
	}
	shown := mustRun(t, path, "show", "my-declines-then-retries")
	if !strings.Contains(shown, "# signatures: my-payment-declined, my-retry-storm\n# needs times: no\n# examples: 1 match, 1 no_match, all pass\n") {
		t.Errorf("show of the template's rule:\n%s", shown)
	}
}
