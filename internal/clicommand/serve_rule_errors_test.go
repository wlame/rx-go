package clicommand

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

// `rx serve` logs each rule that was refused when it loads the signature
// files, with the file, the line, the id and the reason, as it logs a
// refused signature; the rule beside it is served.
func TestLoadServeSignatures_LogsEachRefusedRule(t *testing.T) {
	path := filepath.Join(t.TempDir(), "team.yml")
	body := `rules:
  - {id: good, name: N, description: D., condition: blank-run}
  - {id: unknown-operand, name: N, description: D., condition: blank-rnu}
  - {id: bad-example, name: N, description: D., condition: blank-run, examples: {match: ['one line']}}
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RX_SIGNATURES_PATH", path)
	var log bytes.Buffer
	cat := loadServeSignatures(slog.New(slog.NewJSONHandler(&log, nil)))
	if _, ok := cat.LookupRule("good"); !ok || len(cat.Rules()) != 1 {
		t.Errorf("rules %v", cat.Rules())
	}
	type record struct {
		Level, Msg, File, ID, Message string
		Line                          int
	}
	var got []record
	for dec := json.NewDecoder(&log); dec.More(); {
		var r record
		if err := dec.Decode(&r); err != nil {
			t.Fatal(err)
		}
		got = append(got, r)
	}
	want := []record{
		{"WARN", "signature_load_error", path, "unknown-operand",
			`condition: unknown signature, group or tag "blank-rnu"; close names: blank-run (column 1)`, 3},
		{"WARN", "signature_load_error", path, "bad-example", "examples: match example 1 is not matched", 4},
	}
	if len(got) != len(want) {
		t.Fatalf("log records %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("record %d\ngot  %+v\nwant %+v", i, got[i], want[i])
		}
	}
}
