package output

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wlame/rx-go/pkg/rxtypes"
)

// maxFindingLines is the most lines of one finding the human output
// prints; the rest is one line saying how many are left and the
// `rx samples` command that prints them.
const maxFindingLines = 20

// FindingsFormatOptions are the settings of FormatFindingsCLI.
type FindingsFormatOptions struct {
	// Order is the selection's signature ids in catalogue order: the
	// order of the counts in the count line (the answer's signatures
	// member is a map and has none).
	Order []string
	// Colorize colors each finding's place, its signature id and its
	// level (levelColors).
	Colorize bool
	// Marks is what the output shows of a finding beside the fields of
	// the answer; the zero value marks nothing.
	Marks FindingMarks
}

// FindingMarks is what the human output shows of the findings of a trace
// answer and the wire answer has no place for, each by the finding's
// key. A nil map holds none.
type FindingMarks struct {
	// CutLines are the lines RX_MAX_LINE_TEXT_BYTES cut, of each
	// finding that has one: each ends with the cut marker.
	CutLines map[FindingKey]CutLines
	// FileTimes is each finding's time as its log writes it: the wall
	// clock of its stamped line, in milliseconds read as UTC, whatever
	// zone the line names and whatever zone the answer's time_ms is read
	// in. It is printed after the level of a finding whose time_ms is
	// set.
	FileTimes map[FindingKey]int64
}

// FindingKey is a finding's place in a trace answer: its file id, first
// line, last line and signature id, the order the answer lists findings
// in.
type FindingKey struct {
	File               string
	StartLine, EndLine int64
	Signature          string
}

// KeyOf is the key of f in the maps of FindingMarks.
func KeyOf(f *rxtypes.Finding) FindingKey {
	return FindingKey{File: f.File, StartLine: f.StartLine, EndLine: f.EndLine, Signature: f.Signature}
}

// CutLines are the lines of a finding's text that the line text limit
// cut, by their index in its Before, Lines and After. The wire answer
// has no place for them: the human output marks them.
type CutLines struct {
	Before, Lines, After []int
}

// levelColors is the color of each level's signature id and level name
// in colored output. A level not listed stays plain.
var levelColors = map[string]string{
	"info":     ColorGrey,
	"low":      ColorBlue,
	"medium":   ColorYellow,
	"high":     ColorRed,
	"critical": ColorBrightRed,
}

// FormatFindingsCLI renders the findings of a trace answer for a
// terminal, after the matches part: a count line ("Findings: N in M
// files (id count, …)"), then each finding in the answer's order as
// `path:start[-end]  id  group · level`, with its time after them when
// it has one, and its lines, numbered, with ':' after the number of the finding's own lines and '-' after the
// lines asked for around it (-B, -A, --context), as the context section
// marks matches and context. A finding longer than maxFindingLines
// lines prints that many and the `rx samples` command for the rest; a
// finding whose text the budget left out says so and gives the same
// command. A trace without signatures renders nothing.
//
// The lines are the file's content, printed as they are, as the
// context section prints them; the text arrives masked when the run
// masks secrets (--mask-secrets, RX_MASK_SECRETS), and as the file holds
// it otherwise. Paths go through Printable.
func FormatFindingsCLI(resp *rxtypes.TraceResponse, opts FindingsFormatOptions) string {
	if resp == nil || resp.Signatures == nil {
		return ""
	}
	c := palette(opts.Colorize)
	var b strings.Builder
	b.WriteString("\n" + findingsCountLine(resp, opts.Order) + "\n")
	for i := range resp.Findings {
		f := &resp.Findings[i]
		b.WriteString("\n")
		writeFinding(&b, resp, f, opts.Marks, opts.Colorize, c)
	}
	return b.String()
}

// writtenTimeLayout is how the human output writes a time of a log line,
// before a fraction of zero milliseconds is dropped (writtenTime).
const writtenTimeLayout = "2006-01-02 15:04:05.000"

// writtenTime writes a log line's wall clock, given in milliseconds read
// as UTC: `2026-03-02 09:00:07`, with `.250` after the seconds only when
// the milliseconds are not zero.
func writtenTime(ms int64) string {
	return strings.TrimSuffix(time.UnixMilli(ms).UTC().Format(writtenTimeLayout), ".000")
}

