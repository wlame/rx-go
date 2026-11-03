package clicommand

import (
	"io"
	"sync/atomic"
	"time"
)

// stdinHintAfter is how long a read of standard input that no path asked
// for may stay silent before stdinHint is written.
const stdinHintAfter = time.Second

// stdinHint is written once on stderr when `rx PATTERN`, given no path,
// reads standard input and nothing has arrived after stdinHintAfter: a
// forgotten path otherwise looks like a hang. The read goes on.
const stdinHint = "Hint: no PATH given, so rx is reading the text to search from standard input; " +
	"pass a PATH to search files, or '-' to read standard input on purpose\n"

// silenceHint reads r and writes stdinHint to out once when no byte has
// arrived by the time its timer fires. The first byte read, or Stop,
// cancels the hint.
type silenceHint struct {
	r io.Reader
	// arrived is set by the first read that returns a byte, or by Stop.
	// Go note: an atomic, because the timer's function runs on a
	// goroutine of its own and reads it while Read may set it.
	arrived atomic.Bool
	timer   *time.Timer
}

// startSilenceHint wraps r in a silenceHint whose timer fires after
// after.
func startSilenceHint(r io.Reader, after time.Duration, out io.Writer) *silenceHint {
	h := &silenceHint{r: r}
	// Go note: time.AfterFunc runs the function once, on its own
	// goroutine, when the duration has passed, unless Stop came first.
	h.timer = time.AfterFunc(after, func() {
		if !h.arrived.Load() {
			_, _ = io.WriteString(out, stdinHint)
		}
	})
	return h
}

// Read reads from the wrapped reader; the first byte it returns cancels
// the hint.
func (h *silenceHint) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	if n > 0 && !h.arrived.Swap(true) {
		h.timer.Stop()
	}
	return n, err
}

// Stop cancels the hint: the read has ended (an empty input closes at
// once) or was given up.
func (h *silenceHint) Stop() {
	h.arrived.Store(true)
	h.timer.Stop()
}
