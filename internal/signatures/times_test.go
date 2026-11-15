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
