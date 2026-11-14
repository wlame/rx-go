package trace

import (
	"bytes"
	"io"
	"math"
	"slices"
)

// A compressed stream is searched by one ripgrep, whose lines are cut
// into pieces the way rx-rust hands them on as it reads: once the text
// of the lines held reaches the piece size, every match whose window is
// read goes in a piece, and copies of the lines a later window may reach
// back to stay held. A piece is a part of the stream's read: a stream
// whose decoding is refused for its size after a piece keeps the matches
// of the pieces before the refusal (and the lines of their windows), and
// a line no pattern alone matches loses its piece and the later ones.
//
// rx-go cuts the pieces once the stream is read, from the lines in the
// order ripgrep reported them, which is where an online cut would fall.

// Piece sizes: RX_TRACE_PENDING_MB over twice the search's workers, at
// least pieceBytesMin and at most pieceBytesMax.
const (
	pieceBytesMin = 256 << 10
	pieceBytesMax = 4 << 20
)

// pieceBytes is the piece size of a search whose results may hold
// pendingBytes while waiting, read by workers workers.
func pieceBytes(pendingBytes int64, workers int) int {
	size := pendingBytes / int64(max(workers, 1)) / 2
	return int(min(max(size, pieceBytesMin), pieceBytesMax))
}

// pieceWorkers is the worker count the piece size is drawn from: the
// workers a search runs, at most the parts its files can be cut into
// as far as the plan tells (a compressed stream is one part, a plain
// file below RX_LARGE_FILE_MB its planned chunks; a larger plain file
// and a seekable file do not bound it), and at least one.
func pieceWorkers(files []SearchFile) int {
	parts := 0
	for _, file := range files {
		parts = addCapped(parts, partBound(file))
	}
	return max(min(workerLimit(), parts), 1)
}

// partBound is the most parts file's read can be cut into, as far as
// the plan tells before the file is read.
func partBound(file SearchFile) int {
	switch {
	case file.kind.IsSeekable():
		return math.MaxInt
	case file.kind.IsCompressed():
		return 1
	}
	info, err := file.src.Stat()
	if err != nil {
		return 1
	}
	if info.Size() >= largeFileThresholdBytes() {
		return math.MaxInt
	}
	return plannedChunks(info.Size())
}

// addCapped is a+b, at most math.MaxInt.
func addCapped(a, b int) int {
	if b > math.MaxInt-a {
		return math.MaxInt
	}
	return a + b
}

// streamCut is how a stream's lines are cut into pieces: the piece size,
// the context lines of a window, whether a cut line stops the cutting
// (several patterns: crediting a cut line reads the stream again from
// its start, so the lines from it on are credited once, with the
// stream's end), and where the text searched ends (a line starting at
// or past textEnd was not searched whole, and is no line of a piece).
type streamCut struct {
	limit              int
	before, after      int
	holdFromTheCutLine bool
	textEnd            int64
}

// streamPieces is how a stream's lines fell into pieces.
type streamPieces struct {
	// pieces is how many pieces were handed on.
	pieces int
	// handed is how many of the stream's matches (the first ones) went in
	// a piece.
	handed int
	// end is where the last line held when the last piece went ends: the
	// lines before it are what the pieces' windows hold.
	end int64
}

// heldLine is one line held for a piece, a match (match >= 0, its index)
// or a context line.
type heldLine struct {
	offset    int64
	text      int
	match     int
	truncated bool
}

// cutStreamPieces cuts a stream's matches and context lines, each in
// offset order, into pieces by cut, and sets each match's Part to the
// piece it went in (the pieces handed, for a match that went in none).
func cutStreamPieces(matches []MatchRaw, contexts []ContextRaw, cut streamCut) streamPieces {
	var out streamPieces
	var held []heldLine
	heldText := 0
	m, c := 0, 0
	for m < len(matches) || c < len(contexts) {
		var line heldLine
		var end int64
		if c >= len(contexts) || (m < len(matches) && matches[m].Offset <= contexts[c].Offset) {
			line = heldLine{offset: matches[m].Offset, text: len(matches[m].LineText), match: m, truncated: matches[m].LineTextTruncated}
			end = matches[m].End
			m++
		} else {
			line = heldLine{offset: contexts[c].Offset, text: len(contexts[c].LineText), match: -1}
			end = contexts[c].End
			c++
		}
		if line.offset >= cut.textEnd {
			break
		}
		held = append(held, line)
		heldText += line.text
		if heldText < cut.limit {
			continue
		}
		if cut.holdFromTheCutLine && slices.ContainsFunc(held, func(h heldLine) bool { return h.match >= 0 && h.truncated }) {
			continue
		}
		next, done, ok := splitPiece(held, cut.before, cut.after)
		if !ok {
			continue
		}
		for i := out.handed; i < out.handed+done; i++ {
			matches[i].Part = out.pieces
		}
		out.handed += done
		out.pieces++
		out.end = end
		held, heldText = next, 0
		for _, h := range held {
			heldText += h.text
		}
	}
	for i := out.handed; i < len(matches); i++ {
		matches[i].Part = out.pieces
	}
	return out
}

// splitPiece takes from the lines held (in offset order) the piece that
// may go now: every match with at least after lines held past it (its
// window is read). It returns the lines that stay held — the matches
// still waiting for their windows, and, as context lines, the before
// lines held before the first line still open, which a later window may
// reach back to — and how many matches went. ok is false when no match's
// window is read and no context line is held.
func splitPiece(held []heldLine, before, after int) (next []heldLine, done int, ok bool) {
	if len(held) <= after {
		return nil, 0, false
	}
	open := len(held) - after
	carryFrom := max(open-before, 0)
	contexts := 0
	for at, h := range held {
		switch {
		case h.match < 0:
			contexts++
			if at >= carryFrom {
				next = append(next, h)
			}
		case at < open:
			done++
			if at >= carryFrom {
				h.match = -1 // carried on as a line of a later window
				next = append(next, h)
			}
		default:
			next = append(next, h)
		}
	}
	if done == 0 && contexts == 0 {
		return nil, 0, false
	}
	return next, done, true
}

// lineEndCounter passes a stream's text on to w and keeps where the
// last line break written ends: a line starting there or later had not
// reached its end when the writing stopped.
type lineEndCounter struct {
	w io.Writer
	// written is the bytes w took; lineEnd the offset after the last
	// '\n' among them, 0 before the first.
	written, lineEnd int64
}

// Write writes p to w and moves the counts by what w took.
func (c *lineEndCounter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if i := bytes.LastIndexByte(p[:n], '\n'); i >= 0 {
		c.lineEnd = c.written + int64(i) + 1
	}
	c.written += int64(n)
	return n, err
}

// keptBeforeRefusal is what a stream refused after its pieces keeps: the
// matches that went in a piece, and the lines before the last piece's
// end as the lines of their windows (a match that went in none among
// them as a context line).
func keptBeforeRefusal(matches []MatchRaw, contexts []ContextRaw, pieces streamPieces) ([]MatchRaw, []ContextRaw) {
	var kept []ContextRaw
	for _, c := range contexts {
		if c.Offset < pieces.end {
			kept = append(kept, c)
		}
	}
	for _, m := range matches[pieces.handed:] {
		if m.Offset < pieces.end {
			kept = append(kept, matchAsContext(m))
		}
	}
	return matches[:pieces.handed], kept
}
