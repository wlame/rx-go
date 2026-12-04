package output

import (
	"fmt"
	"strings"
	"testing"

	"github.com/wlame/rx-go/pkg/rxtypes"
)

// A printable name keeps Quote's word.
func TestQuotePrintable_KeepsQuotesWordForAPrintableName(t *testing.T) {
	for _, c := range []struct{ arg, want string }{
		{"app.log", "app.log"},
		{"my app.log", "'my app.log'"},
		{"it's", `'it'"'"'s'`},
		{"é.log", "'é.log'"},
		{"", "''"},
	} {
		if got := QuotePrintable(c.arg); got != c.want {
			t.Errorf("QuotePrintable(%q) = %q, want %q", c.arg, got, c.want)
		}
	}
}

// A name holding a control (C0, DEL, C1) or a byte that is not UTF-8 is
// one ANSI-C word: each such byte as \xHH, \ and ' escaped, the rest as
// it is.
func TestQuotePrintable_WritesControlsAndBadBytesAsANSICEscapes(t *testing.T) {
	for _, c := range []struct{ arg, want string }{
		{"a\x1b[31m.log", `$'a\x1b[31m.log'`},
		{"a\x07b", `$'a\x07b'`},
		{"a\x7fb", `$'a\x7fb'`},
		{"a\u0085b", `$'a\xc2\x85b'`},
		{"a\xffb", `$'a\xffb'`},
		{"it's\\\n", `$'it\'s\\\x0a'`},
		{"\x01e", `$'\x01e'`},
	} {
		if got := QuotePrintable(c.arg); got != c.want {
			t.Errorf("QuotePrintable(%q) = %q, want %q", c.arg, got, c.want)
		}
	}
}

// A line of a finding, or a line around it, that the line text limit cut
// ends with the cut marker; the others do not.
func TestFormatFindings_ACutLineEndsWithTheMarker(t *testing.T) {
	resp := findingsAnswer()
	tb := &resp.Findings[1]
	tb.Before, tb.After = []string{"LINE 3"}, []string{"LINE 7"}
	got := FormatFindingsCLI(resp, FindingsFormatOptions{
		Order: []string{"python-traceback", "error-line"},
		Marks: FindingMarks{CutLines: map[FindingKey]CutLines{KeyOf(tb): {Before: []int{0}, Lines: []int{1}}}},
	})
	want := "  3- LINE 3 [line truncated]\n" +
		"  4: Traceback (most recent call last):\n" +
		"  5:   File \"a.py\", line 1 [line truncated]\n" +
		"  6: ValueError: bad\n" +
		"  7- LINE 7\n"
	if !strings.Contains(got, want) {
		t.Errorf("got:\n%s\nwant it to hold:\n%s", got, want)
	}
}

// A file name holding control bytes is escaped in the finding's place
// and written as an ANSI-C shell word in the hint, so no control byte
// reaches the terminal and the command still names the file.
func TestFormatFindings_HintWritesAControlByteAsAnEscape(t *testing.T) {
	var lines []string
	for n := 4; n <= 43; n++ {
		lines = append(lines, fmt.Sprintf("LINE %d", n))
	}
	resp := &rxtypes.TraceResponse{
		Files:      map[string]string{"f1": "a\x1b[31m\x07.log"},
		Signatures: map[string]rxtypes.SignatureRef{"big-block": {Group: "structure", Level: "low", Kind: "block"}},
		Findings:   []rxtypes.Finding{{Signature: "big-block", File: "f1", StartLine: 4, EndLine: 43, Lines: lines}},
		FindingSummary: map[string]rxtypes.FileFindingSummary{"f1": {Signatures: map[string]rxtypes.FindingCount{
			"big-block": {Count: 1, Stored: 1}}}},
	}
	got := FormatFindingsCLI(resp, FindingsFormatOptions{Order: []string{"big-block"}})
	if strings.ContainsAny(got, "\x1b\x07") {
		t.Errorf("a control byte reached the output: %q", got)
	}
	for _, want := range []string{
		"\na\\x1b[31m\\x07.log:4-43  big-block",
		"  … 20 more lines: rx samples $'a\\x1b[31m\\x07.log' --lines=24-43\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output %q does not hold %q", got, want)
		}
	}
}
