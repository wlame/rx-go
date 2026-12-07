package output

import (
	"strings"
	"testing"

	"github.com/wlame/rx-go/pkg/rxtypes"
)

// A match with a time prints it after its pattern, as plain text under
// color too; one without a time, or of a search without times, prints the
// line it always did.
func TestFormatTrace_PrintsAMatchsTimeAfterItsPattern(t *testing.T) {
	// The instant 09:00:05 of a line that writes the clock 10:00:05.
	ms, written := int64(1_768_467_605_000), int64(1_768_471_205_000)
	times := []rxtypes.MatchTime{{Asked: true, MS: &ms, Written: &written}, {Asked: true}, {}}
	resp := &rxtypes.TraceResponse{Files: map[string]string{"f1": "app.log"}, Patterns: map[string]string{"p1": "ERROR"}}
	for i, at := range times {
		resp.Matches = append(resp.Matches, rxtypes.Match{Pattern: "p1", File: "f1", Offset: int64(i), AbsoluteLineNumber: i + 1, TimeMS: at})
	}
	const want = "  app.log:1:0 [ERROR]  2026-01-15 10:00:05\n  app.log:2:1 [ERROR]\n  app.log:3:2 [ERROR]\n"
	for _, colorize := range []bool{false, true} {
		got := FormatTraceCLI(resp, TraceFormatOptions{Colorize: colorize})
		if !strings.HasSuffix(withoutColor(got), want) {
			t.Errorf("colorize %v:\n%s\nwant it to end with\n%s", colorize, got, want)
		}
		if colorize && !strings.Contains(got, ColorReset+"  2026-01-15 10:00:05\n") {
			t.Errorf("the time is colored: %q", got)
		}
	}
}
