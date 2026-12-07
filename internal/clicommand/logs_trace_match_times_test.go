package clicommand

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/testutil/compressedcopy"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// runLogsCmd runs `rx logs ARGS` and returns what it prints to stdout.
func runLogsCmd(t *testing.T, args ...string) string {
	t.Helper()
	var buf bytes.Buffer
	cmd := NewLogsCommand(&buf)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetArgs(args)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("rx logs %v: %v", args, err)
	}
	return buf.String()
}

// chainLines is n stamped lines of a part, one a second from minute on.
func chainLines(minute, n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "2026-10-03 09:%02d:%02d LINE of minute %d\n", minute, i, minute)
	}
	return b.String()
}

// timedChain writes a chain of a gzip, a seekable and a plain part and an
// active file, and returns its handle: the top of app.log.2.zst takes the
// last stamp of app.log.3.gz, which ends without a line break; the top of
// app.log.1 lies more than a kibibyte below the last stamp before it; the
// top of app.log takes the last stamp of app.log.1.
func timedChain(t *testing.T) (handle string) {
	t.Helper()
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	t.Setenv("RX_TIMESTAMP_LOOKBACK_KB", "1")
	for _, name := range []string{"RX_TIME", "RX_LOG_TZ"} {
		t.Setenv(name, "")
	}
	dir := t.TempDir()
	tail := strings.Repeat("    at LINE of the tail, without a stamp of its own\n", 25)
	parts := []struct{ name, codec, text string }{
		{"app.log.3.gz", compressedcopy.Gzip, strings.TrimSuffix(chainLines(1, 6), "\n")},
		{"app.log.2.zst", compressedcopy.SeekableZstd, "    at LINE top of two\n" + chainLines(2, 4) + tail},
		{"app.log.1", "", "    at LINE top of one\n" + chainLines(3, 5)},
		{"app.log", "", "    at LINE top of active\n" + chainLines(4, 5)},
	}
	for _, p := range parts {
		body := []byte(p.text)
		if p.codec != "" {
			body = compressedcopy.Encode(t, p.codec, body)
		}
		writeText(t, dir, p.name, string(body))
	}
	return filepath.Join(dir, "app.log")
}

