package linetimes

import (
	"bytes"
	"errors"
	"testing"
)

// errDamaged is the error of a damaged stream.
var errDamaged = errors.New("the stream is damaged")

// damagedText is the decoder of a stream damaged after text: it gives its
// last bytes and the error in one call, as an io.Reader may.
type damagedText struct{ text *bytes.Reader }

func (d damagedText) Read(p []byte) (int, error) {
	n, _ := d.text.Read(p)
	if d.text.Len() == 0 {
		return n, errDamaged
	}
	return n, nil
}

func (d damagedText) Close() error { return nil }

// The text a decoder gave before it failed is read like any other, however
// far ahead the reader was: the error is that of the first range the text
// does not cover, and of every later one.
func TestForwardText_TheTextBeforeADecodersErrorIsRead(t *testing.T) {
	text := bytes.Repeat([]byte("0123456789"), 10_000)
	for name, skipped := range map[string]int64{"from the start": 0, "past skipped bytes": 70_000} {
		t.Run(name, func(t *testing.T) {
			f := &forwardText{input: damagedText{bytes.NewReader(text)}}
			f.release(skipped)
			for from := skipped; from+100 <= int64(len(text)); from += 100 {
				got, err := f.read(from, from+100)
				if err != nil || !bytes.Equal(got, text[from:from+100]) {
					t.Fatalf("read(%d, %d) = %q, %v", from, from+100, got, err)
				}
			}
			for range 2 {
				if _, err := f.read(int64(len(text))-10, int64(len(text))+1); !errors.Is(err, errDamaged) {
					t.Errorf("a read past the damage: error %v, want the decoder's", err)
				}
			}
		})
	}
}
