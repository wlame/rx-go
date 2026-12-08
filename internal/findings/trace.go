package findings

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/wlame/rx-go/internal/output"
	"github.com/wlame/rx-go/internal/samples"
	"github.com/wlame/rx-go/internal/signatures"
	"github.com/wlame/rx-go/internal/sigscan"
	"github.com/wlame/rx-go/internal/trace"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// TraceFile is one file of a trace answer: its id in the answer's files
// map and the file, pinned and classified as the search classified it.
type TraceFile struct {
	ID   string
	File trace.SearchFile
	// Spooled marks piped stdin copied to a temporary file: it is never
	// read from nor written to the cache.
	Spooled bool
}

// TraceOptions are the settings of Trace. The commands fill them from
// the environment; this package reads none.
type TraceOptions struct {
	// Scan holds the scan and cache settings (Scan's options). Its
	// Spooled is set per file from TraceFile.Spooled.
	Scan ScanOptions
	// Before and After are how many lines before a finding's first line
	// and after its last line come with it (rx trace -B, -A, --context).
	Before, After int
	// LineTextBytes is the most bytes of each line a finding's text
	// holds (RX_MAX_LINE_TEXT_BYTES); 0 or less holds none.
	LineTextBytes int
	// TextBudget is the most bytes of text the answer's findings hold
	// together (RX_FINDINGS_TEXT_MAX_BYTES); 0 or less holds none.
	TextBudget int64
	// LogZone is the zone a file whose timestamps carry none was written
	// in (RX_LOG_TZ): such a file's times are given as instants read in
	// it, as samples gives them. Nil or UTC leaves them as scanned.
	LogZone *time.Location
	// FileZone, when set, reads every timestamp of a file as the wall
	// clock its line writes, in this zone, as samples reads a file under
	// a request's file_tz; it takes the place of LogZone. A file whose
	// timestamps carry zones needs the offset each line writes, which
	// only its line index gives (IndexLoader, zone_offsets): without it
	// its findings have no time.
	FileZone *time.Location
	// IndexLoader, when set, gives a file's line index, which makes a
	// compressed file's text faster to reach (samples.StoredIndex, or
	// samples.NoIndex for --no-index). The text does not depend on it.
	IndexLoader samples.IndexLoader
}

// TraceAnswer is what Trace adds to a trace answer: the members of
// rxtypes.TraceResponse a trace with signatures fills, and the files it
// had to pass over.
type TraceAnswer struct {
	Signatures     map[string]rxtypes.SignatureRef
	Findings       []rxtypes.Finding
	FindingSummary map[string]rxtypes.FileFindingSummary
	// Skipped are the files whose scan or text could not be read, each
	// with the reason, as a search words it (trace.SkipReason).
	Skipped []rxtypes.SkippedFile
	// Marks is what the human output shows beside the answer: the lines
	// the line text limit cut, of the findings that have one, and the
	// time each finding's log writes, of the findings that have a time.
	// Left out of JSON: it is no part of any wire answer.
	Marks output.FindingMarks `json:"-"`
}

// Trace answers the findings of sel in every file of files, for a trace
// answer: each file through Scan (from the cache where it can, with its
// own cache entries), then every finding's text read from its file and
// masked (traceText).
//
// The findings are in the one order of every carrier: file id, first
// line, last line, signature id. Each carries its file's id. A file
// whose scan or text fails is in Skipped with the reason and holds no
// finding and no summary; the others are answered. Canceling ctx ends
// the call with ctx.Err().
func Trace(ctx context.Context, files []TraceFile, cat *signatures.Catalogue, sel []*signatures.Signature, opts TraceOptions) (*TraceAnswer, error) {
	return newTracer().trace(ctx, files, cat, TraceSelection{Shown: sel}, opts)
}

// TraceEach is Trace for a caller that reads each file's findings itself,
// as the rules of a run do: the scan of a file covers sel.Shown and
// sel.Scanned together, sel.Observer gets what it found right after it,
// and the answer holds the findings, the counts and the text of sel.Shown
// alone.
func TraceEach(ctx context.Context, files []TraceFile, cat *signatures.Catalogue, sel TraceSelection, opts TraceOptions) (*TraceAnswer, error) {
	return newTracer().trace(ctx, files, cat, sel, opts)
}

