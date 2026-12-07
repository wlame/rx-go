package linetimes

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"

	"github.com/wlame/rx-go/internal/filekind"
	"github.com/wlame/rx-go/internal/filetext"
	"github.com/wlame/rx-go/internal/seekable"
)

// forwardRead is how many bytes a decoded text is read forward by at a
// time.
const forwardRead = 64 << 10

// ErrTextEnded is wrapped by the error of a read that found the text
// shorter than the lines asked for say: the file was truncated or
// replaced meanwhile.
var ErrTextEnded = errors.New("the text ended before a line asked for")

// Text is one file's text as a Walk reads it. Close releases its decoder.
//
// Go note: Text hides the two ways of reading behind one small interface
// (source), so the Walk is written once for every stored form.
type Text struct {
	src source
}

// source reads ranges of a text whose lower ends never go down past what
// was released.
type source interface {
	// release says no byte before floor is asked for again.
	release(floor int64)
	// read returns the text from..to, shorter at the text's end; from is
	// at or after the released floor. The bytes are borrowed: valid until
	// the next call.
	read(from, to int64) ([]byte, error)
	// close releases a decoder.
	close() error
}

// Open returns the text of the file r, size bytes long and of kind kind.
// path names the file in the warning filetext.OpenNamed logs. Nothing is
// read before a line is asked for, except what a compressed text's
// decoder reads to start. Open never closes r; the caller closes the Text
// and the file.
func Open(r io.ReaderAt, size int64, kind filekind.Kind, path string) (*Text, error) {
	switch {
	case !kind.IsCompressed():
		return &Text{src: &plainText{r: r, size: size}}, nil
	case kind.IsSeekable():
		return &Text{src: &forwardText{
			input: seekable.NewTextReader(r, kind.Table), frames: kind.Table.Frames[:kind.Table.NumFrames],
		}}, nil
	}
	decoded, err := filetext.OpenNamed(r, size, kind.Format, path)
	if err != nil {
		return nil, err
	}
	return &Text{src: &forwardText{input: decoded}}, nil
}

// Close releases the text's decoder. It does not close the file.
func (t *Text) Close() error { return t.src.close() }

// plainText reads a plain file: each range where it lies.
type plainText struct {
	r    io.ReaderAt
	size int64
	buf  []byte
}

func (p *plainText) release(int64) {}

func (p *plainText) close() error { return nil }

func (p *plainText) read(from, to int64) ([]byte, error) {
	to = min(to, p.size)
	if from >= to {
		return nil, nil
	}
	p.buf = slices.Grow(p.buf[:0], int(to-from))[:to-from]
	n, err := p.r.ReadAt(p.buf, from)
	// Go note: ReadAt returns io.EOF with the bytes it read when the file
	// ends inside the range; those bytes are the answer.
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read at %d: %w", from, err)
	}
	return p.buf[:n], nil
}

// forwardText reads a decoded text forward, keeping its bytes from the
// released floor on.
type forwardText struct {
	// input gives the text's bytes from position end() on.
	input io.ReadCloser
	// frames are the frames of a seekable zstd file, whose reader input
	// then is; nil for a stream.
	frames []seekable.FrameInfo
	// kept is the text from keptFrom up to where the input is.
	kept     []byte
	keptFrom int64
	floor    int64
	// ended says the input gave all of the text.
	ended bool
	// failed is the error the input ended with after its last bytes; nil
	// while it gives more. Those bytes are text like any other, so the
	// error is returned only by a read that needs more.
	failed error
}

func (f *forwardText) close() error { return f.input.Close() }

// end is where the input is: the position of its next byte.
func (f *forwardText) end() int64 { return f.keptFrom + int64(len(f.kept)) }

func (f *forwardText) release(floor int64) {
	if floor <= f.floor {
		return
	}
	f.floor = floor
	// Go note: reslicing drops the bytes before the floor without moving
	// the rest. They are freed when the slice next grows past its array:
	// only the bytes still held are copied to the new one.
	dead := min(max(floor-f.keptFrom, 0), int64(len(f.kept)))
	f.kept = f.kept[dead:]
	f.keptFrom += dead
}

func (f *forwardText) read(from, to int64) ([]byte, error) {
	if f.end() < f.floor {
		if err := f.skipTo(f.floor); err != nil {
			return nil, err
		}
	}
	for !f.ended && f.end() < to {
		want := max(int(to-f.end()), forwardRead)
		f.kept = slices.Grow(f.kept, want)
		n, err := f.readInput(f.kept[len(f.kept) : len(f.kept)+want])
		f.kept = f.kept[:len(f.kept)+n]
		if err != nil {
			return nil, err
		}
	}
	held := int64(len(f.kept))
	lo, hi := min(max(from-f.keptFrom, 0), held), min(max(to-f.keptFrom, 0), held)
	return f.kept[min(lo, hi):hi], nil
}

// readInput reads the input's next bytes into p and marks the text's end.
//
// Go note: a Read may return bytes and an error in one call. The bytes are
// given back first, and the error by the next call.
func (f *forwardText) readInput(p []byte) (int, error) {
	if f.failed != nil {
		return 0, f.failed
	}
	n, err := f.input.Read(p)
	if errors.Is(err, io.EOF) {
		f.ended, err = true, nil
	}
	if err != nil && n > 0 {
		f.failed, err = err, nil
	}
	return n, err
}

// skipTo moves the input to pos, past bytes nobody asks for; no byte is
// kept when it is called. A seekable file goes on at the frame that holds
// pos when that frame lies ahead; the rest is read and dropped.
func (f *forwardText) skipTo(pos int64) error {
	if reader, ok := f.input.(*seekable.TextReader); ok {
		// Go note: sort.Search finds the first frame that ends after pos.
		frame := sort.Search(len(f.frames), func(i int) bool { return f.frames[i].DecompressedEnd() > pos })
		if frame < len(f.frames) && f.frames[frame].DecompressedOffset > f.end() {
			reader.SkipToFrame(frame)
			// An error of the frames passed over is not one of this frame.
			f.failed = nil
			f.keptFrom = f.frames[frame].DecompressedOffset
		}
	}
	f.kept = slices.Grow(f.kept[:0], forwardRead)
	for !f.ended && f.end() < pos {
		n, err := f.readInput(f.kept[:min(pos-f.end(), forwardRead)])
		if err != nil {
			return err
		}
		f.keptFrom += int64(n)
	}
	return nil
}
