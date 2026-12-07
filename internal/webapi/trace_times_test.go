package webapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wlame/rx-go/pkg/rxtypes"
)

// timedTraceLog has two stamped lines, a line below the second that takes
// its stamp, and, past a lookback of 1 KiB, a line that takes none.
var timedTraceLog = "2026-03-02 09:00:01 INFO start\n2026-03-02 09:00:02.500 ERROR boom\n    at frame ERROR inner\n" +
	strings.Repeat("    padding without a stamp\n", 60) + "    ERROR far below\n" +
	strings.Repeat("2026-03-02 09:00:09 INFO tick\n", 200)

// time=true gives each match the time of its line and names --time in the
// equivalent command, in every spelling of the boolean grammar; without
// it, or with it off, no match has the member and no command the flag.
func TestTraceRoute_TimeGivesEachMatchTheTimeOfItsLine(t *testing.T) {
	f := newFindingsFixture(t, func(cfg *Config) { cfg.Findings.Scan.Scan.LookbackBytes = 1024 })
	writeFixture(t, f.log, []byte(timedTraceLog))
	const stamp = "1772442002500"
	for value, want := range map[string][]string{
		"true": {stamp, stamp, "null"}, "yes": {stamp, stamp, "null"}, "ON": {stamp, stamp, "null"},
		"": {"", "", ""}, "false": {"", "", ""}, "off": {"", "", ""},
	} {
		query := url.Values{"path": {f.log}, "regexp": {"ERROR"}}
		if value != "" {
			query.Set("time", value)
		}
		answer := f.traceRaw(t, query)
		if got := matchTimeMembers(t, answer.Matches); !slices.Equal(got, want) {
			t.Errorf("time=%s: time_ms of the matches %q, want %q", value, got, want)
		}
		wantCommand := "rx trace " + f.log + " --regexp=ERROR"
		if want[0] != "" {
			wantCommand += " --time"
		}
		if answer.CLICommand != wantCommand {
			t.Errorf("time=%s: cli_command %q, want %q", value, answer.CLICommand, wantCommand)
		}
	}
	if status, body := f.call(t, http.MethodGet, "/v1/trace", url.Values{"path": {f.log}, "regexp": {"x"}, "time": {"maybe"}}, nil); status != http.StatusUnprocessableEntity {
		t.Errorf("time=maybe: %d %s, want 422", status, body)
	}
}

// With signatures the command ends with one --time whether or not time is
// given; time alone decides whether the matches carry their times, which
// are then those of the findings on their lines, and the findings are the
// same either way.
func TestTraceRoute_TimeBesideSignaturesChangesOnlyTheMatches(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	f := newFindingsFixture(t, func(cfg *Config) {
		cfg.Findings.LogZone, cfg.Findings.Scan.LogZone = berlin, "Europe/Berlin"
	})
	writeFixture(t, f.log, []byte("2026-03-02 09:00:01 INFO start\n2026-03-02 09:00:02.500 ERROR boom\n"))
	query := url.Values{"path": {f.log}, "regexp": {"ERROR"}, "signatures": {"err-line"}}
	without := f.traceRaw(t, query)
	query.Set("time", "true")
	with := f.traceRaw(t, query)
	if got := matchTimeMembers(t, without.Matches); !slices.Equal(got, []string{""}) {
		t.Errorf("without time: %q", got)
	}
	// 09:00:02.500 in Berlin.
	const instant = 1_772_438_402_500
	if got := matchTimeMembers(t, with.Matches); !slices.Equal(got, []string{"1772438402500"}) {
		t.Errorf("with time: %q", got)
	}
	for name, answer := range map[string]rawTrace{"without": without, "with": with} {
		if want := "rx trace " + f.log + " --regexp=ERROR --signatures=err-line --time"; answer.CLICommand != want {
			t.Errorf("%s time: cli_command %q, want %q", name, answer.CLICommand, want)
		}
		if len(answer.Findings) != 1 || answer.Findings[0].TimeMS == nil || *answer.Findings[0].TimeMS != instant {
			t.Errorf("%s time: findings %+v", name, answer.Findings)
		}
	}
}

// rawTrace is the part of a trace answer the tests here read, its matches
// as sent.
type rawTrace struct {
	Matches    []map[string]json.RawMessage `json:"matches"`
	Findings   []rxtypes.Finding            `json:"findings"`
	CLICommand string                       `json:"cli_command"`
}

// traceRaw asks GET /v1/trace, which must answer 200.
func (f *findingsFixture) traceRaw(t *testing.T, query url.Values) rawTrace {
	t.Helper()
	status, body := f.call(t, http.MethodGet, "/v1/trace", query, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /v1/trace?%s: %d %s", query.Encode(), status, body)
	}
	var answer rawTrace
	if err := json.Unmarshal(body, &answer); err != nil {
		t.Fatal(err)
	}
	return answer
}

// matchTimeMembers is the member time_ms of each match as sent, "" for a
// match without it.
func matchTimeMembers(t *testing.T, matches []map[string]json.RawMessage) []string {
	t.Helper()
	members := []string{}
	for _, m := range matches {
		members = append(members, string(m["time_ms"]))
	}
	return members
}