// TraceSelection are the signatures of a trace: those its answer shows
// and those scanned beside them for the caller.
type TraceSelection struct {
	// Shown are the signatures the answer holds.
	Shown []*signatures.Signature
	// Scanned are the signatures scanned too and left out of the answer;
	// one that is in Shown as well is shown.
	Scanned []*signatures.Signature
	// Observer, when set, is told of every file of the trace.
	Observer FileObserver
}

// FileObserver is told how the scan of each file of a trace ended: one
// call per file, in the order of the files, from the goroutine that
// called TraceEach.
type FileObserver interface {
	// FileScanned gets the findings of a file that was scanned.
	FileScanned(ctx context.Context, file ScannedFile)
	// FileSkipped gets the id and the reason (TraceAnswer.Skipped's) of a
	// file whose scan failed.
	FileSkipped(fileID, reason string)
}

// ScannedFile is what the scan of one file found, for a FileObserver. It
// shares its slices and maps with the trace: an observer reads them and
// changes nothing.
type ScannedFile struct {
	// ID is the file's id in the answer's files map, and File the file as
	// the search classified it.
	ID   string
	File trace.SearchFile
	// Answer is the scan's answer: the findings of every scanned
	// signature, their times in the file's own frame.
	Answer *Answer
	// Findings are the same findings as the wire carries them, without
	// their text, in the one order: their TimeMS is the instant the
	// answer gives.
	Findings []rxtypes.Finding
	// FileTimes is the time each of them writes in its log
	// (output.FindingMarks.FileTimes).
	FileTimes map[output.FindingKey]int64
}

// tracer runs TraceEach; its fields are seams a test replaces.
type tracer struct {
	// scan is Scan (the scheduler of the process).
	scan func(ctx context.Context, file trace.SearchFile, cat *signatures.Catalogue, sel []*signatures.Signature, opts ScanOptions) (*Answer, error)
	// readSpans reads the lines of findings (samples.ReadLineSpans).
	readSpans func(ctx context.Context, req samples.SpansRequest, visit func(int, samples.SpanLine) samples.SpanAction) error
}

// newTracer returns the tracer of production.
func newTracer() *tracer {
	return &tracer{scan: defaultScheduler.scan, readSpans: samples.ReadLineSpans}
}

// fileFindings is one scanned file's part of the answer while it is put
// together.
type fileFindings struct {
	file     TraceFile
	findings []rxtypes.Finding
	// fileTimes is the time each finding's log writes
	// (output.FindingMarks.FileTimes).
	fileTimes map[output.FindingKey]int64
	// text is the file's masked ranges (the bodies of redacting blocks
	// and runs, whose lines no carrier shows) and the end of the text the
	// scan read, past which no line is shown.
	text    scannedText
	summary rxtypes.FileFindingSummary
}

func (tr *tracer) trace(ctx context.Context, files []TraceFile, cat *signatures.Catalogue, sel TraceSelection, opts TraceOptions) (*TraceAnswer, error) {
	sel.Shown = uniqueSignatures(sel.Shown)
	ans := &TraceAnswer{
		Signatures:     signatureRefs(sel.Shown),
		Findings:       []rxtypes.Finding{},
		FindingSummary: map[string]rxtypes.FileFindingSummary{},
		Marks:          output.FindingMarks{FileTimes: map[output.FindingKey]int64{}},
	}
	var scanned []*fileFindings
	for _, f := range files {
		ff, err := tr.scanFile(ctx, f, cat, sel, opts)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			reason := trace.SkipReason(err)
			ans.Skipped = append(ans.Skipped, rxtypes.SkippedFile{Path: f.File.Path(), Reason: reason})
			if sel.Observer != nil {
				sel.Observer.FileSkipped(f.ID, reason)
			}
			continue
		}
		scanned = append(scanned, ff)
	}

	// Every finding's text is masked by the redacting set of the mode,
	// as every excerpt is (Scan masks excerpts by the same set,
	// redactorsOf); with masking off the set is empty and the masker
	// gives every line as it is.
	masker, err := sigscan.NewLineMasker(redactorsOf(cat, opts.Scan), opts.Scan.Scan.LineBytes)
	if err != nil {
		return nil, err
	}
	text := &traceText{opts: opts, masker: masker, remaining: max(opts.TextBudget, 0), readSpans: tr.readSpans}
	for _, ff := range scanned {
		if err := text.fill(ctx, ff); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			ans.Skipped = append(ans.Skipped, rxtypes.SkippedFile{Path: ff.file.File.Path(), Reason: trace.SkipReason(err)})
			continue
		}
		ans.Findings = append(ans.Findings, ff.findings...)
		ans.FindingSummary[ff.file.ID] = ff.summary
		maps.Copy(ans.Marks.FileTimes, ff.fileTimes)
	}
	ans.Marks.CutLines = text.cut
	return ans, nil
}

