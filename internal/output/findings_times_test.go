package output

import (
	"slices"
	"strings"
	"testing"
)

// A finding with a time prints it after its group and level, as the log
// writes its wall clock, the milliseconds only when they are not zero; a
// finding without one prints the line it always did, and a time the
// answer does not carry (time_ms null) is not printed. The time is plain
// text under color too.
func TestFormatFindings_PrintsAFindingsTimeAfterItsLevel(t *testing.T) {
	resp := findingsAnswer()
	answered := int64(1)
	resp.Findings[0].TimeMS, resp.Findings[1].TimeMS = &answered, &answered
	marks := FindingMarks{FileTimes: map[FindingKey]int64{
		// 2026-03-02 09:00:01 and 09:00:07.250, as written.
		KeyOf(&resp.Findings[0]): 1_772_442_001_000,
		KeyOf(&resp.Findings[1]): 1_772_442_007_250,
		// The third finding's time is not in the answer.
		KeyOf(&resp.Findings[2]): 1_772_442_009_000,
	}}
	want := []string{
		"app.log:2  error-line  severity · medium  2026-03-02 09:00:01",
		"app.log:4-6  python-traceback  traceback · high  2026-03-02 09:00:07.250",
		"app.log:9  error-line  severity · medium",
	}
	for _, colorize := range []bool{false, true} {
		got := FormatFindingsCLI(resp, FindingsFormatOptions{
			Order: []string{"python-traceback", "error-line"}, Colorize: colorize, Marks: marks,
		})
		var places []string
		for line := range strings.Lines(got) {
			if !strings.Contains(line, " · ") {
				continue
			}
			line = strings.TrimSuffix(line, "\n")
			if colorize && strings.Contains(line, "  2026-") && !strings.Contains(line, ColorReset+"  2026-") {
				t.Errorf("the time is colored: %q", line)
			}
			places = append(places, withoutColor(line))
		}
		if !slices.Equal(places, want) {
			t.Errorf("colorize %v: place lines\n%s\nwant\n%s", colorize, strings.Join(places, "\n"), strings.Join(want, "\n"))
		}
	}
}

// withoutColor is text without its color sequences (ESC [ … m).
func withoutColor(text string) string {
	var b strings.Builder
	for {
		before, rest, found := strings.Cut(text, "\x1b[")
		b.WriteString(before)
		if !found {
			return b.String()
		}
		_, text, _ = strings.Cut(rest, "m")
	}
}
