package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wlame/rx-go/pkg/rxtypes"
)

// timeFlagLog has a timestamp on every line and steps back a minute at
// its third line.
const timeFlagLog = "2026-03-02 09:00:00 INFO start\n" +
	"2026-03-02 09:00:01 ERROR boom one\n" +
	"2026-03-02 08:59:00 INFO tick back\n" +
	"2026-03-02 09:00:05 ERROR boom two\n"

// --time is listed by the help of rx trace, with what it does for
// matches and findings, of rx logs trace and of rx scan, each with the
// variable that stands for it, and offered by the completions of each.
func TestTimeFlag_HelpAndCompletionsListIt(t *testing.T) {
	for command, says := range map[string]string{
		"trace":      "every match and every finding gets its time_ms",
		"logs trace": "every match gets the time of its line, across the parts of a chain",
		"scan":       "Store every finding with its time",
	} {
		words := strings.Fields(command)
		_, help, _ := runRx(t, append(words, "--help")...)
		listed := false
		for line := range strings.Lines(help) {
			listed = listed || (strings.Contains(line, "--time ") && strings.Contains(line, says) && strings.Contains(line, "RX_TIME"))
		}
		if !listed {
			t.Errorf("rx %s --help lists no --time that says %q:\n%s", command, says, help)
		}
		if _, offered, _ := runRx(t, append(append([]string{"__complete"}, words...), "--ti")...); !strings.Contains(offered, "--time\t") {
			t.Errorf("rx __complete %s --ti offers %q, want --time", command, offered)
		}
	}
}

// The cli_command of a run with times, run again without RX_TIME, gives
// the same findings and the same selection: it names --time whether the
// flag or RX_TIME=1 asked, and the bare form takes the flag first.
func TestTimeFlag_TheCLICommandGivesTheSameFindings(t *testing.T) {
	log := filepath.Join(t.TempDir(), "app.log")
	if err := os.WriteFile(log, []byte(timeFlagLog), 0o600); err != nil {
		t.Fatal(err)
	}
	signatureDir := writeSignatureDir(t, "signatures: []\n")
	answer := func(rxTime string, args ...string) rxtypes.TraceResponse {
		t.Helper()
		env := append(signatureEnv(signatureDir), "RX_CACHE_DIR="+t.TempDir(), "RX_MASK_SECRETS=", "RX_TIME="+rxTime)
		code, stdout, stderr := runRxEnv(t, env, append(args, "--json")...)
		var resp rxtypes.TraceResponse
		if err := json.Unmarshal([]byte(stdout), &resp); err != nil || code != 0 || resp.CLICommand == nil {
			t.Fatalf("rx %v: exit %d, %v\n%s%s", args, code, err, stdout, stderr)
		}
		return resp
	}
	for _, tc := range []struct {
		rxTime string
		args   []string
	}{
		{"", []string{"--time", "--signatures", log}},
		{"1", []string{"trace", log, "--signatures"}},
	} {
		first := answer(tc.rxTime, tc.args...)
		words := requireRunnableCommand(t, *first.CLICommand)
		if len(first.Findings) == 0 || words[len(words)-1] != "--time" {
			t.Fatalf("rx %v: %d findings, cli_command %q", tc.args, len(first.Findings), *first.CLICommand)
		}
		again := answer("", words...)
		if !reflect.DeepEqual(again.Findings, first.Findings) || !reflect.DeepEqual(again.Signatures, first.Signatures) {
			t.Errorf("%q gives other findings than the run that wrote it", *first.CLICommand)
		}
	}
}
