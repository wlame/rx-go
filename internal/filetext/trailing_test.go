package filetext

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/wlame/rx-go/internal/compression"
)

// A gzip file with bytes after its last member reads as the member's
// text through OpenNamed, every time, and the warning is logged once for
// the path and size; a whole file and Open (which names no path) log
// nothing.
func TestOpenNamed_TrailingBytesAreReadPastAndWarnedAboutOnce(t *testing.T) {
	var logged bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{
		// Leave out the time so the record compares as text.
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{}
			}
			return a
		},
	})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	const text = "LINE 1 a\nLINE 2 ERROR\nLINE 3 c\n"
	var member bytes.Buffer
	w := gzip.NewWriter(&member)
	_, _ = w.Write([]byte(text))
	_ = w.Close()
	withTail := append(bytes.Clone(member.Bytes()), "garbage\n"...)
	// A path unique to this test run, so a warning another test logged
	// for the same name and size cannot hide this one.
	path := t.TempDir() + "/t a.log.gz"

	readAll := func(data []byte, open func(io.ReaderAt, int64) (*Text, error)) string {
		f, size := writeFile(t, data)
		opened, err := open(f, size)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = opened.Close() }()
		got, err := io.ReadAll(opened)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		return string(got)
	}
	named := func(name string) func(io.ReaderAt, int64) (*Text, error) {
		return func(r io.ReaderAt, size int64) (*Text, error) {
			return OpenNamed(r, size, compression.FormatGzip, name)
		}
	}
	for range 2 {
		if got := readAll(withTail, named(path)); got != text {
			t.Errorf("text %q, want %q", got, text)
		}
	}
	if got := readAll(member.Bytes(), named(t.TempDir()+"/clean.log.gz")); got != text {
		t.Errorf("whole file: text %q", got)
	}
	if got := readAll(withTail, func(r io.ReaderAt, size int64) (*Text, error) {
		return Open(r, size, compression.FormatGzip)
	}); got != text {
		t.Errorf("Open: text %q", got)
	}

	want := fmt.Sprintf("level=WARN msg=compressed_trailing_data_ignored path=%q format=gzip offset=%d bytes=8\n",
		path, member.Len())
	if got := logged.String(); got != want {
		t.Errorf("log:\n%s\nwant:\n%s", strings.TrimSpace(got), strings.TrimSpace(want))
	}
}
