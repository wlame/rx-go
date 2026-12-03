package seekable_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/wlame/rx-go/internal/seekable"
	"github.com/wlame/rx-go/internal/testutil/counting"
	"github.com/wlame/rx-go/internal/testutil/seekablefile"
)

// A reader that skips to a frame gives the text from that frame's first
// byte on, forward past frames it never reads and back again; the frame
// after the last one is the end of the text.
func TestTextReader_SkipToFrame(t *testing.T) {
	text := []byte("first frame\nsecond frame\nthird frame\nlast")
	frames := seekablefile.SplitEvery(text, 12)
	data := seekablefile.Encode(t, frames)
	table, err := seekable.ReadSeekTable(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	counted := counting.NewReaderAt(bytes.NewReader(data))
	r := seekable.NewTextReader(counted, table)
	defer func() { _ = r.Close() }()
	if _, err := io.ReadFull(r, make([]byte, 5)); err != nil {
		t.Fatal(err)
	}
	counted.Reset()
	for _, frame := range []int{2, 0, len(frames) - 1, len(frames)} {
		r.SkipToFrame(frame)
		want := []byte{}
		for _, f := range frames[frame:] {
			want = append(want, f...)
		}
		got, err := io.ReadAll(r)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("from frame %d: %q, %v, want %q", frame, got, err, want)
		}
		if frame == 2 {
			var later int64
			for _, f := range table.Frames[2:] {
				later += f.CompressedSize
			}
			if counted.Load() != later {
				t.Errorf("skipping to frame 2 read %d bytes, the frames from there hold %d", counted.Load(), later)
			}
		}
	}
}
