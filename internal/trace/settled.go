package trace

import "github.com/wlame/rx-go/pkg/rxtypes"

// reasonInterrupted is the reason of a file a search stopped reading
// because it was asked to (Options.StopReading): the file it was reading
// and every file it had not reached. The matches the search settled
// before are kept.
const reasonInterrupted = notSearchedInFull + ": the search was interrupted; the matches found before are kept"

// AnswerHead is what a search's answer says before its matches: its
// request id, the paths it was given and the ids of its patterns and
// files. A caller that writes the answer as it settles writes it first.
type AnswerHead struct {
	RequestID string
	Path      []string
	Patterns  map[string]string
	Files     map[string]string
}

// readingStopped reports whether the search was asked to stop reading
// (StopReading closed). It looks at the channel itself, so a check right
// after the close sees it.
func (o *Options) readingStopped() bool {
	if o.StopReading == nil {
		return false
	}
	// Go note: a receive from a closed channel never blocks, so the
	// select takes the first case exactly when the channel is closed.
	select {
	case <-o.StopReading:
		return true
	default:
		return false
	}
}

// handSettled gives opts.Settled the matches just settled, in the
// answer's order, without those past the cap: the answer's matches from
// number already on. It returns how many it gave.
func handSettled(opts Options, head AnswerHead, matches []rxtypes.Match, already int) int {
	if opts.Settled == nil {
		return 0
	}
	matches = withinCap(opts.MaxResults, matches, already)
	if len(matches) == 0 {
		return 0
	}
	opts.Settled(head, matches)
	return len(matches)
}

// withinCap is the part of matches, the answer's matches from number
// already on, that a cap of maxResults keeps (nil: no cap, all of them).
// It shares matches' memory.
func withinCap(maxResults *int, matches []rxtypes.Match, already int) []rxtypes.Match {
	if maxResults == nil {
		return matches
	}
	return matches[:max(min(len(matches), *maxResults-already), 0)]
}
