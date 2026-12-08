package clicommand

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// costlyWindowSignatures holds a long-line measure over a wide window,
// one at the bound (1000, no warning) and an ordinary redacting anchor.
const costlyWindowSignatures = `signatures:
  - id: wide-window
    name: Wide window
    group: severity
    description: A long-line measure over a wide window.
    measure: {name: long-line, window: 5000}
  - id: bound-window
    name: Bound window
    group: severity
    description: A long-line measure at the bound.
    measure: {name: long-line, window: 1000}
  - id: plain-secret
    name: Plain secret
    group: severity
    description: An ordinary redacting anchor.
    redact: true
    regex: 'password=(\S+)'
`

// rx signatures check warns of a long-line window above 1000, counts the
// warning and keeps exit 0; a window of 1000 and an ordinary redacting
// anchor get none.
func TestSignaturesCheck_WarnsOfAWideLongLineWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "costly.yml")
	if err := os.WriteFile(path, []byte(costlyWindowSignatures), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runSignatures(t, "check", path)
	if exitCode(err) != ExitSuccess {
		t.Fatalf("exit %d (%v)\n%s", exitCode(err), err, out)
	}
	want := path + ":2: wide-window: warning: costly long-line window: 5000 compares each line with 10,000 neighbor lengths; above 1000 the scan slows with the window"
	if !strings.Contains(out, want+"\n") {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
	for _, id := range []string{"bound-window", "plain-secret"} {
		if strings.Contains(out, id+": warning: costly") {
			t.Errorf("%s is warned of:\n%s", id, out)
		}
	}
	if !strings.HasSuffix(out, "1 file, 3 signatures, 0 rules: 0 errors, 1 warning\n") {
		t.Errorf("summary:\n%s", out)
	}
}
