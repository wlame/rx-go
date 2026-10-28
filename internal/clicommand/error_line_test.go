package clicommand

import (
	"strings"
	"testing"
)

// The Error: line upper-cases the first letter of a message that starts
// with a word, and keeps a first word that holds a ".", a "/" or a
// digit (a file name, a path, a value) as it is: on a case-sensitive
// file system B.log is another file. Only the first word is judged.
func TestPrintError_KeepsAFirstWordThatIsAName(t *testing.T) {
	for msg, want := range map[string]string{
		"path not found: app.log":                      "Error: Path not found: app.log\n",
		"cannot read app.log: refused":                 "Error: Cannot read app.log: refused\n",
		"b.log and b.log.gz would both be compressed":  "Error: b.log and b.log.gz would both be compressed\n",
		"logs/app: no such file or directory":          "Error: logs/app: no such file or directory\n",
		"app2: no such file or directory":              "Error: app2: no such file or directory\n",
		"é.log: refused":                               "Error: é.log: refused\n",
		"--frame-size must be at most 128 MiB, got 2G": "Error: --frame-size must be at most 128 MiB, got 2G\n",
	} {
		var out strings.Builder
		PrintError(&out, msg)
		if out.String() != want {
			t.Errorf("PrintError(%q) = %q, want %q", msg, out.String(), want)
		}
	}
}
