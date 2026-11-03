package clicommand

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// onFirstLine is a writer that runs then once, at the first line written
// to it, and keeps everything written.
type onFirstLine struct {
	text strings.Builder
	then func()
	ran  bool
}

func (w *onFirstLine) Write(p []byte) (int, error) {
	n, err := w.text.Write(p)
	if !w.ran && strings.Contains(w.text.String(), "\n") {
		w.ran = true
		w.then()
	}
	return n, err
}

// Each file's lines are printed as that file ends, before the next input
// is looked at: the second input is written only once the first file's
// `wrote` line has arrived, and it is found and compressed. Had the
// lines come only after the last file, the second input would have been
// missing when the run reached it.
func TestCompress_EachFilesLineIsPrintedBeforeTheNextInputIsRead(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "a.log")
	second := filepath.Join(dir, "b.log")
	if err := os.WriteFile(first, []byte("LINE 1 first\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := &onFirstLine{then: func() {
		if err := os.WriteFile(second, []byte("LINE 1 second\n"), 0o600); err != nil {
			t.Error(err)
		}
	}}

	err := runCompress(context.Background(), out, compressParams{
		paths: []string{first, second}, frameSize: "16K", level: 1, workers: 1, noIndex: true,
	})
	if err != nil {
		t.Fatalf("runCompress: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out.text.String(), "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "wrote "+first+".zst ") || !strings.HasPrefix(lines[1], "wrote "+second+".zst ") {
		t.Errorf("stdout:\n%s", out.text.String())
	}
}
