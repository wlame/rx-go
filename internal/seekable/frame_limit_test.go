package seekable

import (
	"bufio"
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/compression"
)

// framesWithin cuts text into frames of frameSize bytes run on to their
// line's end, each held to limit bytes of text where a line break lets
// it end there.
func framesWithin(t *testing.T, text string, frameSize, limit int) []string {
	t.Helper()
	source := newFrameCutter(bufio.NewReaderSize(strings.NewReader(text), 16), frameSize)
	source.textLimit = limit
	var frames []string
	for {
		frame, err := source.readFrame()
		if err != nil {
			t.Fatal(err)
		}
		if len(frame) == 0 {
			return frames
		}
		frames = append(frames, string(frame))
	}
}

func equalFrames(a, b []string) bool {
	return strings.Join(a, "|") == strings.Join(b, "|") && len(a) == len(b)
}

func TestFrameCutter_AFrameThatWouldPassTheLimitEndsAtItsLastLineBreakInsideIt(t *testing.T) {
	for _, c := range []struct {
		label            string
		text             string
		frameSize, limit int
		want             []string
	}{
		// Frames of 8 bytes run on to their line's end, but never past
		// 10 bytes of text while a line break inside the 10 can end them.
		{"cut inside the limit", "abc\ndefghij\nkl\nmnopq\n", 8, 10, []string{"abc\n", "defghij\n", "kl\nmnopq\n"}},
		// The bytes after the cut start the next frame.
		{"the rest starts the next frame", "ab\ncdefghijkl\n", 4, 6, []string{"ab\n", "cdefghijkl\n"}},
		// A frame inside the limit is cut as before.
		{"inside the limit", "ab\ncdef\ng\nh", 4, 100, []string{"ab\ncdef\n", "g\nh"}},
		// A line longer than the limit is one frame of its own.
		{"a line longer than the limit", "a\n0123456789012345\nb\n", 4, 8, []string{"a\n", "0123456789012345\n", "b\n"}},
	} {
		if got := framesWithin(t, c.text, c.frameSize, c.limit); !equalFrames(got, c.want) {
			t.Errorf("%s: frames %q, want %q", c.label, got, c.want)
		}
	}
}

// Lines of 100 bytes do not divide 128 MiB, so a frame of 128 MiB that ran
// on to the end of its line would hold 96 bytes too many; every frame
// stays within what rx decodes whole.
func TestEncodeStream_FramesAtTheLargestFrameSizeStayWithinWhatRxDecodesWhole(t *testing.T) {
	if testing.Short() {
		t.Skip("encodes 140 MB of text")
	}
	line := "LINE invented " + strings.Repeat("x", 85) + "\n"
	if len(line) != 100 {
		t.Fatalf("line of %d bytes", len(line))
	}
	text := []byte(strings.Repeat(line, 1_400_000))
	enc := NewEncoder(EncoderConfig{FrameSize: compression.WindowLimit, Level: 1, Workers: 2})
	var out bytes.Buffer
	table, err := enc.EncodeStream(context.Background(), bytes.NewReader(text), &out)
	if err != nil {
		t.Fatal(err)
	}
	var sum int64
	for _, f := range table.Frames {
		if f.DecompressedSize > compression.WindowLimit {
			t.Errorf("frame %d holds %d bytes of text", f.Index, f.DecompressedSize)
		}
		sum += f.DecompressedSize
	}
	if table.NumFrames != 2 || sum != int64(len(text)) {
		t.Errorf("%d frames of %d bytes in all, want 2 of %d", table.NumFrames, sum, len(text))
	}
}

// oneFrameFile is a seekable file holding text as one zstd frame,
// however large: the frame and its seek table, written the way another
// writer may write them (rx's own encoder ends a frame within
// compression.WindowLimit).
func oneFrameFile(t *testing.T, text []byte) []byte {
	t.Helper()
	enc, err := newZstdEncoderForWorker(1)
	if err != nil {
		t.Fatal(err)
	}
	frame := enc.EncodeAll(text, nil)
	_ = enc.Close()
	out := bytes.NewBuffer(frame)
	info := FrameInfo{CompressedSize: int64(len(frame)), DecompressedSize: int64(len(text))}
	if err := WriteSeekTable(out, []FrameInfo{info}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
