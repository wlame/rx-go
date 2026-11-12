package compression

import (
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"io"
	"testing"
)

// gzipOf is text as one gzip member.
func gzipOf(t *testing.T, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// bzip2Streams are bzip2 streams of invented lines, made once with
// `bzip2 -9 -c` (Go has no bzip2 writer).
var bzip2Streams = map[string]string{
	"LINE 1\n": "425a6839314159265359c00958b6000002dc0000104000200002252000220c9b421804d8428bb9229c28486004ac5b00",
	"LINE 2\n": "425a6839314159265359b2e20765000002dc0000104000100002252000220c9b421804d8428bb9229c2848597103b280",
}

// bzip2Of is text as one bzip2 stream, from bzip2Streams.
func bzip2Of(t *testing.T, text string) []byte {
	t.Helper()
	b, err := hex.DecodeString(bzip2Streams[text])
	if err != nil || len(b) == 0 {
		t.Fatalf("no canned bzip2 stream for %q", text)
	}
	return b
}

// readNoting reads file in format whole and returns its text, the read's
// error text ("" for none) and where the trailing bytes start (-1 for
// none noted).
func readNoting(t *testing.T, file []byte, format Format) (text, errText string, trailingAt int64) {
	t.Helper()
	rc, err := NewReader(io.NopCloser(bytes.NewReader(file)), format)
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	defer func() { _ = rc.Close() }()
	got, err := io.ReadAll(rc)
	if err != nil {
		errText = err.Error()
	}
	trailingAt = -1
	if at, ok := TrailingAt(rc); ok {
		trailingAt = at
	}
	return string(got), errText, trailingAt
}

func concat(parts ...[]byte) []byte { return bytes.Join(parts, nil) }

func TestGzipBytesAfterTheLastMemberEndTheTextAndAreNoted(t *testing.T) {
	two := concat(gzipOf(t, "LINE 1\n"), gzipOf(t, "LINE 2\n"))
	tails := [][]byte{
		[]byte("garbage\n"),
		make([]byte, 512),
		make([]byte, 9),
		{0x1f},
		[]byte("\x1f\x00 not a member"),
	}
	for _, tail := range tails {
		text, errText, at := readNoting(t, concat(two, tail), FormatGzip)
		if text != "LINE 1\nLINE 2\n" || errText != "" || at != int64(len(two)) {
			t.Errorf("tail %q: got (%q, %q, %d), want the two lines, no error, trailing at %d",
				tail, text, errText, at, len(two))
		}
	}
	text, errText, at := readNoting(t, two, FormatGzip)
	if text != "LINE 1\nLINE 2\n" || errText != "" || at != -1 {
		t.Errorf("no tail: got (%q, %q, %d)", text, errText, at)
	}
}

func TestGzipAMemberHeaderAfterTheLastMemberIsReadAsAMember(t *testing.T) {
	member := gzipOf(t, "LINE 1\n")
	// The magic and a method other than deflate: a header Go refuses.
	otherMethod := concat(member, []byte{0x1f, 0x8b, 7, 0, 0, 0, 0, 0, 0, 3})
	text, errText, at := readNoting(t, otherMethod, FormatGzip)
	if text != "LINE 1\n" || errText != "gzip: invalid header" || at != -1 {
		t.Errorf("other method: got (%q, %q, %d)", text, errText, at)
	}
	// A second member cut short is a decode error, not trailing data.
	second := gzipOf(t, "LINE 2\n")
	cut := concat(member, second[:len(second)-4])
	text, errText, at = readNoting(t, cut, FormatGzip)
	if errText != "unexpected EOF" || at != -1 || text[:7] != "LINE 1\n" {
		t.Errorf("cut member: got (%q, %q, %d)", text, errText, at)
	}
}

func TestBzip2BytesAfterTheLastStreamEndTheTextAndAreNoted(t *testing.T) {
	two := concat(bzip2Of(t, "LINE 1\n"), bzip2Of(t, "LINE 2\n"))
	tails := [][]byte{
		[]byte("garbage\n"),
		make([]byte, 512),
		{0},
		[]byte("XY"),
		[]byte("BZ"),
		[]byte("BZh"),
		[]byte("BZx9"),
		[]byte("BZh0 not a stream"),
	}
	for _, tail := range tails {
		text, errText, at := readNoting(t, concat(two, tail), FormatBz2)
		if text != "LINE 1\nLINE 2\n" || errText != "" || at != int64(len(two)) {
			t.Errorf("tail %q: got (%q, %q, %d), want the two lines, no error, trailing at %d",
				tail, text, errText, at, len(two))
		}
	}
	text, errText, at := readNoting(t, two, FormatBz2)
	if text != "LINE 1\nLINE 2\n" || errText != "" || at != -1 {
		t.Errorf("no tail: got (%q, %q, %d)", text, errText, at)
	}
}

func TestBzip2AStreamHeaderAfterTheLastStreamIsReadAsAStream(t *testing.T) {
	stream := bzip2Of(t, "LINE 1\n")
	text, errText, at := readNoting(t, concat(stream, []byte("BZh9")), FormatBz2)
	if text != "LINE 1\n" || errText == "" || at != -1 {
		t.Errorf("a stream header without a block: got (%q, %q, %d)", text, errText, at)
	}
	// The file's first stream is still checked as Go checks it.
	for _, c := range []struct{ file, want string }{
		{"XYh9", "bzip2 data invalid: bad magic value"},
		{"BZh0", "bzip2 data invalid: invalid compression level"},
	} {
		if _, errText, _ := readNoting(t, []byte(c.file), FormatBz2); errText != c.want {
			t.Errorf("%q: error %q, want %q", c.file, errText, c.want)
		}
	}
}
