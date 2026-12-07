package signatures

import (
	"slices"
	"strings"
	"testing"
)

// conditionWords are the words of rule conditions, which a name may not
// be.
var conditionWords = []string{
	"and", "or", "not", "of", "sequence", "within", "count", "one", "by", "start", "end",
}

// The refusal of a reserved word lists every one of them.
func TestNameProblem_RefusesEverySelectionAndConditionWord(t *testing.T) {
	const reason = "is reserved: all, default, and, or, not, of, sequence, within, count, one, by, start and end are words of selections and rule conditions"
	for _, word := range append([]string{"all", "default"}, conditionWords...) {
		if got := nameProblem(word); got != reason {
			t.Errorf("nameProblem(%q) = %q, want %q", word, got, reason)
		}
	}
	// A name that only holds a reserved word as a part is free.
	for _, name := range []string{"count-of-errors", "end-of-day", "start-up"} {
		if got := nameProblem(name); got != "" {
			t.Errorf("nameProblem(%q) = %q, want none", name, got)
		}
	}
}

// A condition word as an id, a tag or a group name refuses that
// signature or group entry, at its line, and the rest of the file loads.
func TestLoad_RefusesAConditionWordAsIDTagAndGroup(t *testing.T) {
	const invented = "    name: Invented\n    group: severity\n    description: Invented.\n    regex: 'x'\n"
	body := "groups:\n  - {name: sequence, description: Invented.}\nsignatures:\n" +
		"  - id: within\n" + invented +
		"  - id: tagged\n" + invented + "    tags: [end]\n" +
		"  - id: end-of-day\n" + invented
	path := writeSignatureFile(t, t.TempDir(), "words.yml", body)
	cat := loadFiles(path)

	mustLookup(t, cat, "end-of-day")
	for _, id := range []string{"within", "tagged"} {
		if _, ok := cat.Lookup(id); ok {
			t.Errorf("signature %s loaded", id)
		}
	}
	if cat.hasGroup("sequence") {
		t.Error("the group sequence was declared")
	}
	var got []string
	for _, e := range errorsOf(cat, path) {
		start, _, _ := strings.Cut(e.Message, ": ")
		got = append(got, start)
	}
	want := []string{`group name "sequence" is reserved`, `id "within" is reserved`, `tag "end" is reserved`}
	if !slices.Equal(got, want) {
		t.Errorf("errors start %q, want %q", got, want)
	}
}

// No built-in is refused by the reserved words, and none uses one.
func TestBuiltins_UseNoReservedWord(t *testing.T) {
	cat := loadFiles()
	names := cat.allNames()[2:] // without the words all and default themselves
	if len(names) < 100 {
		t.Fatalf("%d names: the built-ins did not load", len(names))
	}
	for _, name := range names {
		if slices.Contains(reservedWords, name) {
			t.Errorf("a built-in uses the reserved word %q", name)
		}
	}
}