// signatureRefs describes each signature of sel, by id.
func signatureRefs(sel []*signatures.Signature) map[string]rxtypes.SignatureRef {
	refs := make(map[string]rxtypes.SignatureRef, len(sel))
	for _, sig := range sel {
		refs[sig.ID] = rxtypes.SignatureRef{Name: sig.Name, Group: sig.Group, Level: string(sig.Level), Kind: string(sig.Kind)}
	}
	return refs
}

// scanFile scans one file (Scan) for every signature of sel, hands what
// it found to the observer, and turns the findings of the shown
// signatures into wire findings in the one order, with times read in the
// log zone (WireFindings).
func (tr *tracer) scanFile(ctx context.Context, f TraceFile, cat *signatures.Catalogue, sel TraceSelection, opts TraceOptions) (*fileFindings, error) {
	scanOpts := opts.Scan
	scanOpts.Spooled = scanOpts.Spooled || f.Spooled
	covered := uniqueSignatures(slices.Concat(sel.Shown, sel.Scanned))
	answer, err := tr.scan(ctx, f.File, cat, covered, scanOpts)
	if err != nil {
		return nil, err
	}
	text := scannedText{ranges: answer.MaskedRanges, lines: answer.TextLines, bytes: answer.TextBytes}
	ff := &fileFindings{file: f, text: text, summary: rxtypes.FileFindingSummary{
		State: string(answer.State), Signatures: make(map[string]rxtypes.FindingCount, len(sel.Shown)),
	}}
	for _, sig := range sel.Shown {
		res := answer.BySignature[sig.ID]
		if res == nil {
			res = &sigscan.SignatureResult{}
		}
		ff.summary.Signatures[sig.ID] = rxtypes.FindingCount{Count: res.Count, Stored: len(res.Findings)}
	}
	if ff.findings, _, err = WireFindings(answer, f.File, covered, f.ID, opts); err != nil {
		return nil, err
	}
	ff.fileTimes = fileTimesOf(answer, covered, f.ID, ff.findings)
	if sel.Observer != nil {
		sel.Observer.FileScanned(ctx, ScannedFile{
			ID: f.ID, File: f.File, Answer: answer, Findings: ff.findings, FileTimes: ff.fileTimes,
		})
	}
	ff.keepShown(sel.Shown)
	return ff, nil
}

// keepShown drops the findings, and their written times, of every
// signature that is not in shown.
func (ff *fileFindings) keepShown(shown []*signatures.Signature) {
	hidden := func(id string) bool { _, ok := ff.summary.Signatures[id]; return !ok }
	ff.findings = slices.DeleteFunc(ff.findings, func(f rxtypes.Finding) bool { return hidden(f.Signature) })
	maps.DeleteFunc(ff.fileTimes, func(key output.FindingKey, _ int64) bool { return hidden(key.Signature) })
}

// fileTimesOf is each finding's time as its log writes it, by its key:
// the stored time plus the zone offset its stamped line writes (0 for a
// line that writes none), for the findings of wired (the answer's) that
// carry a time. A time the answer leaves null (outside the years 1 to
// 9999, or not read) is not here either.
func fileTimesOf(answer *Answer, sel []*signatures.Signature, fileID string, wired []rxtypes.Finding) map[output.FindingKey]int64 {
	times := map[output.FindingKey]int64{}
	for i := range wired {
		if wired[i].TimeMS != nil {
			times[output.KeyOf(&wired[i])] = 0
		}
	}
	if len(times) == 0 {
		return times
	}
	for _, sig := range sel {
		res := answer.BySignature[sig.ID]
		if res == nil {
			continue
		}
		for _, f := range res.Findings {
			key := output.FindingKey{File: fileID, StartLine: f.StartLine, EndLine: f.EndLine, Signature: sig.ID}
			if _, shown := times[key]; shown && f.TimeMS != nil {
				times[key] = *f.TimeMS + int64(f.TimeOffsetMinutes)*time.Minute.Milliseconds()
			}
		}
	}
	return times
}

// wireFinding is a scan's finding as the wire carries it, without its
// text yet.
func wireFinding(sigID, fileID string, f sigscan.Finding) rxtypes.Finding {
	return rxtypes.Finding{
		Signature: sigID, File: fileID,
		StartLine: f.StartLine, EndLine: f.EndLine, StartOffset: f.StartOffset, EndOffset: f.EndOffset,
		TimeMS: f.TimeMS, Excerpt: f.Excerpt, ValueStart: f.ValueStart, ValueEnd: f.ValueEnd, Masked: f.Masked,
	}
}

