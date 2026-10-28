package main

import (
	"os"
	"path/filepath"
	"testing"
)

// Two messages that named a file first now start with a word, and the
// Error: line keeps a file name's first letter.
func TestErrorLine_NamesAFileAsGiven(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"b.log": "LINE 1\n", "a.log": "LINE 1\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"compress", "b.log", "b.log.gz"}, 2,
			"Error: Both b.log and b.log.gz would be compressed to b.log.zst; compress them in separate commands and name another output with --output\n"},
		{[]string{"compress", "a.log", "./a.log"}, 2,
			"Error: Both a.log and ./a.log would be compressed to a.log.zst; compress them in separate commands and name another output with --output\n"},
		{[]string{"trace", "-e", "LINE", "a.log/x"}, 1, "Error: Stat a.log/x: not a directory\n"},
	} {
		code, _, stderr := runRxIn(t, dir, nil, tc.args...)
		if code != tc.code || stderr != tc.want {
			t.Errorf("%q: exit %d, stderr %q; want %d, %q", tc.args, code, stderr, tc.code, tc.want)
		}
	}
}
