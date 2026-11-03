package clicommand

import (
	"bufio"
	"io"
	"strings"
	"testing"
	"time"
)

// A silent input whose timer fires writes the hint once. The timer here
// fires at once; the test waits for the hint by reading it.
func TestSilenceHint_ASilentInputGetsTheHint(t *testing.T) {
	silent, keepOpen := io.Pipe()
	defer func() { _ = keepOpen.Close() }()
	hints, out := io.Pipe()
	h := startSilenceHint(silent, 0, out)
	defer h.Stop()

	line, err := bufio.NewReader(hints).ReadString('\n')
	if err != nil || line != stdinHint {
		t.Errorf("hint: %q, %v", line, err)
	}
}

// A byte read before the timer fires cancels the hint: the timer is
// stopped, so it never fires. An hour-long timer cannot fire during the
// test either way; what the test checks is that Read stopped it.
func TestSilenceHint_AByteReadCancelsTheHint(t *testing.T) {
	var out strings.Builder
	h := startSilenceHint(strings.NewReader("a ERROR b\n"), time.Hour, &out)
	if _, err := io.ReadAll(h); err != nil {
		t.Fatal(err)
	}
	if h.timer.Stop() {
		t.Error("the timer was still running after the first byte was read")
	}
	if out.Len() != 0 {
		t.Errorf("hint written: %q", out.String())
	}
}
