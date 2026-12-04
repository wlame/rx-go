package clicommand

import (
	"encoding/json"
	"maps"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/wlame/rx-go/pkg/rxtypes"
)

// stampedLog has a timestamp on every line: two error lines (the
// built-in error-line) and a line stamped a minute before the line above
// it (time-backwards).
const stampedLog = "2026-03-02 09:00:00 INFO start\n" +
	"2026-03-02 09:00:01 ERROR boom one\n" +
	"2026-03-02 09:00:02 INFO tick\n" +
	"2026-03-02 08:59:00 INFO tick back\n" +
	"2026-03-02 09:00:05 ERROR boom two\n"

// everyLineSignatures are the built-in signatures whose measure needs
// every line's time, sorted: the default selection of a run without
// times leaves them out.
var everyLineSignatures = []string{"log-burst", "time-backwards", "time-gap", "unprefixed-run"}

// withBuiltinSignatures gives the test the built-in signatures alone
// (the search path is an empty directory), a fresh cache, and no
// RX_MASK_SECRETS, RX_TIME or RX_LOG_TZ.
func withBuiltinSignatures(t *testing.T) {
	t.Helper()
	t.Setenv("RX_SIGNATURES_PATH", t.TempDir())
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	for _, name := range []string{"RX_MASK_SECRETS", "RX_TIME", "RX_LOG_TZ"} {
		t.Setenv(name, "")
	}
}

// selectedIDs are the ids of the answer's selection, sorted.
func selectedIDs(resp rxtypes.TraceResponse) []string {
	return slices.Sorted(maps.Keys(resp.Signatures))
}

// findingsHaveTimes says whether every finding has a time (true) or none
// has (false); an answer with no finding, or with some of each, fails
// the test.
func findingsHaveTimes(t *testing.T, resp rxtypes.TraceResponse) bool {
	t.Helper()
	timed := 0
	for _, f := range resp.Findings {
		if f.TimeMS != nil {
			timed++
		}
	}
	if len(resp.Findings) == 0 || (timed != 0 && timed != len(resp.Findings)) {
		t.Fatalf("%d of %d findings have a time", timed, len(resp.Findings))
	}
	return timed > 0
}

// The flag, given or not, true or false, against the variable, unset, on
// or off: the flag wins when given, the variable decides otherwise, and
// off is the default. The choice shows in the times of the findings, in
// the default selection and in cli_command.
func TestTraceTime_TheFlagWinsOverTheVariableAndOffIsTheDefault(t *testing.T) {
	cases := []struct {
		flags []string
		env   string
		want  bool
	}{
		{nil, "", false},
		{nil, "1", true},
		{nil, "0", false},
		{nil, "maybe", false},
		{[]string{"--time"}, "", true},
		{[]string{"--time"}, "1", true},
		{[]string{"--time"}, "0", true},
		{[]string{"--time=false"}, "", false},
		{[]string{"--time=false"}, "1", false},
		{[]string{"--time=false"}, "0", false},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.flags, " ")+" RX_TIME="+tc.env, func(t *testing.T) {
			withBuiltinSignatures(t)
			t.Setenv("RX_TIME", tc.env)
			log := writeText(t, t.TempDir(), "app.log", stampedLog)
			resp := traceSignaturesJSON(t, append([]string{"--signatures", log}, tc.flags...)...)
			if got := findingsHaveTimes(t, resp); got != tc.want {
				t.Errorf("findings have times: %v, want %v", got, tc.want)
			}
			ids := selectedIDs(resp)
			for _, id := range everyLineSignatures {
				if slices.Contains(ids, id) != tc.want {
					t.Errorf("%s in the default selection: %v, want %v", id, !tc.want, tc.want)
				}
			}
			if got := strings.HasSuffix(*resp.CLICommand, " --signatures=default --time"); got != tc.want {
				t.Errorf("cli_command %q, want --time at its end: %v", *resp.CLICommand, tc.want)
			}
		})
	}
}

// Without --time every finding's time_ms is null, those of a signature
// the selection names included; with it every finding has the time of
// its line, also when the run without times filled the cache first.
func TestTraceTime_FindingsHaveTimesOnlyOnRequest(t *testing.T) {
	withBuiltinSignatures(t)
	log := writeText(t, t.TempDir(), "app.log", stampedLog)
	const selection = "--signatures=error-line,time-backwards"

	without := traceSignaturesJSON(t, selection, log)
	if len(without.Findings) != 3 || findingsHaveTimes(t, without) {
		t.Errorf("without --time: findings %+v, want three with no time", without.Findings)
	}

	type lineTime struct{ line, ms int64 }
	var got []lineTime
	for _, f := range traceSignaturesJSON(t, selection, "--time", log).Findings {
		if f.TimeMS == nil {
			t.Fatalf("with --time: line %d has no time", f.StartLine)
		}
		got = append(got, lineTime{f.StartLine, *f.TimeMS})
	}
	// 2026-03-02 09:00:01, 08:59:00 (the line that steps back) and
	// 09:00:05, in milliseconds since the epoch.
	want := []lineTime{{2, 1_772_442_001_000}, {4, 1_772_441_940_000}, {5, 1_772_442_005_000}}
	if !slices.Equal(got, want) {
		t.Errorf("with --time: line times %v, want %v", got, want)
	}
}

