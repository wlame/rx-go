package trace

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/compression"
)

// A compressed stream's lines are cut into pieces as they are read, of
// RX_TRACE_PENDING_MB / (2 × workers) bytes of line text, from 256 KiB
// to 4 MiB. A stream refused for its size after a piece keeps the
// matches of the pieces before the refusal, numbered; one refused
// before its first piece keeps nothing.

// rawZstdFrame is a zstd frame of raw blocks holding content, whose
// header declares a window of 2^windowLog bytes, with no content size
// and no checksum.
func rawZstdFrame(windowLog int, content []byte) []byte {
	const maxBlock = 128 << 10
	frame := []byte{0x28, 0xb5, 0x2f, 0xfd, 0x00, byte((windowLog - 10) << 3)}
	for start := 0; ; start += maxBlock {
		end := min(start+maxBlock, len(content))
		header := (end - start) << 3
		if end == len(content) {
			header |= 1
		}
		frame = append(frame, byte(header), byte(header>>8), byte(header>>16))
		frame = append(frame, content[start:end]...)
		if end == len(content) {
			return frame
		}
	}
}

// lateWindowStream is a zstd stream of a first frame holding text, cut
// at head bytes (mid-line), then a frame declaring a 256 MiB window,
// which the decoder refuses.
func lateWindowStream(text []byte, head int) []byte {
	return append(rawZstdFrame(21, text[:head]), rawZstdFrame(28, text[head:head+64])...)
}

// probeLines is "line <n> NEEDLE …" for n from 1, every tenth with
// RARE, until it holds size bytes.
func probeLines(size int) []byte {
	var text []byte
	for n := 1; len(text) < size; n++ {
		extra := ""
		if n%10 == 0 {
			extra = " RARE"
		}
		text = append(text, fmt.Sprintf("line %d NEEDLE invented probe text%s\n", n, extra)...)
	}
	return text
}

// handedLines is how many lines of text a stream search for a pattern
// every line matches hands on in pieces of limit bytes before a
// refusal at end: a piece goes once the text of the lines held reaches
// limit, and nothing is held back without context.
func handedLines(text []byte, end, limit int) int {
	handed, held, n := 0, 0, 0
	for _, line := range bytes.SplitAfter(text[:end], []byte("\n")) {
		if !bytes.HasSuffix(line, []byte("\n")) {
			break // the line the refusal cut is never searched
		}
		n++
		held += len(line) - 1
		if held >= limit {
			handed, held = n, 0
		}
	}
	return handed
}

// heldAt is the lines at offsets 0..n-1, the ones in matches matched.
func heldAt(n int, matches ...int) []heldLine {
	var held []heldLine
	for at := range n {
		line := heldLine{offset: int64(at), text: 1, match: -1}
		for i, m := range matches {
			if m == at {
				line.match = i
			}
		}
		held = append(held, line)
	}
	return held
}

// offsetsOf is the offsets of held, and of its matches alone.
func offsetsOf(held []heldLine) (all, matched []int64) {
	for _, h := range held {
		all = append(all, h.offset)
		if h.match >= 0 {
			matched = append(matched, h.offset)
		}
	}
	return all, matched
}

func TestSplitPiece_KeepsBackTheMatchesWhoseWindowsAreNotReadAndCarriesTheLinesBefore(t *testing.T) {
	// Lines 0..9: matches at 2, 5, 8, 9; two lines before and after.
	next, done, ok := splitPiece(heldAt(10, 2, 5, 8, 9), 2, 2)
	// A match needs two lines past it: 8 and 9 wait; 2 and 5 go.
	if !ok || done != 2 {
		t.Fatalf("ok %v, %d matches went; want 2", ok, done)
	}
	// The two lines before the first one still open go on as context
	// lines, beside the two matches still open.
	all, matched := offsetsOf(next)
	if fmt.Sprint(all) != "[6 7 8 9]" || fmt.Sprint(matched) != "[8 9]" {
		t.Fatalf("held %v, matches %v; want [6 7 8 9] and [8 9]", all, matched)
	}
	// With no context every match goes, and nothing is carried.
	next, done, ok = splitPiece(heldAt(6, 2, 5), 0, 0)
	if !ok || done != 2 || len(next) != 0 {
		t.Fatalf("ok %v, %d went, %d held; want 2 and none", ok, done, len(next))
	}
	// Fewer lines than after: nothing can go.
	if _, _, ok := splitPiece(heldAt(1, 0), 0, 2); ok {
		t.Fatal("a piece went with fewer lines than the window after")
	}
}

