package findings

import (
	"context"
	"slices"

	"github.com/wlame/rx-go/internal/signatures"
	"github.com/wlame/rx-go/internal/sigscan"
	"github.com/wlame/rx-go/internal/trace"
)

// Times of cached findings.
//
// An entry written by a scan that read no times holds findings without
// them, and says so (entryFile.TimesComputed). A request without times
// takes it as it is. A request with times has the time of each of its
// findings read from the file (sigscan.FillTimes: only around the
// findings, no signature matched again), answers with them, and writes the
// entry back as a scan with times would have written it. An entry with
// times answers both kinds of request: the answer to one without times
// leaves them out.

// withoutTimes returns the signatures of sel whose entry a request with
// the given choice of times cannot take as it is: with times, those whose
// entry was written without them; without times, none.
func (v cacheView) withoutTimes(sel []*signatures.Signature, times signatures.Times) []*signatures.Signature {
	if times == signatures.TimesNotWanted {
		return nil
	}
	var out []*signatures.Signature
	for _, sig := range sel {
		if e, ok := v.entries[sig.ID]; ok && !e.times {
			out = append(out, sig)
		}
	}
	return out
}

// fillTimes gives the entries of sigs in entries, which were written
// without times, the times a scan that reads them gives. It replaces them
// in entries and returns them, to be written back; each keeps when it was
// scanned. Without sigs it reads nothing.
//
// The findings of an entry may be shared with the read cache, so they are
// copied, never changed.
func (s *scheduler) fillTimes(ctx context.Context, file trace.SearchFile, entries map[string]cachedEntry,
	sigs []*signatures.Signature, opts ScanOptions) (map[string]cachedEntry, error) {
	if len(sigs) == 0 {
		return nil, nil
	}
	var starts []int64
	for _, sig := range sigs {
		for _, f := range entries[sig.ID].result.Findings {
			starts = append(starts, f.StartOffset)
		}
	}
	slices.Sort(starts)
	if s.beforeFill != nil {
		s.beforeFill()
	}
	filled, err := sigscan.FillTimes(ctx, file, slices.Compact(starts), opts.Scan)
	if err != nil {
		return nil, err
	}
	s.filledBytes.Add(filled.BytesRead)
	if s.afterFill != nil {
		s.afterFill()
	}
	out := make(map[string]cachedEntry, len(sigs))
	for _, sig := range sigs {
		e := entries[sig.ID]
		e.result = withEachTime(e.result, func(f *sigscan.Finding) {
			f.TimeMS, f.TimeOffsetMinutes = nil, 0
			if t, ok := filled.Times[f.StartOffset]; ok {
				f.TimeMS, f.TimeOffsetMinutes = &t.Ms, t.OffsetMinutes
			}
		})
		e.times = true
		entries[sig.ID], out[sig.ID] = e, e
	}
	return out, nil
}

// withEachTime returns a copy of r whose findings set has changed; r and
// its findings stay as they are.
func withEachTime(r *sigscan.SignatureResult, set func(*sigscan.Finding)) *sigscan.SignatureResult {
	changed := *r
	changed.Findings = slices.Clone(r.Findings)
	for i := range changed.Findings {
		set(&changed.Findings[i])
	}
	return &changed
}

// forTimes returns the answer as a request with the given choice of times
// gets it: without times, no finding has one, also when the scan or the
// cache gave it. A density measure keeps its series: the request named the
// signature, and the series is what it measures, not a finding's time.
func (a *Answer) forTimes(times signatures.Times) *Answer {
	if times == signatures.TimesWanted {
		return a
	}
	for id, r := range a.BySignature {
		a.BySignature[id] = withEachTime(r, func(f *sigscan.Finding) { f.TimeMS, f.TimeOffsetMinutes = nil, 0 })
	}
	return a
}