// maskSlack is how many bytes past the line text limit a line is
// read, so a value that starts before the cut and ends after it is
// masked as a whole before the cut (sigscan.LineMasker.MaskLine). It is
// the scan's line view: a value a scan can match fits in it.
func maskSlack(opts TraceOptions) int {
	if lb := opts.Scan.Scan.LineBytes; lb > 0 {
		return lb
	}
	return sigscan.DefaultLineBytes
}

// maxContextLines bounds the lines asked for before and after a
// finding, far above any window a reader asks for, so a line number
// plus the window never overflows. The text budget bounds what is kept.
const maxContextLines = 1 << 30

// byteOrderMark is the UTF-8 byte-order mark. A scan's line view of a
// text's first line leaves it out (offsets still count it), so the
// text of line 1 is masked without it: an anchor at the line's start
// matches there as it did in the scan.
var byteOrderMark = []byte{0xEF, 0xBB, 0xBF}

// traceText fills the findings' text file by file, in the one order,
// within one budget for the whole answer.
type traceText struct {
	opts      TraceOptions
	masker    *sigscan.LineMasker
	readSpans func(ctx context.Context, req samples.SpansRequest, visit func(int, samples.SpanLine) samples.SpanAction) error
	// remaining is what is left of the budget; spent says it ran out
	// at an earlier finding: every later finding loses its text.
	remaining int64
	spent     bool
	// cut holds the lines the line text limit cut, of each finding that
	// kept its text and has one.
	cut map[output.FindingKey]output.CutLines
}

// findingText is one finding's text while it is read.
type findingText struct {
	before, lines, after []string
	// cut says which of those the line text limit cut.
	cut output.CutLines
	// cost is the bytes of text taken so far; masked says a mask or a
	// replacement is in it; complete says its last line came.
	cost     int64
	masked   bool
	complete bool
}

