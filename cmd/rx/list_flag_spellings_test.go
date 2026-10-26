package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// writeLines writes two invented logs into a fresh directory and
// returns their paths.
func writeLines(t *testing.T) (a, b string) {
	t.Helper()
	dir := t.TempDir()
	a, b = filepath.Join(dir, "a.log"), filepath.Join(dir, "b.log")
	if err := os.WriteFile(a, []byte("LINE 1 a\nLINE 2 b\nLINE 3 c\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("LINE 1 x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return a, b
}

// decodeAnswer runs rx, wants exit 0, and decodes its JSON answer.
func decodeAnswer(t *testing.T, args ...string) map[string]any {
	t.Helper()
	code, stdout, stderr := runRx(t, args...)
	if code != 0 {
		t.Fatalf("%v: exit %d (stderr: %s)", args, code, stderr)
	}
	var answer map[string]any
	if err := json.Unmarshal([]byte(stdout), &answer); err != nil {
		t.Fatalf("%v: %v in %q", args, err, stdout)
	}
	return answer
}

// keysOf lists the keys of the answer's object member, sorted.
func keysOf(answer map[string]any, member string) []string {
	object, _ := answer[member].(map[string]any)
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Two spellings of one list flag keep every value in the order given:
// the first use of the second spelling used to drop the values of the
// first.
func TestTrace_BothSpellingsOfAListFlagKeepEveryValue(t *testing.T) {
	a, b := writeLines(t)
	for _, tc := range []struct {
		args []string
		want map[string]any
	}{
		{[]string{"-e", "LINE 1", "--regex", "LINE 3"}, map[string]any{"p1": "LINE 1", "p2": "LINE 3"}},
		{[]string{"--regex", "LINE 1", "-e", "LINE 3"}, map[string]any{"p1": "LINE 1", "p2": "LINE 3"}},
		{[]string{"--regexp=LINE 1", "--regex=LINE 2", "-e", "LINE 3"}, map[string]any{"p1": "LINE 1", "p2": "LINE 2", "p3": "LINE 3"}},
	} {
		args := append(append([]string{"trace"}, tc.args...), a, "--json")
		if got := decodeAnswer(t, args...)["patterns"]; !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%v: patterns %v, want %v", tc.args, got, tc.want)
		}
	}
	for _, args := range [][]string{
		{"trace", "-e", "LINE 1", "--file", a, "--path", b, "--json"},
		{"trace", "-e", "LINE 1", "--path", a, "--file", b, "--json"},
	} {
		want := map[string]any{"f1": a, "f2": b}
		if got := decodeAnswer(t, args...)["files"]; !reflect.DeepEqual(got, want) {
			t.Errorf("%v: files %v, want %v", args, got, want)
		}
	}
}

func TestSamples_BothSpellingsOfAListFlagKeepEveryValue(t *testing.T) {
	a, _ := writeLines(t)
	for _, tc := range []struct {
		args   []string
		member string
		want   []string
	}{
		{[]string{"--lines=1", "--line-offset=3"}, "lines", []string{"1", "3"}},
		{[]string{"--line-offset=1", "--lines=3"}, "lines", []string{"1", "3"}},
		{[]string{"--offsets=0", "--byte-offset=18"}, "offsets", []string{"0", "18"}},
		{[]string{"--byte-offset=0", "-b", "18"}, "offsets", []string{"0", "18"}},
	} {
		args := append(append([]string{"samples", a}, tc.args...), "--context=0", "--json")
		if got := keysOf(decodeAnswer(t, args...), tc.member); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%v: %s %v, want %v", tc.args, tc.member, got, tc.want)
		}
	}
}
