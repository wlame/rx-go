package clicommand

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"sync/atomic"

	"github.com/wlame/rx-go/internal/trace"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// `rx trace --json` writes its document as the search settles: the
// answer's head and its matches as they settle, the rest once the search
// ends. Nothing is written before the first match, so a search that fails
// before it prints nothing. A first SIGINT or SIGTERM before the first
// byte stops the search and nothing is printed (exit 5); after it, the
// search stops reading, the document is finished with what it settled,
// the files not finished listed as interrupted, and the run exits 5. A
// document is never cut in half. The document is the one writeTraceJSON
// writes but for the order of its keys.

// The states of a writeGate.
const (
	gateNotWritten int32 = iota // nothing written yet
	gateWriting                 // the first byte is written, or about to be
	gateCancelled               // a signal came first: nothing is written
)

// writeGate decides between a signal and the first write of a document:
// one compare-and-swap, so a search is either canceled with nothing
// written or never canceled. Safe for concurrent use.
type writeGate struct {
	state atomic.Int32
}

// begin reports whether the document may be written: true for the first
// write unless a signal came first, and for every write after it.
func (g *writeGate) begin() bool {
	return g.state.CompareAndSwap(gateNotWritten, gateWriting) || g.state.Load() == gateWriting
}

// signal is a first signal's effect: cancel the search when nothing is
// written, stop its reading when the document has begun.
func (g *writeGate) signal(cancel, stopReading func()) {
	if g.state.CompareAndSwap(gateNotWritten, gateCancelled) {
		cancel()
		return
	}
	if g.state.Load() == gateWriting {
		stopReading()
	}
}

// afterSignalHandled, when set, runs once a signal was turned into a
// cancel or a stop of the reading. A test seam; production code leaves it
// nil.
var afterSignalHandled func()

// watchSignals turns the end of ctx (a first SIGINT or SIGTERM, see
// cmd/rx) into gate.signal for as long as the search runs. The returned
// function ends the watch; call it once the search has returned.
func watchSignals(ctx context.Context, gate *writeGate, cancel, stopReading func()) (endWatch func()) {
	searchDone := make(chan struct{})
	watching := make(chan struct{})
	// Go note: the goroutine waits for whichever comes first, the signal
	// or the end of the search; endWatch waits for it to return, so no
	// cancel or stop runs after the search is over.
	go func() {
		defer close(watching)
		select {
		case <-ctx.Done():
			gate.signal(cancel, stopReading)
			if afterSignalHandled != nil {
				afterSignalHandled()
			}
		case <-searchDone:
		}
	}()
	return func() {
		close(searchDone)
		<-watching
	}
}

// streamedTraceJSON writes a trace answer's document as the search
// settles (trace.Options.Settled), then finishes it from the answer.
// Settled runs on the search's goroutine, and finish after the search
// returned, so the writer needs no lock of its own.
type streamedTraceJSON struct {
	out  io.Writer
	gate *writeGate
	// begun is set once the head is written; written counts the matches.
	begun   bool
	written int
	// err is the first write error: the rest of the document is not
	// written, and finish returns it.
	err error
}

// headKeys are the answer's keys written before its matches, in order.
var headKeys = []string{"request_id", "path", "patterns", "files"}

// settled writes matches, after the document's head for the first ones.
// It writes nothing once a signal came first (the search is being
// canceled) or a write failed.
func (s *streamedTraceJSON) settled(head trace.AnswerHead, matches []rxtypes.Match) {
	if s.err != nil || len(matches) == 0 {
		return
	}
	if !s.begun {
		if !s.gate.begin() {
			return
		}
		s.begun = true
		values := []any{head.RequestID, head.Path, head.Patterns, head.Files}
		var b bytes.Buffer
		b.WriteString("{")
		for i, key := range headKeys {
			if err := writeField(&b, i > 0, key, values[i]); err != nil {
				s.err = err
				return
			}
		}
		b.WriteString(",\n  \"matches\": [")
		s.write(b.Bytes())
	}
	for _, m := range matches {
		encoded, err := json.MarshalIndent(m, "    ", "  ")
		if err != nil {
			s.err = fmt.Errorf("encode json: %w", err)
			return
		}
		sep := ",\n    "
		if s.written == 0 {
			sep = "\n    "
		}
		s.write(append([]byte(sep), encoded...))
		s.written++
	}
}

// finish writes the rest of the answer: the whole document when nothing
// was written while the search ran, otherwise every key after the
// matches. resp's matches must be the ones written.
func (s *streamedTraceJSON) finish(resp *rxtypes.TraceResponse) error {
	if s.err != nil {
		return s.err
	}
	if !s.begun {
		if !s.gate.begin() {
			return context.Canceled
		}
		return writeTraceJSON(s.out, resp)
	}
	if s.written != len(resp.Matches) {
		return fmt.Errorf("encode json: %d matches written while the search ran, the answer holds %d", s.written, len(resp.Matches))
	}
	tail, err := tailFields(resp)
	if err != nil {
		return err
	}
	s.write(append([]byte("\n  ]"), tail...))
	s.write([]byte("\n}\n"))
	return s.err
}

// write writes p, keeping the first error.
func (s *streamedTraceJSON) write(p []byte) {
	if s.err != nil {
		return
	}
	if _, err := s.out.Write(p); err != nil {
		s.err = fmt.Errorf("write json: %w", err)
	}
}

// writeField writes one key and its value as writeTraceJSON's encoder
// indents them at the top level, after a comma when comma is set.
func writeField(b *bytes.Buffer, comma bool, key string, value any) error {
	encoded, err := json.MarshalIndent(value, "  ", "  ")
	if err != nil {
		return fmt.Errorf("encode json: %w", err)
	}
	if comma {
		b.WriteString(",")
	}
	b.WriteString("\n  " + strconv.Quote(key) + ": ")
	b.Write(encoded)
	return nil
}

// tailFields is every key of resp but the head's and the matches, in
// the order resp's JSON gives them, each written as writeField writes it.
func tailFields(resp *rxtypes.TraceResponse) ([]byte, error) {
	whole, err := json.Marshal(resp)
	if err != nil {
		return nil, fmt.Errorf("encode json: %w", err)
	}
	skip := map[string]bool{"matches": true}
	for _, key := range headKeys {
		skip[key] = true
	}
	// Go note: a json.Decoder reads an object's keys in the order they
	// were written, which json.Marshal takes from the struct's fields.
	dec := json.NewDecoder(bytes.NewReader(whole))
	if _, err := dec.Token(); err != nil { // the opening brace
		return nil, fmt.Errorf("encode json: %w", err)
	}
	var b bytes.Buffer
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("encode json: %w", err)
		}
		key, _ := token.(string)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, fmt.Errorf("encode json: %w", err)
		}
		if skip[key] {
			continue
		}
		var indented bytes.Buffer
		if err := json.Indent(&indented, value, "  ", "  "); err != nil {
			return nil, fmt.Errorf("encode json: %w", err)
		}
		b.WriteString(",\n  " + strconv.Quote(key) + ": ")
		b.Write(indented.Bytes())
	}
	return b.Bytes(), nil
}
