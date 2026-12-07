package webapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/index"
)

// time=true gives each match of a chain search the time of its line, read
// with the server's lookback and across the parts of a ready chain, and
// names --time last in the equivalent command; without it, or with it off,
// no match has the member and the command is as before.
func TestLogTrace_TimeGivesEachMatchTheTimeOfItsLine(t *testing.T) {
	f := newFindingsFixture(t, func(cfg *Config) { cfg.Findings.Scan.Scan.LookbackBytes = 100 })
	stamps := "2026-03-02 09:00:01 INFO start\n2026-03-02 09:00:02 INFO on\n2026-03-02 09:00:02.500 ERROR boom\n"
	later := strings.ReplaceAll(stamps, " 09:", " 10:")
	writeFixture(t, filepath.Join(f.root, "app.log.1"), []byte(stamps))
	// The first line starts 37 bytes after the last stamped line of the
	// part before, the second 122 bytes.
	writeFixture(t, f.log, []byte("    at frame ERROR near "+strings.Repeat("x", 60)+"\n    at frame ERROR far\n"+later))
	matches := func(value string) (times []string, command string) {
		t.Helper()
		query := url.Values{"path": {f.log}, "regexp": {"ERROR"}}
		if value != "" {
			query.Set("time", value)
		}
		status, body := getLogTrace(t, f.ts.URL, query)
		if status != http.StatusOK {
			t.Fatalf("time=%s: %d %s", value, status, body)
		}
		var answer rawTrace
		if err := json.Unmarshal(body, &answer); err != nil {
			t.Fatal(err)
		}
		return matchTimeMembers(t, answer.Matches), answer.CLICommand
	}
	const own, next = "1772442002500", "1772445602500"
	require := func(state, value string, want ...string) {
		t.Helper()
		got, command := matches(value)
		if !slices.Equal(got, want) {
			t.Errorf("%s, time=%s: time_ms of the matches %q, want %q", state, value, got, want)
		}
		wantCommand := "rx logs trace " + f.log + " --regexp=ERROR"
		if want[0] != "" {
			wantCommand += " --time"
		}
		if command != wantCommand {
			t.Errorf("%s, time=%s: cli_command %q, want %q", state, value, command, wantCommand)
		}
	}
	require("pending", "true", own, "null", "null", next)
	built, err := index.Build(filepath.Join(f.root, "app.log.1"), index.BuildOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := index.Save(built); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"true", "Yes", "on"} {
		require("ready", value, own, own, "null", next)
	}
	for _, value := range []string{"", "false", "off"} {
		require("ready", value, "", "", "", "")
	}
	if status, body := getLogTrace(t, f.ts.URL, url.Values{"path": {f.log}, "regexp": {"x"}, "time": {"maybe"}}); status != http.StatusUnprocessableEntity {
		t.Errorf("time=maybe: %d %s, want 422", status, body)
	}
}
