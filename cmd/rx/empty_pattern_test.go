package main

import (
	"os"
	"path/filepath"
	"testing"
)

// An empty pattern is refused with exit 2 before any file is read; `^`
// is the way to ask for every line.
func TestExitCode_AnEmptyPatternIsTwo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.log"), []byte("LINE 1 ERROR a\nLINE 2 b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"trace", "-e", "", "a.log"},
		{"trace", "", "a.log"},
		{"trace", "-e", "ERROR", "-e", "", "a.log", "--json"},
		{"trace", "-F", "-e", "", "a.log"},
		{"logs", "trace", "", "a.log"},
	} {
		code, stdout, stderr := runRxIn(t, dir, nil, args...)
		if code != 2 || stderr != "Error: Pattern must not be empty\n" || stdout != "" {
			t.Errorf("%q: exit %d, stdout %q, stderr %q; want 2 and the refusal", args, code, stdout, stderr)
		}
	}
	if code, _, stderr := runRxIn(t, dir, nil, "trace", "-e", "^", "a.log", "--json"); code != 0 {
		t.Errorf("-e ^: exit %d (%s), want 0", code, stderr)
	}
}
