package rxtypes

import (
	"encoding/json"
	"strings"
	"testing"
)

// A trace without rules has neither member, so its answer is as it was
// before rules existed; a trace with rules has both, an empty list of
// results included.
func TestTraceResponse_RuleMembers(t *testing.T) {
	encode := func(resp TraceResponse) string {
		t.Helper()
		raw, err := json.Marshal(resp)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	without := encode(TraceResponse{})
	if strings.Contains(without, `"rules"`) || strings.Contains(without, `"rule_results"`) {
		t.Errorf("without rules: %s", without)
	}
	id, level, name := "oom-then-disk", "high", "Out of memory, then a full disk"
	with := encode(TraceResponse{
		Rules: map[string]RuleRef{
			id:          {ID: &id, Condition: "SEQUENCE(group:memory, disk-full)", Signatures: []string{"out-of-memory", "disk-full"}, Level: &level, Name: &name},
			"disk-full": {Condition: "disk-full", Signatures: []string{"disk-full"}},
		},
		RuleResults: []RuleResult{},
	})
	const want = `"rules":{"disk-full":{"id":null,"condition":"disk-full","signatures":["disk-full"],"needs_times":false,"level":null,"name":null},` +
		`"oom-then-disk":{"id":"oom-then-disk","condition":"SEQUENCE(group:memory, disk-full)","signatures":["out-of-memory","disk-full"],` +
		`"needs_times":false,"level":"high","name":"Out of memory, then a full disk"}},"rule_results":[]}`
	if !strings.HasSuffix(with, want) {
		t.Errorf("got  %s\nwant it to end with\n%s", with, want)
	}
}

// Every member of a result is present: null for an error that did not
// happen and for a term without a time.
func TestRuleResult_EveryMemberIsPresent(t *testing.T) {
	for want, result := range map[string]RuleResult{
		`{"rule":"r","file":"f1","matched":true,"complete":true,"untimed_findings":0,"matches":[{"terms":[{"term":1,"operand":"group:memory",` +
			`"signature":"out-of-memory","start_line":3,"end_line":4,"start_offset":40,"end_offset":90,"time_ms":null}]}],"error":null}`: {
			Rule: "r", File: "f1", Matched: true, Complete: true,
			Matches: []RuleMatch{{Terms: []RuleTerm{{Term: 1, Operand: "group:memory", Signature: "out-of-memory",
				StartLine: 3, EndLine: 4, StartOffset: 40, EndOffset: 90}}}},
		},
		`{"rule":"r","file":"f2","matched":false,"complete":true,"untimed_findings":0,"matches":[],"error":{"code":"no_timestamps","message":"none"}}`: {
			Rule: "r", File: "f2", Complete: true, Matches: []RuleMatch{}, Error: &RuleFileError{Code: "no_timestamps", Message: "none"},
		},
	} {
		raw, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != want {
			t.Errorf("got  %s\nwant %s", raw, want)
		}
	}
}
