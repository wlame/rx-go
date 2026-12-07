package logchain

import (
	"context"
	"time"

	"github.com/wlame/rx-go/internal/samples"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// The times of a chain's matches across its parts' edges. A search of log
// chains with times reads each part's matches as a trace with times reads
// a file's, and a matched line at the top of a part with no stamped line
// at or before it in its part takes the time of the nearest stamped line
// of the parts before it, as the chain read as one text gives it. It is
// the rule line_timestamps of a chain's samples follows (nearestStamp),
// from the same facts, which describing the chain read from the parts'
// line indexes. No byte of an earlier part is read for it, except its last
// one when a line's distance decides on whether the part ends with a line
// break.
//
// Only a ready chain crosses its parts' edges, as only a ready chain's
// samples do: before it is ready, a line that would need the parts before
// it has no time (null, not computed).

// chainTimes is the text before each searched part of the chains of one
// search. It implements trace.TextBefore; the engine asks it from one
// goroutine, the one the resolver's answer is made in.
type chainTimes struct {
	r *searchResolver
	// found holds the stamped line before each part asked about, by the
	// part's file id, so a part's facts are walked once however many of its
	// lines need it.
	found map[string]*stampBeforePart
}

// stampBeforePart is what the parts before one part hold for it: the
// nearest stamped line, the part of the chain (a place in its order) that
// holds it, and the clock the line writes, nil when that is not known. err
// is why it could not be found.
type stampBeforePart struct {
	stamp   samples.EarlierStamp
	from    int
	written *int64
	err     error
}

// newChainTimes is the text before the parts of the chains r finds. r
// places its files before the engine asks for the first time.
func newChainTimes(r *searchResolver) *chainTimes {
	return &chainTimes{r: r, found: map[string]*stampBeforePart{}}
}

// TimeBefore implements trace.TextBefore: the time the line at start of
// file takes from the parts before file in its ready chain. A file that is
// no part of a ready chain has no text before it.
func (t *chainTimes) TimeBefore(ctx context.Context, file string, start, lookback int64) (rxtypes.MatchTime, error) {
	place, ok := t.r.placeByID[file]
	if !ok {
		return rxtypes.MatchTime{}, nil
	}
	d := t.r.chains[place.chain].desc
	if d.Response.State != rxtypes.ChainStateReady {
		return rxtypes.MatchTime{}, nil
	}
	f := t.found[file]
	if f == nil {
		f = findStampBefore(ctx, d, place.order, lookback)
		t.found[file] = f
	}
	if f.err != nil {
		return rxtypes.MatchTime{}, f.err
	}
	if !f.stamp.Found {
		return rxtypes.MatchTime{}, nil
	}
	// The stamped line may start one byte further back than the facts say;
	// only a line exactly the lookback after the said start depends on it.
	if f.stamp.OneEarlier && start == f.stamp.Start+lookback {
		ends, err := endsWithLineBreak(ctx, d, f.from)
		if err != nil {
			return rxtypes.MatchTime{}, err
		}
		f.stamp = settled(f.stamp, ends)
	}
	if start-f.stamp.Start > lookback || !f.stamp.InstantOK {
		return rxtypes.MatchTime{}, nil
	}
	return rxtypes.MatchTime{MS: &f.stamp.Instant, Written: f.written}, nil
}

// findStampBefore is the nearest stamped line before the part at place k
// of the ready chain d, when it starts at most lookback bytes before the
// part's first byte.
func findStampBefore(ctx context.Context, d *Description, k int, lookback int64) *stampBeforePart {
	stamp, from, err := nearestStamp(d, k, lookback, func(j int) (bool, error) {
		return endsWithLineBreak(ctx, d, j)
	})
	f := &stampBeforePart{stamp: stamp, from: from, err: err}
	if facts := d.facts[d.Order[from]]; stamp.Found && facts.lastOffsetMinutes != nil {
		written := facts.last.Ms + int64(*facts.lastOffsetMinutes)*time.Minute.Milliseconds()
		f.written = &written
	}
	return f
}

// endsWithLineBreak reads whether the text of the part at place j of the
// ready chain d ends with a line break: its last byte, through the part's
// pin. A stream-compressed part is decompressed to its end for it, with no
// limit: the search itself reads such a part whole.
func endsWithLineBreak(ctx context.Context, d *Description, j int) (bool, error) {
	i := d.Order[j]
	part := d.Candidate.Parts[i]
	return partEndsWithLineBreak(ctx, samples.Request{Path: part.Path, Source: part.File}, *d.facts[i].textLen, 0)
}
