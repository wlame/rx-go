package sigscan

import "github.com/wlame/rx-go/internal/signatures"

// TimeMode says when a scan reads the timestamps of a file's lines.
//
// Go note: the zero value is TimesOnDemand, so Options that do not set
// it give every finding its time.
type TimeMode int

const (
	// TimesOnDemand reads a finding's time when the finding is made: its
	// first line's own timestamp, else that of the nearest earlier
	// stamped line within the lookback. Lines no finding needs are not
	// parsed.
	TimesOnDemand TimeMode = iota
	// TimesOff reads no timestamp: every finding's time is none.
	TimesOff
	// TimesEveryLine reads the timestamp of every line as the walk
	// passes it.
	TimesEveryLine
)

// TimeModeFor returns the mode a scan is asked for by a run with the
// given choice of times; its selection may still raise it
// (TimeMode.ForSelection).
func TimeModeFor(times signatures.Times) TimeMode {
	if times == signatures.TimesNotWanted {
		return TimesOff
	}
	return TimesOnDemand
}

// ForSelection returns the mode a scan of sigs runs in when mode m is
// asked: every line when one of them needs every line's time
// (signatures.Signature.NeedsEveryLineTime), m otherwise.
func (m TimeMode) ForSelection(sigs []*signatures.Signature) TimeMode {
	for _, sig := range sigs {
		if sig.NeedsEveryLineTime() {
			return TimesEveryLine
		}
	}
	return m
}
