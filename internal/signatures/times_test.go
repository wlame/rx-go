package signatures

import (
	"slices"
	"testing"
)

// everyLineBuiltins are the built-ins on the four measures that read
// every line's timestamp.
var everyLineBuiltins = []string{"log-burst", "time-backwards", "time-gap", "unprefixed-run"}

// timesCatalogue loads the built-ins, a user signature on a measure that
// needs every line's time, one on a measure that does not, and a regex.
func timesCatalogue(t *testing.T) *Catalogue {
	t.Helper()
	cat := loadFiles(writeSignatureFile(t, t.TempDir(), "times.yml", `signatures:
  - id: my-gaps
    name: My gaps
    group: time
    description: D.
    measure: {name: time-gap, min_gap: 5m}
  - id: my-long
    name: My long lines
    group: structure
    description: D.
    measure: {name: long-line}
  - id: my-errors
    name: My errors
    group: severity
    description: D.
    regex: 'ERROR'
`))
	requireNoErrors(t, cat)
	return cat
}

// The built-ins that need every line's time are the four on the time
// measures; a user signature on such a measure needs it too.
func TestNeedsEveryLineTime_IsTrueForTheFourTimeMeasures(t *testing.T) {
	var needing []string
	for _, s := range timesCatalogue(t).Signatures() {
		if s.NeedsEveryLineTime() {
			needing = append(needing, s.ID)
		}
	}
	slices.Sort(needing)
	want := append(slices.Clone(everyLineBuiltins), "my-gaps")
	slices.Sort(want)
	if !slices.Equal(needing, want) {
		t.Errorf("need every line's time: %v, want %v", needing, want)
	}
}

// resolvedIDs are the ids a selection resolves to in a run with the
// given choice of times.
func resolvedIDs(t *testing.T, cat *Catalogue, expr string, times Times) []string {
	t.Helper()
	sigs, err := cat.Resolve(expr, times)
	if err != nil {
		t.Fatalf("%q: %v", expr, err)
	}
	return ids(sigs)
}

// Without times, the word default, an empty selection and a default set
// changed by other words leave out exactly the signatures that need
// every line's time, the built-in ones and the user's; with times they
// select the whole default set.
func TestResolve_DefaultWithoutTimesLeavesOutTheEveryLineSignatures(t *testing.T) {
	cat := timesCatalogue(t)
	everyLine := append(slices.Clone(everyLineBuiltins), "my-gaps")
	whole := ids(cat.DefaultSet())
	for _, id := range everyLine {
		if !slices.Contains(whole, id) {
			t.Fatalf("%s is not in the default set; the case tests nothing", id)
		}
	}
	reduced := slices.DeleteFunc(slices.Clone(whole), func(id string) bool { return slices.Contains(everyLine, id) })
	for _, expr := range []string{"default", "", " , ", "DEFAULT"} {
		if got := resolvedIDs(t, cat, expr, TimesNotWanted); !slices.Equal(got, reduced) {
			t.Errorf("%q without times gives %v, want %v", expr, got, reduced)
		}
		if got := resolvedIDs(t, cat, expr, TimesWanted); !slices.Equal(got, whole) {
			t.Errorf("%q with times gives %v, want %v", expr, got, whole)
		}
	}
	without := func(list []string, id string) []string {
		return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s == id })
	}
	if got, want := resolvedIDs(t, cat, "default,-my-errors", TimesNotWanted), without(reduced, "my-errors"); !slices.Equal(got, want) {
		t.Errorf("default,-my-errors without times gives %v, want %v", got, want)
	}
	// -default takes away the run's default set: without times, what
	// needs every line's time stays, since default does not name it.
	if got := resolvedIDs(t, cat, "time,-default", TimesNotWanted); !slices.Equal(got, []string{"log-burst", "time-gap", "time-backwards", "my-gaps"}) {
		t.Errorf("time,-default without times gives %v", got)
	}
}

// Without times, a word that names a signature needing every line's time
// selects it: its id, its group, a tag, all, and an id added to default.
func TestResolve_AWordThatNamesAnEveryLineSignatureKeepsItWithoutTimes(t *testing.T) {
	cat := timesCatalogue(t)
	inTimeGroup := []string{"log-burst", "time-gap", "time-backwards", "my-gaps"}
	cases := []struct {
		expr string
		want []string
	}{
		{"time-gap", []string{"time-gap"}},
		{"my-gaps", []string{"my-gaps"}},
		{"time", inTimeGroup},
		{"group:time", inTimeGroup},
		{"tag:gap", []string{"time-gap"}},
		{"timestamps", []string{"unprefixed-run"}},
		{"default,time-gap", []string{"time-gap"}},
		{"all", append(slices.Clone(everyLineBuiltins), "my-gaps")},
	}
	for _, tc := range cases {
		got := resolvedIDs(t, cat, tc.expr, TimesNotWanted)
		for _, id := range tc.want {
			if !slices.Contains(got, id) {
				t.Errorf("%q without times gives %v, want %s in it", tc.expr, got, id)
			}
		}
		// A selection without the word default is the same either way.
		if tc.expr != "default,time-gap" && !slices.Equal(got, resolvedIDs(t, cat, tc.expr, TimesWanted)) {
			t.Errorf("%q gives another set with times", tc.expr)
		}
	}
}