// fill reads the text of one file's findings and sets it on them: the
// lines of each finding and the lines asked for around it, each masked
// and cut (maskedLine), until the budget runs out.
//
// The budget is taken in the one order: finding k keeps its text when
// the text of findings 1..k together, from the first file on, fits;
// each line counts its bytes and one more for its line break.
// The finding at which it runs out and every later one lose their text
// and are marked lines_truncated. The spans of one file are read in
// one pass (samples.ReadLineSpans), and spans that overlap are read
// together, so a finding's text is complete only at its last line;
// which findings fit is decided as the text comes: once the text taken
// by findings 1..k is more than the budget, finding k cannot fit
// whatever comes later (text only grows), so it is dropped at once and
// its text let go. The text held is thus at most the budget plus the
// line being read, and the pass stops as soon as no finding that still
// fits wants a line.
func (t *traceText) fill(ctx context.Context, ff *fileFindings) error {
	if t.spent || len(ff.findings) == 0 {
		t.truncateFrom(ff.findings, 0)
		return nil
	}
	// SECURITY: a read without the scanned end would go to the end of
	// the file as it is now (samples.SpansRequest.TextLines 0), past the
	// text the masked ranges describe.
	if ff.text.lines <= 0 {
		return fmt.Errorf("%s: %w", ff.file.File.Path(), ErrNoScannedEnd)
	}
	n := len(ff.findings)
	texts := make([]findingText, n)
	spans := make([]samples.LineSpan, n)
	for i, f := range ff.findings {
		spans[i] = samples.LineSpan{FirstLine: f.StartLine, LastLine: f.EndLine, StartOffset: f.StartOffset}
	}
	// fits is the number of findings, from the first, whose text still
	// fits; taken is the text of those findings, and complete how many
	// of them have their whole text.
	fits, taken, complete := n, int64(0), 0
	// The current line masked, kept while the spans that share the line
	// take it.
	var cached struct {
		number int64
		shown  sigscan.MaskedText
	}
	visit := func(i int, line samples.SpanLine) samples.SpanAction {
		if i >= fits {
			return samples.SpanDone
		}
		if cached.number != line.Number {
			cached.number = line.Number
			cached.shown = t.maskedLine(line, ff.text.ranges)
		}
		f, ft := &ff.findings[i], &texts[i]
		text, masked := cached.shown.Text, cached.shown.Masked
		switch {
		case line.Number < f.StartLine:
			ft.cut.Before = appendIfCut(ft.cut.Before, len(ft.before), cached.shown.Cut)
			ft.before = append(ft.before, text)
		case line.Number > f.EndLine:
			ft.cut.After = appendIfCut(ft.cut.After, len(ft.after), cached.shown.Cut)
			ft.after = append(ft.after, text)
		default:
			ft.cut.Lines = appendIfCut(ft.cut.Lines, len(ft.lines), cached.shown.Cut)
			ft.lines = append(ft.lines, text)
		}
		// A line costs its text and one byte for its line break, so even
		// empty lines spend the budget and the lines handed over stay
		// bounded by it.
		cost := int64(len(text)) + 1
		ft.cost += cost
		ft.masked = ft.masked || masked
		if !ft.complete && line.Number >= f.EndLine+int64(min(max(t.opts.After, 0), maxContextLines)) {
			ft.complete = true
			complete++
		}
		taken += cost
		// Text only grows, so the first finding whose text no longer
		// fits is found by walking back from the end of those that did.
		for taken > t.remaining {
			fits--
			taken -= texts[fits].cost
			if texts[fits].complete {
				complete--
			}
			texts[fits] = findingText{}
		}
		switch {
		case i >= fits:
			return samples.SpanDone
		case fits < n && complete == fits:
			// Every finding that fits has its text, and none after them
			// can: nothing more to read.
			return samples.StopReading
		}
		return samples.SpanContinue
	}
	req := samples.SpansRequest{
		Source: ff.file.File.Pinned(), Kind: ff.file.File.Kind(), Spans: spans,
		Before: min(t.opts.Before, maxContextLines), After: min(t.opts.After, maxContextLines),
		KeepBytes:   max(t.opts.LineTextBytes, 0) + maskSlack(t.opts),
		IndexLoader: t.opts.IndexLoader,
		// SECURITY: nothing past the text the scan read: a log that grew
		// since holds lines in no masked range (the rest of a key block
		// open at the end, say).
		TextLines: ff.text.lines, TextBytes: ff.text.bytes,
	}
	if err := t.readSpans(ctx, req, visit); err != nil {
		return err
	}
	for i := range fits {
		f, ft := &ff.findings[i], &texts[i]
		f.Before, f.Lines, f.After = ft.before, ft.lines, ft.after
		f.Masked = f.Masked || ft.masked
		if len(ft.cut.Before)+len(ft.cut.Lines)+len(ft.cut.After) > 0 {
			if t.cut == nil {
				t.cut = map[output.FindingKey]output.CutLines{}
			}
			t.cut[output.KeyOf(f)] = ft.cut
		}
	}
	t.remaining -= taken
	if fits < n {
		t.spent = true
		t.truncateFrom(ff.findings, fits)
	}
	return nil
}

// truncateFrom marks findings[from:] as past the budget: no text, and
// lines_truncated.
func (t *traceText) truncateFrom(findings []rxtypes.Finding, from int) {
	for i := from; i < len(findings); i++ {
		findings[i].Before, findings[i].Lines, findings[i].After = nil, nil, nil
		findings[i].LinesTruncated = true
	}
}

// maskedLine is a line of the file as a finding's text shows it: masked
// by every redacting signature (sigscan.LineMasker), valid UTF-8, cut
// to the line text limit on a character boundary; line 1 without its
// byte-order mark. masked says a mask is in it.
//
// SECURITY: a line in one of ranges, the body of a redacting block or
// run (a PEM key's base64 lines), shows only its length: in the lines
// of any finding and in the lines before and after one alike.
func (t *traceText) maskedLine(line samples.SpanLine, ranges [][2]int64) sigscan.MaskedText {
	if sigscan.InMaskedRanges(ranges, line.Number) {
		return sigscan.MaskedText{Text: sigscan.MaskedLineText(line.Length), Masked: true}
	}
	text := line.Text
	if line.Number == 1 {
		text = bytes.TrimPrefix(text, byteOrderMark)
	}
	shown := t.masker.MaskLineShown(text, max(t.opts.LineTextBytes, 0))
	// The read keeps only the bytes the text can show; a line longer
	// than that was cut before the masker saw it.
	shown.Cut = shown.Cut || line.Length > int64(len(line.Text))
	return shown
}

// appendIfCut appends the index k to cut when the line at k was cut.
func appendIfCut(cut []int, k int, isCut bool) []int {
	if isCut {
		return append(cut, k)
	}
	return cut
}
