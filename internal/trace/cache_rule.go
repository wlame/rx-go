package trace

import (
	"math/big"

	"github.com/wlame/rx-go/internal/config"
	"github.com/wlame/rx-go/internal/seekable"
)

// When the trace cache pays: the rule that decides whether a complete
// scan writes an entry and whether a search answers from one.
//
// A hit costs about hitNsPerRecord a record (the parse, and the reading
// around the record); its scan cost what the entry records (scan_ms). A
// search answers from an entry only when the hit is expected to cost
// less than the scan it replaces: the whole recorded scan for an
// uncapped search, the share of it a capped search is expected to need
// (its cap among the matches, as if they were spread evenly) for a
// capped one. A scan writes an entry only when an uncapped search would
// answer from it, the scan took at least RX_TRACE_CACHE_MIN_SCAN_MS
// (below it a hit saves too little to be worth a file) and it found at
// most RX_TRACE_CACHE_MAX_RECORDS matches (the bound of an entry's size
// on disk and of what a hit holds). A search does not read an entry of
// more records than that bound, whoever wrote it.
// RX_TRACE_CACHE_MIN_SCAN_MS=0 turns the weighing off: every complete
// scan within the bound writes its entry, and every such entry answers.
// rx-rust applies the same rule (rx-engine/src/cache/rule.rs).

// hitNsPerRecord is what reading one record back costs a hit, in
// nanoseconds: the parse and the reading around the record, about 0.2 µs
// measured on a 1.8-million-record entry of a plain file, with some room.
// No variable sets it; a test sets 0 to make every hit the cheaper one.
var hitNsPerRecord int64 = 250

// cacheRule is the trace cache's two thresholds, read once per search.
type cacheRule struct {
	// minScanMs is RX_TRACE_CACHE_MIN_SCAN_MS.
	minScanMs int64
	// maxRecords is RX_TRACE_CACHE_MAX_RECORDS.
	maxRecords int64
}

// currentCacheRule reads the two thresholds from the environment, with
// the integer rule's invalid_setting warnings.
func currentCacheRule() cacheRule {
	return cacheRule{
		minScanMs:  int64(config.TraceCacheMinScanMs()),
		maxRecords: int64(config.TraceCacheMaxRecords()),
	}
}

// share is a part of a whole: the least share of its file a capped scan
// reads. whole is never 0.
type share struct {
	part, whole int64
}

// noShare is nothing: a capped scan of a plain file may stop after its
// first chunk's first matches.
var noShare = share{part: 0, whole: 1}

// leastReadOf is the least share of a file a capped scan reads: a
// seekable file's scan (table not nil) decodes a batch of framesPerBatch
// frames before its cap applies; a plain file's may stop in its first
// chunk.
func leastReadOf(table *seekable.SeekTable) share {
	if table == nil || table.NumFrames <= 0 {
		return noShare
	}
	return share{part: int64(min(framesPerBatch, table.NumFrames)), whole: int64(table.NumFrames)}
}

// weighed is a search weighed against the entry that could answer it.
type weighed struct {
	// scanMs is how long the scan that wrote the entry took.
	scanMs int64
	// records is how many records the entry holds.
	records int64
	// maxResults is the search's cap; nil uncapped.
	maxResults *int
	// leastRead is the least share of the file a capped scan reads.
	leastRead share
}

// writes reports whether a complete scan that took scanMs and found
// records matches writes an entry.
func (r cacheRule) writes(scanMs, records int64) bool {
	uncapped := weighed{scanMs: scanMs, records: records, leastRead: noShare}
	return scanMs >= r.minScanMs && r.takesHit(uncapped)
}

// takesHit reports whether search answers from the entry it is weighed
// against.
//
// The products below can pass the int64 range (a scan time an edited
// entry stores is any int64, times a million nanoseconds, times a
// record count), so they are computed with math/big; the rule is
// weighed once per file, so its cost does not count.
func (r cacheRule) takesHit(search weighed) bool {
	// A negative count, which only an edited entry stores, is above any
	// bound.
	if search.records < 0 || search.records > r.maxRecords {
		return false
	}
	if search.records == 0 || r.minScanMs == 0 {
		return true
	}
	scanMs := max(search.scanMs, 0)
	records := big.NewInt(search.records)
	reading := new(big.Int).Mul(records, big.NewInt(hitNsPerRecord))

	// The share of the scan the search needs: its cap among the matches,
	// as if they were spread evenly, and never less than the least a
	// scan reads; all of it uncapped.
	wanted := search.records
	if search.maxResults != nil {
		wanted = min(int64(*search.maxResults), search.records)
	}
	least := search.leastRead
	part, whole := big.NewInt(wanted), records
	wantedShare := new(big.Int).Mul(big.NewInt(wanted), big.NewInt(least.whole))
	leastShare := new(big.Int).Mul(big.NewInt(least.part), records)
	if wantedShare.Cmp(leastShare) < 0 {
		part, whole = big.NewInt(least.part), big.NewInt(max(least.whole, 1))
	}
	replaced := new(big.Int).Mul(big.NewInt(scanMs), big.NewInt(1_000_000))
	replaced.Mul(replaced, part)
	replaced.Quo(replaced, whole)
	return reading.Cmp(replaced) <= 0
}