// The default selection of a run without times leaves out the four
// signatures that need every line's time, and nothing else; the group
// that holds three of them, an id or all runs them.
func TestTraceTime_TheDefaultSelectionWithoutTimes(t *testing.T) {
	withBuiltinSignatures(t)
	log := writeText(t, t.TempDir(), "app.log", stampedLog)
	without := selectedIDs(traceSignaturesJSON(t, "--signatures", log))
	with := selectedIDs(traceSignaturesJSON(t, "--signatures", "--time", log))
	if got := slices.Sorted(slices.Values(append(slices.Clone(without), everyLineSignatures...))); !slices.Equal(got, with) {
		t.Errorf("without times and the four: %v\nwith times: %v", got, with)
	}

	for selection, ids := range map[string][]string{
		"time":           {"log-burst", "time-backwards", "time-gap"},
		"unprefixed-run": {"unprefixed-run"},
		"all":            everyLineSignatures,
	} {
		got := selectedIDs(traceSignaturesJSON(t, "--signatures="+selection, log))
		for _, id := range ids {
			if !slices.Contains(got, id) {
				t.Errorf("--signatures=%s without times lacks %s: %v", selection, id, got)
			}
		}
	}
}

// rx scan without times caches the default set without the four
// every-line signatures, so the file is partial against the default set;
// rx scan --time, or RX_TIME=1, scans the rest and the file is full.
func TestScanTime_PartialWithoutTimesAndFullWithThem(t *testing.T) {
	withBuiltinSignatures(t)
	log := writeText(t, t.TempDir(), "app.log", stampedLog)
	state := func(wantState string, wantBackwards int64, args ...string) {
		t.Helper()
		file := scanJSON(t, append(args, log)...).Files[0]
		if file.State != wantState || file.Counts["time-backwards"] != wantBackwards {
			t.Errorf("rx scan %v: state %q, counts %v; want %q and time-backwards %d",
				args, file.State, file.Counts, wantState, wantBackwards)
		}
	}
	state("partial", 0)
	state("full", 1, "--time")
	t.Setenv("RX_CACHE_DIR", t.TempDir())
	t.Setenv("RX_TIME", "1")
	state("partial", 0, "--time=false")
	state("full", 1)
}

// --time beside a search without --signatures is taken and leaves its
// answer as it is, and so does RX_TIME.
func TestTraceTime_WithoutSignaturesTheMatchesAreTheSame(t *testing.T) {
	withBuiltinSignatures(t)
	log := writeText(t, t.TempDir(), "app.log", stampedLog)
	human := func(args ...string) string {
		t.Helper()
		out, err := runTraceCmd(t, append([]string{"-e", "boom", "--no-color", "--no-cache", "--request-id=one", log}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		var kept []string
		for line := range strings.Lines(out) {
			if strings.Contains(line, "boom") || strings.Contains(line, log) {
				kept = append(kept, line)
			}
		}
		return strings.Join(kept, "")
	}
	want := human()
	if !strings.Contains(want, log) {
		t.Fatalf("no match printed: %q", want)
	}
	if got := human("--time"); got != want {
		t.Errorf("with --time:\n%s\nwithout:\n%s", got, want)
	}
	t.Setenv("RX_TIME", "1")
	if got := human(); got != want {
		t.Errorf("with RX_TIME=1:\n%s\nwithout:\n%s", got, want)
	}
}

// The human output with --time prints each finding's time after its
// group and level, as the log writes its clock whatever RX_LOG_TZ is;
// without --time the place line is the one it always was.
func TestTraceTime_HumanOutputPrintsTheTimeAfterThePlace(t *testing.T) {
	withBuiltinSignatures(t)
	t.Setenv("RX_LOG_TZ", "Europe/Berlin")
	dir := t.TempDir()
	log := writeText(t, dir, "app.log", stampedLog)
	zoned := writeText(t, dir, "zoned.log", "2026-01-15T10:00:05+01:00 ERROR boom\n")
	places := func(args ...string) []string {
		t.Helper()
		out, err := runTraceCmd(t, append([]string{"--signatures=error-line", "--no-color", log, zoned}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for line := range strings.Lines(out) {
			if strings.Contains(line, " · ") {
				got = append(got, strings.TrimPrefix(strings.TrimSuffix(line, "\n"), dir+"/"))
			}
		}
		return got
	}
	const level = "  error-line  severity · medium"
	want := []string{
		"app.log:2" + level + "  2026-03-02 09:00:01",
		"app.log:5" + level + "  2026-03-02 09:00:05",
		"zoned.log:1" + level + "  2026-01-15 10:00:05",
	}
	if got := places("--time"); !slices.Equal(got, want) {
		t.Errorf("with --time: %q\nwant %q", got, want)
	}
	if got := places(); !slices.Equal(got, []string{"app.log:2" + level, "app.log:5" + level, "zoned.log:1" + level}) {
		t.Errorf("without --time: %q", got)
	}
}

// A server answers with the times of findings and scans the whole
// default set whatever RX_TIME says: the variable and --time are the
// choice of a command's run.
func TestServerTimes_AreReadWhateverTheVariableSays(t *testing.T) {
	rg, err := exec.LookPath("rg")
	if err != nil {
		t.Fatalf("ripgrep is required: %v", err)
	}
	for _, env := range []string{"", "0", "1"} {
		t.Run("RX_TIME="+env, func(t *testing.T) {
			withBuiltinSignatures(t)
			t.Setenv("RX_TIME", env)
			dir := t.TempDir()
			log := writeText(t, dir, "app.log", stampedLog)
			server := newHTTPSurface(t, rg, dir)
			var resp rxtypes.TraceResponse
			body := server.get(t, "/v1/trace", url.Values{"path": {log}, "signatures": {"default"}})
			if err := json.Unmarshal(body, &resp); err != nil {
				t.Fatal(err)
			}
			if !findingsHaveTimes(t, resp) {
				t.Errorf("findings without times: %+v", resp.Findings)
			}
			ids := selectedIDs(resp)
			for _, id := range everyLineSignatures {
				if !slices.Contains(ids, id) {
					t.Errorf("the default selection lacks %s: %v", id, ids)
				}
			}
		})
	}
}
