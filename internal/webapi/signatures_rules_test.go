package webapi

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/wlame/rx-go/internal/signatures"
	"github.com/wlame/rx-go/internal/sigscan"
)

// rulesFile is an invented user file: two signatures, a rule over them
// that loads, and one whose example it does not match.
const rulesFile = `signatures:
  - {id: job-failed, name: F, group: severity, description: D., regex: 'job failed'}
  - {id: job-retried, name: R, group: severity, description: D., regex: 'job retried'}
rules:
  - id: fail-then-retry
    name: A failed job, then a retry
    description: A retry within an hour after a failed job.
    level: high
    tags: [jobs]
    condition: '[job-failed, ..1h, job-retried]'
    examples:
      match: ["2026-03-02T10:00:00Z job failed\n2026-03-02T10:20:00Z job retried"]
  - id: broken-example
    name: Broken example
    description: Its example does not satisfy it.
    condition: job-failed AND job-retried
    examples:
      match: ['job failed only']
`

// loadRulesFile loads the built-ins and rulesFile as `rx serve` does, and
// returns the catalogue and the file's path.
func loadRulesFile(t *testing.T) (*signatures.Catalogue, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "team.yml")
	if err := os.WriteFile(path, []byte(rulesFile), 0o600); err != nil {
		t.Fatal(err)
	}
	return signatures.Load(signatures.LoadOptions{Paths: []string{path}, Examples: sigscan.Examples}), path
}

// GET /v1/signatures lists every loaded rule with every field, and the
// error that refused the other.
func TestSignaturesRoute_ListsTheRules(t *testing.T) {
	cat, path := loadRulesFile(t)
	f := newFindingsFixture(t, func(c *Config) { c.Signatures = cat })
	status, raw := f.call(t, http.MethodGet, "/v1/signatures", nil, nil)
	if status != http.StatusOK {
		t.Fatalf("status %d %s", status, raw)
	}
	var got struct{ Rules, Errors []map[string]any }
	decode(t, raw, &got)
	line := func(n int) map[string]any { return map[string]any{"file": path, "line": float64(n)} }
	want := []map[string]any{{
		"id": "fail-then-retry", "name": "A failed job, then a retry",
		"description": "A retry within an hour after a failed job.",
		"level":       "high", "tags": []any{"jobs"}, "links": []any{}, "metadata": map[string]any{},
		"condition": "SEQUENCE(job-failed, ..1h, job-retried)", "signatures": []any{"job-failed", "job-retried"},
		"needs_times": true, "source": line(5),
		"examples": map[string]any{
			"match":    []any{"2026-03-02T10:00:00Z job failed\n2026-03-02T10:20:00Z job retried"},
			"no_match": []any{},
		},
	}}
	if !reflect.DeepEqual(got.Rules, want) {
		t.Errorf("rules\n%v\nwant\n%v", got.Rules, want)
	}
	refused := line(17)
	refused["id"], refused["message"] = "broken-example", "examples: match example 1 is not matched"
	if !reflect.DeepEqual(got.Errors, []map[string]any{refused}) {
		t.Errorf("errors %v, want %v", got.Errors, refused)
	}
}

// Without a rule the list is there and empty, never null.
func TestSignaturesView_WithoutRules(t *testing.T) {
	cat := signatures.Load(signatures.LoadOptions{Paths: []string{}})
	raw, err := json.Marshal(SignaturesView(cat, nil, ListedRules(cat, "", ""), ""))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	decode(t, raw, &got)
	if string(got["rules"]) != "[]" {
		t.Errorf("rules %s, want []", got["rules"])
	}
}

// The filters: a group lists no rule, a tag the rules that have it.
func TestListedRules_Filters(t *testing.T) {
	cat, _ := loadRulesFile(t)
	for _, tc := range []struct {
		group, tag string
		want       int
	}{{"", "", 1}, {"severity", "", 0}, {"", "jobs", 1}, {"", "other", 0}, {"severity", "jobs", 0}} {
		if got := ListedRules(cat, tc.group, tc.tag); len(got) != tc.want {
			t.Errorf("group %q tag %q: %d rules, want %d", tc.group, tc.tag, len(got), tc.want)
		}
	}
}

// A selection of a request that names a rule is refused with the flag
// that runs rules.
func TestFindingsRoute_ARuleIsNoSelectionWord(t *testing.T) {
	cat, _ := loadRulesFile(t)
	f := newFindingsFixture(t, func(c *Config) { c.Signatures = cat })
	for _, route := range []string{"/v1/findings", "/v1/trace"} {
		query := map[string][]string{"path": {f.log}, "signatures": {"fail-then-retry"}}
		status, raw := f.call(t, http.MethodGet, route, query, nil)
		var got struct{ Detail string }
		decode(t, raw, &got)
		const want = `signatures="fail-then-retry": "fail-then-retry" is a rule, not a signature, group or tag; write --rule=fail-then-retry`
		if status != http.StatusBadRequest || got.Detail != want {
			t.Errorf("%s: status %d, detail %q", route, status, got.Detail)
		}
	}
}