func TestStreamPieces_ARefusalAfterAPieceKeepsThePiecesBefore(t *testing.T) {
	requireRipgrep(t)
	t.Setenv("RX_TRACE_PENDING_MB", "1")
	t.Setenv("RX_WORKERS", "1")
	text := probeLines(3 << 20)
	const head = 2 << 20
	path := writeFixture(t, "late.zst", lateWindowStream(text, head))

	resp := traceOnce(t, path, []string{"NEEDLE"}, Options{NoCache: true})

	want := handedLines(text, head, 512<<10)
	if want == 0 || len(resp.Matches) != want {
		t.Fatalf("%d matches, want the %d lines of the pieces handed on", len(resp.Matches), want)
	}
	for i, m := range resp.Matches {
		if m.AbsoluteLineNumber != i+1 || lineNumberFromText(t, *m.LineText) != i+1 {
			t.Fatalf("match %d: line %d, text %q", i, m.AbsoluteLineNumber, *m.LineText)
		}
	}
	reason := partWayReason(compression.TooLargeToDecodeReason)
	requireSkipReasons(t, resp, map[string]string{path: reason})
}

// The pieces are the same with context lines, and each kept match has
// its whole window.
func TestStreamPieces_ARefusalKeepsTheWindowsOfThePiecesBefore(t *testing.T) {
	requireRipgrep(t)
	t.Setenv("RX_TRACE_PENDING_MB", "1")
	t.Setenv("RX_WORKERS", "1")
	text := probeLines(3 << 20)
	path := writeFixture(t, "late.zst", lateWindowStream(text, 2<<20))

	resp := traceOnce(t, path, []string{"RARE"}, Options{NoCache: true, ContextBefore: 2, ContextAfter: 3})

	if len(resp.Matches) == 0 || len(resp.SkipReasons) != 1 || !strings.HasSuffix(resp.SkipReasons[0].Reason, "; the matches before the failure are kept") {
		t.Fatalf("%d matches, skip_reasons %+v: want the pieces before the refusal", len(resp.Matches), resp.SkipReasons)
	}
	for i, m := range resp.Matches {
		if m.AbsoluteLineNumber != 10*(i+1) {
			t.Fatalf("match %d is line %d, want %d", i, m.AbsoluteLineNumber, 10*(i+1))
		}
	}
	for key, lines := range resp.ContextLines {
		if len(lines) != 6 {
			t.Fatalf("%s: %d window lines, want 6", key, len(lines))
		}
		for _, line := range lines {
			if line.AbsoluteLineNumber != lineNumberFromText(t, line.LineText) {
				t.Fatalf("%s: line %d holds %q", key, line.AbsoluteLineNumber, line.LineText)
			}
		}
	}
}

// Sparse matches hold too little text for a piece: the refusal keeps
// nothing, and the reason is the refusal's alone.
func TestStreamPieces_ARefusalBeforeTheFirstPieceKeepsNothing(t *testing.T) {
	requireRipgrep(t)
	t.Setenv("RX_TRACE_PENDING_MB", "1")
	t.Setenv("RX_WORKERS", "1")
	text := probeLines(3 << 20)
	path := writeFixture(t, "late.zst", lateWindowStream(text, 2<<20))

	resp := traceOnce(t, path, []string{"line [0-9]*00 "}, Options{NoCache: true})

	if len(resp.Matches) != 0 {
		t.Fatalf("%d matches, want none", len(resp.Matches))
	}
	requireSkipReasons(t, resp, map[string]string{path: compression.TooLargeToDecodeReason})
}

// With several patterns, a cut line is credited by reading the stream
// again from its start, so no piece is handed on from the first cut
// line held: a refusal keeps only the pieces before it.
func TestStreamPieces_SeveralPatternsHandNoPieceFromTheFirstCutLine(t *testing.T) {
	requireRipgrep(t)
	t.Setenv("RX_TRACE_PENDING_MB", "1")
	t.Setenv("RX_WORKERS", "1")
	setLineLimits(t, 1000, 100)
	text := probeLines(3 << 20)
	// A long NEEDLE line after the first piece's worth of text.
	at := bytes.IndexByte(text[700<<10:], '\n') + 700<<10 + 1
	long := []byte("line long NEEDLE " + strings.Repeat("y", 2000) + "\n")
	text = append(append(append([]byte{}, text[:at]...), long...), text[at:]...)
	path := writeFixture(t, "late.zst", lateWindowStream(text, 2<<20))

	resp := traceOnce(t, path, []string{"NEEDLE", "RARE"}, Options{NoCache: true})

	if len(resp.Matches) == 0 || len(resp.SkipReasons) != 1 || !strings.HasSuffix(resp.SkipReasons[0].Reason, "; the matches before the failure are kept") {
		t.Fatalf("%d matches, skip_reasons %+v: want the pieces before the cut line", len(resp.Matches), resp.SkipReasons)
	}
	for _, m := range resp.Matches {
		if m.Offset >= int64(at) {
			t.Fatalf("match at offset %d is past the cut line at %d", m.Offset, at)
		}
	}
}
