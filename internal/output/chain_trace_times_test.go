package output

import (
	"slices"
	"strings"
	"testing"

	"github.com/wlame/rx-go/pkg/rxtypes"
)

// A match with a time prints it between its place (and its pattern, when
// there are several) and the colon, as plain text under color too; one
// without a time, or whose clock is not known, prints the row of a search
// without times.
func TestFormatChainTraceCLI_PrintsAMatchsTimeAfterItsPlace(t *testing.T) {
	// The instant 09:00:05.250 of a line that writes the clock 10:00:05.250.
	ms, written := int64(1_768_467_605_250), int64(1_768_471_205_250)
	c1 := "c1"
	resp := &rxtypes.ChainTraceResponse{
		Patterns: map[string]string{"p1": "caused"},
		Files:    map[string]string{"f1": "/var/log/app.log.1", "f2": "/var/log/notes.txt"},
		Chains:   map[string]rxtypes.ChainRef{"c1": {Path: "/var/log/app.log", Name: "app.log", Parts: []string{"f1"}}},
	}
	for _, at := range []rxtypes.MatchTime{{Asked: true, MS: &ms, Written: &written}, {Asked: true}, {Asked: true, MS: &ms}, {}} {
		m := chainMatch("f1", 1, "caused by", &c1, 9)
		m.TimeMS = at
		resp.Matches = append(resp.Matches, m)
	}
	alone := chainMatch("f2", 3, "caused alone", nil, -1)
	alone.TimeMS = resp.Matches[0].TimeMS
	resp.Matches = append(resp.Matches, alone)

	const place, clock = "  /var/log/app.log:9 (app.log.1:1)", "  2026-01-15 10:00:05.250"
	want := []string{place + clock + ": caused by", place + ": caused by", place + ": caused by", place + ": caused by",
		"  /var/log/notes.txt:3" + clock + ": caused alone"}
	if got := matchRows(FormatChainTraceCLI(resp, TraceFormatOptions{})); !slices.Equal(got, want) {
		t.Errorf("rows %q\nwant %q", got, want)
	}
	resp.Patterns["p2"] = "by"
	colored := FormatChainTraceCLI(resp, TraceFormatOptions{Colorize: true})
	if got := matchRows(withoutColor(colored)); got[0] != place+" [caused]"+clock+": caused by" || got[1] != place+" [caused]: caused by" {
		t.Errorf("rows with two patterns %q", got[:2])
	}
	if !strings.Contains(colored, ColorReset+clock+": caused by\n") {
		t.Errorf("the time is colored: %q", colored)
	}
}
