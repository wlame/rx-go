package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A shorthand word whose letters, at the place a shorthand is read,
// start with "test." is read like any other: pflag skipped such a word
// silently (a leftover for Go's test flags), so `rx trace -test.v ...`
// ran the command and exited 0.
func TestExitCode_AShorthandWordStartingTestIsAnUnknownShorthand(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "small.log"), []byte("LINE 99 a\nLINE 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"trace", "-test.v", "-e", "LINE", "small.log", "--json"}, "Error: Unknown shorthand flag: 't' in -test.v\n"},
		{[]string{"trace", "-itest.v", "-e", "line", "small.log", "--json"}, "Error: Unknown shorthand flag: 't' in -test.v\n"},
		{[]string{"-test.v", "LINE", "small.log", "--json"}, "Error: Unknown shorthand flag: 't' in -test.v\n"},
		{[]string{"index", "-test.", "small.log"}, "Error: Unknown shorthand flag: 't' in -test.\n"},
		{[]string{"trace", "-test.v=1", "-e", "LINE", "small.log"}, "Error: Unknown shorthand flag: 't' in -test.v=1\n"},
		// -t is --timestamps on rx samples: it takes "est.x" as its
		// value, and the mode rule refuses two modes.
		{[]string{"samples", "small.log", "-test.x", "--lines=2", "--json"}, "Error: Must provide exactly one of --offsets, --lines or --timestamps\n"},
	} {
		code, stdout, stderr := runRxIn(t, dir, nil, tc.args...)
		if code != 2 || stderr != tc.want || stdout != "" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q; want 2, nothing, %q", tc.args, code, stdout, stderr, tc.want)
		}
	}
}

// A word that is a flag's value, or that follows "--", is not a flag.
func TestTrace_ATestWordThatIsAValueOrAPathIsNotAFlag(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "small.log"), []byte("a -test.v b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runRxIn(t, dir, nil, "trace", "-e", "-test.v", "small.log", "--json"); code != 0 {
		t.Errorf("-e -test.v: exit %d (stderr %s), want 0", code, stderr)
	}
	code, _, stderr := runRxIn(t, dir, nil, "trace", "-e", "x", "small.log", "--", "-test.v")
	if code != 3 || !strings.Contains(stderr, "Path not found: -test.v") {
		t.Errorf("-- -test.v: exit %d, stderr %q; want 3 and the path not found", code, stderr)
	}
}

// expandTestShorthands rewrites only the word that pflag would skip,
// into words pflag reads the same way it reads any shorthand.
func TestExpandTestShorthands_RewritesAKnownT(t *testing.T) {
	root := newRootCmd()
	for _, tc := range []struct{ in, want []string }{
		{[]string{"samples", "a.log", "-test.x"}, []string{"samples", "a.log", "--timestamps=est.x"}},
		{[]string{"samples", "a.log", "-test.x=y"}, []string{"samples", "a.log", "--timestamps=est.x=y"}},
		{[]string{"samples", "a.log", "-b", "-test.x", "-t", "z"}, []string{"samples", "a.log", "-b", "-test.x", "-t", "z"}},
		{[]string{"samples", "a.log", "-c3", "-l", "1"}, []string{"samples", "a.log", "-c3", "-l", "1"}},
		{[]string{"trace", "-e", "x", "a.log"}, []string{"trace", "-e", "x", "a.log"}},
	} {
		got, err := expandTestShorthands(root, tc.in)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%v: %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
}
