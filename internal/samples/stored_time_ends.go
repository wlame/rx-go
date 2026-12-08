package samples

import (
	"context"
	"fmt"

	"github.com/wlame/rx-go/internal/filekind"
	"github.com/wlame/rx-go/internal/index"
	"github.com/wlame/rx-go/internal/paths"
	"github.com/wlame/rx-go/internal/timestamps"
)

// StoredTimeEnds are the first and the last timestamp of a file's text,
// in the frame a signature scan stores a finding's time in: the value the
// parser of the file's format reads from the line, with the file's mtime
// as the year source, and no zone conversion. They compare with the
// stored times of the file's findings, which the instants of TimeRange do
// not (those are read in RX_LOG_TZ).
type StoredTimeEnds struct {
	// HasTimestamps says whether the text has a timestamp format rx
	// recognizes.
	HasTimestamps bool
	// FirstMS is the time of the first stamped line; nil when there is
	// none.
	FirstMS *int64
	// LastMS is the time of the last stamped line; nil when it was not
	// asked for or cannot be known without an index.
	LastMS *int64
}

// StoredTimeEndsRequest names the file whose first and last time to read.
type StoredTimeEndsRequest struct {
	// Source is the file's pin, which every read goes through; Kind is
	// what the file is.
	Source paths.Pinned
	Kind   filekind.Kind
	// IndexLoader gives the file's line index, or none (nil, NoIndex).
	// An index that does not describe the file is not used.
	IndexLoader IndexLoader
	// LastWanted asks for the last time too. Without it nothing is read
	// back from the end of the text.
	LastWanted bool
}

// StoredTimeEndsOf reads the first and the last timestamp of a file as
// TimeRange reads them, and builds no index:
//
//   - from the file's line index when there is one with a time section:
//     nothing of the file is read;
//   - without one, the format and the first timestamp from the head of
//     the text, at most timestamps.SampleBytes, and, when LastWanted, for
//     a plain or seekable zstd file the last timestamp read back from the
//     end (at most TimeRangeTailBytes of text, TimeRangeDecodeBytes
//     decoded).
//
// So a gzip, bzip2, xz or plain zstd file without an index has no last
// time, and neither has a file whose last timestamp lies further back
// from its end; `rx index` gives both.
func StoredTimeEndsOf(ctx context.Context, req StoredTimeEndsRequest) (StoredTimeEnds, error) {
	path := req.Source.Path()
	loader := loadOnce(onlyIndexesOf(req.Source, req.IndexLoader))
	idx := loadIndexOrNone(Request{Path: path, Source: req.Source, IndexLoader: loader})
	if idx != nil && idx.TimeIndex != nil {
		ends := StoredTimeEnds{HasTimestamps: true}
		if first := idx.TimeIndex.First; first != nil {
			ends.FirstMS = &first.Ms
		}
		if last := idx.TimeIndex.Last; last != nil {
			ends.LastMS = &last.Ms
		}
		return ends, nil
	}
	return scanStoredTimeEnds(ctx, path, req)
}

// scanStoredTimeEnds is StoredTimeEndsOf for a file without an index:
// its head, and its tail when asked for and readable, read now.
func scanStoredTimeEnds(ctx context.Context, path string, req StoredTimeEndsRequest) (StoredTimeEnds, error) {
	var none StoredTimeEnds
	f, err := openFileForSamples(req.Source)
	if err != nil {
		return none, err
	}
	defer func() { _ = f.Close() }()
	file, ok := f.(positionalFile)
	if !ok {
		return none, fmt.Errorf("read the first and last time of %s: the file cannot be read by position", path)
	}
	info, err := file.Stat()
	if err != nil {
		return none, err
	}
	format, found, head, err := index.DetectTimeFormatAndHead(file, info.Size(), req.Kind)
	if err != nil || !found {
		return none, err
	}
	parser, err := timestamps.NewParser(format, req.Source.Info().ModTime().UnixNano())
	if err != nil {
		return none, err
	}
	ends := StoredTimeEnds{HasTimestamps: true}
	first, _, hasFirst := firstStampOfHead(head, headIsWholeText(head, info.Size(), req.Kind), parser)
	if hasFirst {
		ends.FirstMS = &first.Ms
	}
	if !req.LastWanted || !readsByPosition(req.Kind) {
		return ends, nil
	}
	last, hasLast, err := lastStampOfTail(ctx, file, req.Kind, parser)
	if err != nil {
		return none, err
	}
	if hasLast {
		ends.LastMS = &last.Ms
	}
	return ends, nil
}