// chainSearchJSON parses the answer of `rx logs trace -e LINE --json` with
// args.
func chainSearchJSON(t *testing.T, args ...string) rxtypes.ChainTraceResponse {
	t.Helper()
	var resp rxtypes.ChainTraceResponse
	out := runLogsCmd(t, append([]string{"trace", "-e", "LINE", "--json"}, args...)...)
	if err := json.Unmarshal([]byte(out), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

// timeOfText is the time of the one match whose line holds text.
func timeOfText(t *testing.T, resp rxtypes.ChainTraceResponse, text string) string {
	t.Helper()
	var got []string
	for _, m := range resp.Matches {
		if strings.Contains(*m.LineText, text) {
			got = append(got, shownTime(m.TimeMS.MS))
		}
	}
	if len(got) != 1 {
		t.Fatalf("%d matches hold %q", len(got), text)
	}
	return got[0]
}

// Each match of a ready chain has the time `rx logs samples` gives its
// chain line, across the parts' edges, also under a cap and with RX_TIME
// instead of the flag. Before `rx logs index` the lines that take their
// time from an earlier part have none, and every other one its own.
func TestLogsTraceMatchTimes_AreThoseOfTheChainsSamples(t *testing.T) {
	handle := timedChain(t)
	cold := chainSearchJSON(t, "--time", handle)
	runLogsCmd(t, "index", handle)
	ready := chainSearchJSON(t, "--time", handle)
	if a, b := cold.Chains["c1"].State, ready.Chains["c1"].State; a != rxtypes.ChainStatePending || b != rxtypes.ChainStateReady {
		t.Fatalf("the chain is %s, then %s", a, b)
	}
	const carriedToTwo, carriedToActive = "1791018065000", "1791018184000" // 09:01:05 and 09:03:04
	for text, want := range map[string][2]string{
		"top of two": {"null", carriedToTwo}, "top of one": {"null", "null"}, "top of active": {"null", carriedToActive},
	} {
		if got := [2]string{timeOfText(t, cold, text), timeOfText(t, ready, text)}; got != want {
			t.Errorf("the %s has the times %v, want %v", text, got, want)
		}
	}

	times, queries := map[int64]string{}, []string{}
	for i, m := range ready.Matches {
		times[m.ChainLine] = shownTime(m.TimeMS.MS)
		queries = append(queries, fmt.Sprint(m.ChainLine))
		if was := shownTime(cold.Matches[i].TimeMS.MS); was != times[m.ChainLine] && was != "null" {
			t.Errorf("chain line %d: %s before the index, %s after it", m.ChainLine, was, times[m.ChainLine])
		}
	}
	var samples rxtypes.ChainSamplesResponse
	out := runLogsCmd(t, "samples", handle, "--lines="+strings.Join(queries, ","), "--context=0", "--json")
	if err := json.Unmarshal([]byte(out), &samples); err != nil {
		t.Fatal(err)
	}
	sampled := map[int64]string{}
	for line := range times {
		sampled[line] = shownTime(samples.Samples[fmt.Sprint(line)][0].LineTimestamps[0])
	}
	if len(times) != 48 || !maps.Equal(times, sampled) {
		t.Errorf("%d times %v\nsamples %v", len(times), times, sampled)
	}
	for _, m := range chainSearchJSON(t, "--time", "--max-results=9", "--no-cache", handle).Matches {
		if m.ChainLine > 0 && shownTime(m.TimeMS.MS) != times[m.ChainLine] {
			t.Errorf("under a cap chain line %d has the time %s", m.ChainLine, shownTime(m.TimeMS.MS))
		}
	}
	t.Setenv("RX_TIME", "1")
	if got := timeOfText(t, chainSearchJSON(t, handle), "top of two"); got != carriedToTwo {
		t.Errorf("RX_TIME=1: %s", got)
	}
}

// time_ms is the last member of each match with times and absent without:
// --time=false beats RX_TIME=1. The answer names no command either way.
func TestLogsTraceMatchTimes_TheMemberIsInTheJSONOnlyOnRequest(t *testing.T) {
	handle := timedChain(t)
	last := func(args ...string) string {
		t.Helper()
		out := runLogsCmd(t, append([]string{"trace", "top of active", handle, "--json"}, args...)...)
		if !strings.Contains(out, `"cli_command": null`) {
			t.Errorf("%v: the answer names a command: %s", args, out)
		}
		_, rest, found := strings.Cut(out, `"chain_line": -1`)
		if !found {
			t.Fatalf("%v: no match: %s", args, out)
		}
		end, _, _ := strings.Cut(rest, "}")
		return strings.Join(strings.Fields(end), "")
	}
	if got := last(); got != "" {
		t.Errorf("without --time a match ends with %q", got)
	}
	if got := last("--time"); got != `,"time_ms":null` {
		t.Errorf("with --time a match ends with %q", got)
	}
	t.Setenv("RX_TIME", "1")
	if got := last("--time=false"); got != "" {
		t.Errorf("--time=false with RX_TIME=1: a match ends with %q", got)
	}
}

// The human list prints a match's time after its place, the clock its
// stamped line writes whatever RX_LOG_TZ is; a match without one prints
// the row it prints without --time.
func TestLogsTraceMatchTimes_TheHumanListPrintsTheLogsClock(t *testing.T) {
	handle := timedChain(t)
	t.Setenv("RX_LOG_TZ", "Europe/Berlin")
	runLogsCmd(t, "index", handle)
	rows := func(args ...string) []string {
		t.Helper()
		var got []string
		for line := range strings.Lines(runLogsCmd(t, append([]string{"trace", "-e", "top of|:03:04", "--no-color", handle}, args...)...)) {
			if row, found := strings.CutPrefix(line, "  "+handle+":"); found {
				got = append(got, strings.TrimSuffix(row, "\n"))
			}
		}
		return got
	}
	want := []string{
		"7 (app.log.2.zst:1)  2026-10-03 09:01:05:     at LINE top of two",
		"37 (app.log.1:1):     at LINE top of one",
		"42 (app.log.1:6)  2026-10-03 09:03:04: 2026-10-03 09:03:04 LINE of minute 3",
		"43 (app.log:1)  2026-10-03 09:03:04:     at LINE top of active",
	}
	if got := rows("--time"); !slices.Equal(got, want) {
		t.Errorf("with --time %q\nwant %q", got, want)
	}
	for i, row := range want {
		want[i] = strings.Replace(strings.Replace(row, ")  2026-10-03 09:01:05", ")", 1), ")  2026-10-03 09:03:04", ")", 1)
	}
	if got := rows(); !slices.Equal(got, want) {
		t.Errorf("without --time %q\nwant %q", got, want)
	}
}
