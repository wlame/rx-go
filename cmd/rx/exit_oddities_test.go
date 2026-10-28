package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// pflag's `bad flag syntax` (`--=x`, `---x`) is a refused command line
// like an unknown flag: exit 2.
func TestExitCode_BadFlagSyntaxIsTwo(t *testing.T) {
	_, path := writeLog(t)
	for _, flag := range []string{"--=x", "---x"} {
		code, _, stderr := runRx(t, "trace", flag, "-e", "error", path)
		if code != 2 || stderr != "Error: Bad flag syntax: "+flag+"\n" {
			t.Errorf("%s: exit %d, stderr %q; want 2 and the bad flag syntax line", flag, code, stderr)
		}
	}
}

// rx index --info over several paths prints every entry, then exits 3
// when any path has no index (a missing file, an unindexed one), as the
// other multi-path commands do; 0 when every path has one.
func TestExitCode_IndexInfoOverSeveralPathsIsThreeWhenOneHasNoIndex(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"a.log", "b.log"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("LINE 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// One cache for every run: runRxIn gives each run its own, and the
	// last RX_CACHE_DIR of the environment wins.
	env := []string{"RX_CACHE_DIR=" + t.TempDir()}
	if code, _, stderr := runRxIn(t, dir, env, "index", "--threshold=0", "a.log"); code != 0 {
		t.Fatalf("index a.log: exit %d (%s)", code, stderr)
	}
	for _, other := range []string{"missing.log", "b.log"} {
		code, stdout, stderr := runRxIn(t, dir, env, "index", "--info", "a.log", other, "--json")
		if code != 3 || stderr != "Error: One or more paths have no index\n" {
			t.Errorf("%s: exit %d, stderr %q; want 3 and the closing line", other, code, stderr)
		}
		var answer struct {
			Files []struct {
				Path  string         `json:"path"`
				Index map[string]any `json:"index"`
			} `json:"files"`
		}
		if err := json.Unmarshal([]byte(stdout), &answer); err != nil || len(answer.Files) != 2 {
			t.Fatalf("%s: %v in %q", other, err, stdout)
		}
		if answer.Files[0].Index == nil || answer.Files[1].Path != other || answer.Files[1].Index != nil {
			t.Errorf("%s: files %+v", other, answer.Files)
		}
		code, stdout, stderr = runRxIn(t, dir, env, "index", "--info", "a.log", other)
		if code != 3 || stderr != "Error: One or more paths have no index\n" || stdout == "" {
			t.Errorf("%s human: exit %d, stdout %q, stderr %q", other, code, stdout, stderr)
		}
	}
	if code, _, stderr := runRxIn(t, dir, env, "index", "--threshold=0", "b.log"); code != 0 {
		t.Fatalf("index b.log: exit %d (%s)", code, stderr)
	}
	if code, _, stderr := runRxIn(t, dir, env, "index", "--info", "a.log", "b.log"); code != 0 {
		t.Errorf("both indexed: exit %d (%s), want 0", code, stderr)
	}
}