// timeSuffix is what the place line of f ends with: two spaces and the
// time its log writes, or "" when the answer gives f no time. The time
// is plain text, in every color mode.
func timeSuffix(f *rxtypes.Finding, fileTimes map[FindingKey]int64) string {
	ms, ok := fileTimes[KeyOf(f)]
	if f.TimeMS == nil || !ok {
		return ""
	}
	return "  " + writtenTime(ms)
}

// findingsCountLine is "Findings: N in M files (id count, …)": N every
// finding of every file, those past the cap included, M the files that
// hold one, and each signature that found something with its count, in
// selection order, saying how many are listed when the cap kept fewer.
func findingsCountLine(resp *rxtypes.TraceResponse, order []string) string {
	counts := map[string]rxtypes.FindingCount{}
	var total int64
	files := 0
	for _, summary := range resp.FindingSummary {
		var inFile int64
		for id, n := range summary.Signatures {
			sum := counts[id]
			sum.Count += n.Count
			sum.Stored += n.Stored
			counts[id] = sum
			inFile += n.Count
		}
		total += inFile
		if inFile > 0 {
			files++
		}
	}
	if total == 0 {
		return "Findings: 0"
	}
	var parts []string
	for _, id := range order {
		n := counts[id]
		if n.Count == 0 {
			continue
		}
		part := id + " " + strconv.FormatInt(n.Count, 10)
		if int64(n.Stored) < n.Count {
			part += fmt.Sprintf(", first %d listed", n.Stored)
		}
		parts = append(parts, part)
	}
	return fmt.Sprintf("Findings: %d in %s (%s)", total, plural(files, "file"), strings.Join(parts, ", "))
}

// writeFinding writes one finding: its header line, its time last when
// marks has one, then its lines, a line the line text limit cut (one of
// marks' cut lines) ending with the cut marker.
func writeFinding(b *strings.Builder, resp *rxtypes.TraceResponse, f *rxtypes.Finding, marks FindingMarks, colorize bool, c tracePalette) {
	cut := marks.CutLines[KeyOf(f)]
	path := resp.Files[f.File]
	ref := resp.Signatures[f.Signature]
	level := ""
	if colorize {
		level = levelColors[ref.Level]
	}
	reset := ""
	if level != "" {
		reset = ColorReset
	}
	place := strconv.FormatInt(f.StartLine, 10)
	if f.EndLine != f.StartLine {
		place += "-" + strconv.FormatInt(f.EndLine, 10)
	}
	fmt.Fprintf(b, "%s%s%s:%s%s%s  %s%s%s  %s · %s%s%s%s\n",
		c.cyan, Printable(path), c.reset, c.yellow, place, c.reset,
		level, f.Signature, reset, ref.Group, level, ref.Level, reset, timeSuffix(f, marks.FileTimes))
	if f.LinesTruncated {
		fmt.Fprintf(b, "  (text left out: the answer's text budget, RX_FINDINGS_TEXT_MAX_BYTES, ran out; %s)\n",
			samplesCommand(path, f.StartLine, f.EndLine))
		return
	}
	width := len(strconv.FormatInt(f.EndLine+int64(len(f.After)), 10))
	number := func(n int64, marker string, text string, cutAt []int, k int) {
		ending := ""
		if slices.Contains(cutAt, k) {
			ending = cutLineMarker
		}
		fmt.Fprintf(b, "  %*d%s %s%s\n", width, n, marker, text, ending)
	}
	for i, text := range f.Before {
		number(f.StartLine-int64(len(f.Before)-i), "-", text, cut.Before, i)
	}
	shown := min(len(f.Lines), maxFindingLines)
	for i, text := range f.Lines[:shown] {
		number(f.StartLine+int64(i), ":", text, cut.Lines, i)
	}
	if rest := int64(len(f.Lines) - shown); rest > 0 {
		first := f.StartLine + int64(shown)
		fmt.Fprintf(b, "  … %d more lines: %s\n", rest, samplesCommand(path, first, f.EndLine))
	}
	for i, text := range f.After {
		number(f.EndLine+1+int64(i), "-", text, cut.After, i)
	}
}

// samplesCommand is the `rx samples` command that prints lines first to
// last of path, the path quoted for a shell.
//
// SECURITY: a path holding a control byte is written as an ANSI-C word
// ($'a\x1b[31m.log', QuotePrintable): the line drives no terminal, as
// every other path of the findings output does not (Printable), and the
// command still names the file.
func samplesCommand(path string, first, last int64) string {
	return fmt.Sprintf("rx samples %s --lines=%d-%d", QuotePrintable(path), first, last)
}
