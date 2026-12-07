package signatures

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/rules"
)

// conditionFile is an invented user file: a group of two signatures that
// share a tag, a refused signature (an unknown field), and the built-in
// disk-full switched off (its tag disk is its own).
const conditionFile = `disable: [disk-full]
groups:
  - {name: team, description: Invented for the tests.}
signatures:
  - id: team-alpha
    name: Invented
    group: team
    description: Invented for the tests.
    regex: 'alpha token \d+'
    tags: [team-tag]
  - id: team-beta
    name: Invented
    group: team
    description: Invented for the tests.
    regex: 'beta token \d+'
    tags: [team-tag]
  - id: team-broken
    name: Invented
    group: team
    description: Invented for the tests.
    regex: x
    shade: red
`

// mustCompile is a condition that must compile.
func mustCompile(t *testing.T, text string) *rules.Condition {
	t.Helper()
	c, err := rules.Compile(text)
	if err != nil {
		t.Fatalf("%q: %v", text, err)
	}
	return c
}

// Each operand names its signatures as a word of a selection does, with
// its term's number; the ids of the whole condition are in catalogue
// order, once each.
func TestResolveCondition_NamesSignaturesInCatalogueOrder(t *testing.T) {
	cat := loadFiles(writeSignatureFile(t, t.TempDir(), "team.yml", conditionFile))
	c := mustCompile(t, "[team-beta, ..5, out-of-memory] AND 1 OF ((group:team OR tag:team-tag)) AND team")
	got, err := cat.ResolveCondition(c)
	if err != nil {
		t.Fatal(err)
	}
	type named struct {
		term int
		word string
		ids  []string
	}
	var operands []named
	for _, o := range got.Operands {
		operands = append(operands, named{o.Term, o.Operand.Word(), o.SignatureIDs})
	}
	both := []string{"team-alpha", "team-beta"}
	want := []named{
		{1, "team-beta", []string{"team-beta"}},
		{2, "out-of-memory", []string{"out-of-memory"}},
		{3, "group:team", both},
		{3, "tag:team-tag", both},
		{4, "team", both},
	}
	if !reflect.DeepEqual(operands, want) {
		t.Errorf("operands %v, want %v", operands, want)
	}
	var inOrder []string
	for _, s := range cat.Signatures() {
		switch s.ID {
		case "team-alpha", "team-beta", "out-of-memory":
			inOrder = append(inOrder, s.ID)
		}
	}
	if !reflect.DeepEqual(got.SignatureIDs, inOrder) {
		t.Errorf("signatures %v, want %v", got.SignatureIDs, inOrder)
	}
}

// An operand that names no active signature is an error at its place,
// with the sentence a selection gives; the first one in written order
// is reported.
func TestResolveCondition_RefusesAnOperandThatNamesNothing(t *testing.T) {
	cat := loadFiles(writeSignatureFile(t, t.TempDir(), "team.yml", conditionFile))
	for _, tc := range []struct{ text, word, message string }{
		{"out-of-memory AND team-alpah AND nothing-here", "team-alpah",
			`unknown signature, group or tag "team-alpah"; close names: team-alpha`},
		{"out-of-memory AND tag:nothing-here", "tag:nothing-here", `unknown tag "nothing-here"`},
		{"out-of-memory AND group:tem", "group:tem", `unknown group "tem"; close names: team`},
		{"[out-of-memory, disk-full]", "disk-full", "signature disk-full is disabled by "},
		{"out-of-memory OR team-broken", "team-broken", "signature team-broken was not loaded; "},
		{"out-of-memory OR Tag:Disk", "Tag:Disk", "tag:disk names no active signature"},
	} {
		_, err := cat.ResolveCondition(mustCompile(t, tc.text))
		var fault *rules.Error
		var selection *SelectionError
		if !errors.As(err, &fault) || !errors.As(err, &selection) {
			t.Errorf("%q: error %v, want a *rules.Error of a *SelectionError", tc.text, err)
			continue
		}
		if !strings.HasPrefix(fault.Error(), tc.message) {
			t.Errorf("%q: %q, want %q", tc.text, fault.Error(), tc.message)
		}
		if at := tc.text[fault.At.Start:fault.At.End]; at != tc.word {
			t.Errorf("%q: the error points at %q, want %q", tc.text, at, tc.word)
		}
	}
}
