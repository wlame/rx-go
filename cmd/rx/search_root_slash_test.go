package main

// A search root of the file system's root holds every path; the hidden
// rule still applies below it.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// visibleTree returns a directory whose every name from / down is
// visible, holding a.log and the hidden .h.log.
func visibleTree(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"a.log": "alpha\nerror happened\nomega\n", ".h.log": "error hidden\n"}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestSearchRootOfSlash_HoldsRelativeAndAbsolutePaths(t *testing.T) {
	dir := visibleTree(t)
	for _, path := range []string{"a.log", filepath.Join(dir, "a.log")} {
		code, stdout, stderr := runRxIn(t, dir, nil, "trace", "error", path, "--search-root=/", "--json")
		if code != 0 {
			t.Fatalf("%s: exit %d: %s", path, code, stderr)
		}
		var answer struct {
			Matches []struct {
				LineText string `json:"line_text"`
			} `json:"matches"`
		}
		if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
			t.Fatalf("decode %q: %v", stdout, err)
		}
		if len(answer.Matches) != 1 || answer.Matches[0].LineText != "error happened" {
			t.Errorf("%s: matches = %+v, want the one error line", path, answer.Matches)
		}
	}
}

func TestSearchRootOfSlash_KeepsTheHiddenRule(t *testing.T) {
	dir := visibleTree(t)
	if code, _, stderr := runRxIn(t, dir, nil, "trace", "error", ".h.log", "--search-root=/"); code != 4 {
		t.Errorf("without --hidden: exit %d, want 4: %s", code, stderr)
	}
	if code, _, stderr := runRxIn(t, dir, nil, "trace", "error", ".h.log", "--search-root=/", "--hidden"); code != 0 {
		t.Errorf("with --hidden: exit %d, want 0: %s", code, stderr)
	}
}
