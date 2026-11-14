package trace

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"
	"time"

	"github.com/wlame/rx-go/internal/config"
	"github.com/wlame/rx-go/internal/index"
	"github.com/wlame/rx-go/internal/prometheus"
	"github.com/wlame/rx-go/internal/seekable"
	"github.com/wlame/rx-go/pkg/rxtypes"
)

// ============================================================================
// Constants + helpers
// ============================================================================

// TraceCacheVersion pins the on-disk schema. Bump when the JSON shape
// changes in a backward-incompatible way, or when the meaning of a
// field changes. A cache of any other version is treated as absent by
// LoadCache, so the bump is what keeps an old cache from being read
// back with today's rules.
//
// Version 3: line_number is the line's number in the file rather than
// in the chunk that found it.
//
// Version 4: the cache records the source's inode, ctime and
// fingerprint, and every identity field describes the file as it was
// when the scan was planned. It also records the scan's chunk count,
// so a cache hit reports the file_chunks the scan reported. Version 3 caches were stamped from a stat
// taken after the scan, so a log that grew during the scan got a cache
// claiming its new size with matches only up to the old one; such a
// cache cannot be told apart from a good one and is discarded.
//
// Version 5: a full scan of a seekable-zstd file numbers every match.
// A frame that holds no line break broke the frame-by-frame count in
// version 4, and the matches after it were stored with their line
// number inside their own frame. Every match is also stored at the
// offset of its whole line: version 4 scanned a file whose frames cut
// lines frame by frame, so a match could be stored at the offset of a
// line fragment, and a match a frame boundary cut in two was missing.
//
// Version 6: a scan reads a NUL byte after the first 8 KiB as part of
// its line. Version 5 scans let ripgrep split lines at NUL bytes, so a
// file holding one has matches stored at an offset inside their line.
// Such an entry cannot be told apart from a good one and is discarded.
// A version 6 scan also counts a UTF-8 byte-order mark in its offsets,
// which ripgrep stripped before. Each version 6 record also stores the
// submatch spans ripgrep reported for its pattern, so a hit gives the
// scan's submatches without running any pattern again; an entry with a
// record that has none (written by a development build before the spans
// were stored) is treated as absent. A version 6 entry also records the
// mtime and ctime as nanoseconds since the Unix epoch and the device
// beside the inode, and those are what is compared, so an entry stays
// valid when the local time zone changes. An entry a development build
// wrote before these fields existed reads as mtime 0, never matches a
// file, and is rescanned.
//
// Version 7: an entry records how long its scan took (scan_ms, whole
// milliseconds) and how many records it holds (record_count), after
// chunk_count, so a search can weigh a hit against the scan it replaces.
// An entry of version 6 has no such cost to weigh and is absent, so the
// scan writes version 7 over it. An entry whose record_count is not its
// list's length, whose stored line numbers no text can have, or whose
// stored frame is not the frame of its offset is inconsistent. rx-rust
// writes and reads version 7 too, and the two answer from each other's
// entries.
//
// rx-python writes version 3, so it and rx treat each other's trace
// caches as absent.
const TraceCacheVersion = 7

// matchingFlags are the ripgrep flags that change WHICH lines match,
// as the short spellings RipgrepArgs emits (-i, -w, -x, -F, -P): the
// only spellings that reach a search's rg flags, since the surfaces
// build them from the MatchingFlags table and nothing else. Any flag
// not in this set does not affect cache validity. Built from that
// table, so the two cannot drift apart. rx-python's
// trace_cache.py::MATCHING_FLAGS lists the same short flags (and two
// long spellings no rx-go input ever holds).
var matchingFlags = matchingFlagSet()

// matchingFlagSet is the set of "-" + the short name of each row of
// MatchingFlags.
func matchingFlagSet() map[string]struct{} {
	set := make(map[string]struct{}, len(MatchingFlags))
	for _, flag := range MatchingFlags {
		set["-"+flag.Short] = struct{}{}
	}
	return set
}

// ErrCacheMiss is returned when no valid cache exists for the given
// (source, patterns, flags) triple.
var ErrCacheMiss = errors.New("trace: cache miss")

// ============================================================================
// Hashing
// ============================================================================

// ComputePatternsHash produces a deterministic fingerprint of the
// (patterns, matching_flags) combination — the first 16 hex chars of
// sha256(json({patterns: sorted, flags: filtered+sorted})).
//
// Byte-for-byte parity with Python is mandatory — rx-go and rx-python
// MUST produce identical patterns_hash for identical inputs so caches
// cross-load. Python uses `json.dumps(..., sort_keys=True)`, which
// emits the keys in alphabetical order with ", " and ": " as
// separators. Go's encoding/json.Marshal writes no spaces, so the JSON
// is built by hand: "flags" before "patterns", and the same separators.
func ComputePatternsHash(patterns, rgFlags []string) string {
	sortedPatterns := append([]string(nil), patterns...)
	sort.Strings(sortedPatterns)

	relevantFlags := make([]string, 0, len(rgFlags))
	for _, f := range rgFlags {
		if _, ok := matchingFlags[f]; ok {
			relevantFlags = append(relevantFlags, f)
		}
	}
	sort.Strings(relevantFlags)

	// Manually construct JSON with keys in alphabetical order:
	// {"flags": [...], "patterns": [...]}
	//
	// Python's default json.dumps uses separators=(', ', ': ') — note
	// the space AFTER both ',' and ':'. sort_keys=True only guarantees
	// key ordering, not separator choice. Verified experimentally:
	//
	//   >>> json.dumps({'flags':['-i'], 'patterns':['error','foo']},
	//   ...            sort_keys=True)
	//   '{"flags": ["-i"], "patterns": ["error", "foo"]}'
	//
	// So:
	//   - After ':' we emit ": " (colon + space)
	//   - Between top-level entries we emit ", " (comma + space)
	//   - Between array entries we emit ", " (comma + space)
	buf := make([]byte, 0, 128)
	buf = append(buf, `{"flags": `...)
	buf = appendJSONStringArray(buf, relevantFlags)
	buf = append(buf, `, "patterns": `...)
	buf = appendJSONStringArray(buf, sortedPatterns)
	buf = append(buf, '}')

	h := sha256.Sum256(buf)
	return hex.EncodeToString(h[:])[:16]
}

// appendJSONStringArray writes a JSON array of strings to buf in the
// layout Python's default `json.dumps` produces: `["a", "b"]`, with one
// space after each comma. Python's default separators are (", ", ": "),
// so `json.dumps(["a", "b"])` gives '["a", "b"]'; the patterns hash
// depends on matching it byte for byte.
func appendJSONStringArray(buf []byte, xs []string) []byte {
	buf = append(buf, '[')
	for i, x := range xs {
		if i > 0 {
			buf = append(buf, ',', ' ')
		}
		// json.Marshal a single string — we let encoding/json handle
		// escaping because shelling out with raw bytes would break on
		// regex patterns with `"` or backslashes.
		b, _ := json.Marshal(x)
		buf = append(buf, b...)
	}
	buf = append(buf, ']')
	return buf
}

// ============================================================================
// Cache paths
// ============================================================================

// CachePath returns the absolute path to the cache file for a given
// (source, patterns, flags) triple.
//
// Layout (matches Python):
//
//	<cache_base>/trace_cache/<patterns_hash>/<path_hash>_<basename>.json
//
// path_hash = first 16 hex chars of sha256(abs_path).
//
// The basename is cut so the file name is at most
// index.MaxCacheFileNameBytes long (233 bytes of basename): a longer
// name cannot be created, and every scan of the file would fail to
// store its entry. A basename that fits keeps the name it always had.
// The path hash is of the whole path, so two names that differ only
// after the cut still get two entries.
func CachePath(sourcePath string, patterns, rgFlags []string) string {
	abs, err := filepath.Abs(sourcePath)
	if err != nil {
		abs = sourcePath
	}
	pathHash := sha256.Sum256([]byte(abs))
	pathHashHex := hex.EncodeToString(pathHash[:])[:16]
	patternsHash := ComputePatternsHash(patterns, rgFlags)
	maxBaseName := index.MaxCacheFileNameBytes - len(pathHashHex) - len("_") - len(".json")
	baseName := index.TrimCacheNamePart(filepath.Base(sourcePath), maxBaseName)
	cacheFilename := fmt.Sprintf("%s_%s.json", pathHashHex, baseName)
	return filepath.Join(config.GetTraceCacheDir(), patternsHash, cacheFilename)
}

// ============================================================================
// Load / Save
// ============================================================================

// LoadCache reads a trace cache JSON file from disk. Returns (nil, ErrCacheMiss)
// if no file can be there (index.IsNoCacheEntry: it does not exist, or
// the cache directory is under a regular file). Returns a non-nil error
// for any other failure (corrupt JSON, permission issues).
//
// Version mismatch is treated as a "miss" — callers should regenerate
// the cache. We emit no error because Python's behavior is to return
// None silently in the same case.
func LoadCache(cachePath string) (*rxtypes.TraceCacheData, error) {
	return loadEntry(cachePath, func(entryHead) bool { return true })
}

// entryHeadBytes is how many bytes of an entry a lookup reads first, for
// the fields before its records (entryHead).
const entryHeadBytes = 64 * 1024

// entryHead is the fields of an entry before its records, which format 7
// writes before "matches": what a lookup weighs before it reads and
// parses the records.
type entryHead struct {
	Version     int   `json:"version"`
	ScanMs      int64 `json:"scan_ms"`
	RecordCount int64 `json:"record_count"`
}

// matchesKey is the text before an entry's records.
var matchesKey = []byte(`,"matches":`)

// readEntryHead reads the head of an entry whose first bytes are b: the
// document up to its "matches" key, closed and parsed. It reports false
// when the bytes hold no such key or the part before it does not parse.
//
// The key's text cannot occur inside a JSON string, whose quotes are
// escaped, so its first occurrence is a key; the fields before matches
// hold no object, so it is the top level's.
func readEntryHead(b []byte) (entryHead, bool) {
	at := bytes.Index(b, matchesKey)
	if at < 0 {
		return entryHead{}, false
	}
	// A new array, so the closing brace is not written over the entry's
	// own bytes.
	doc := make([]byte, 0, at+1)
	doc = append(doc, b[:at]...)
	doc = append(doc, '}')
	var head entryHead
	if err := json.Unmarshal(doc, &head); err != nil {
		return entryHead{}, false
	}
	return head, true
}

// loadEntry is LoadCache reading the entry's records only when
// worthReading says so of its head: an entry of this format that is not
// worth reading is a miss (ErrCacheMiss) after its first entryHeadBytes
// are read, its records neither read nor parsed. An entry whose head does
// not parse is read whole, and its parse decides.
func loadEntry(cachePath string, worthReading func(entryHead) bool) (*rxtypes.TraceCacheData, error) {
	start := time.Now()
	data, notWorth, err := readEntryFile(cachePath, worthReading)
	if err != nil {
		// A location that cannot hold an entry is a miss, not an
		// unreadable entry: the write after the scan fails for the same
		// reason and reports it once as trace_cache_write_failed.
		if index.IsNoCacheEntry(err) {
			return nil, ErrCacheMiss
		}
		return nil, fmt.Errorf("LoadCache: read %s: %w", cachePath, err)
	}
	// A cache file was read, so its read-and-parse time is reported
	// whatever the parse finds. A missing file is not a load.
	defer func() { prometheus.RecordTraceCacheLoadDuration(time.Since(start)) }()
	if notWorth {
		return nil, ErrCacheMiss
	}
	var out rxtypes.TraceCacheData
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("LoadCache: parse %s: %w", cachePath, err)
	}
	if out.Version != TraceCacheVersion {
		// Version drift — treat as a miss so the caller regenerates.
		return nil, ErrCacheMiss
	}
	return &out, nil
}

// readEntryFile reads the entry at cachePath as os.ReadFile does, with
// its errors: its first entryHeadBytes, then the rest unless the head
// parses, is of this format and worthReading refuses it (notWorth true,
// data only the head).
func readEntryFile(cachePath string, worthReading func(entryHead) bool) (data []byte, notWorth bool, err error) {
	f, err := os.Open(cachePath) //nolint:gosec // the path is built by CachePath under the cache directory
	if err != nil {
		return nil, false, err
	}
	// The file is only read, so its Close error says nothing about the
	// data; defer runs it when the function returns, on every path.
	defer func() { _ = f.Close() }()
	data, err = io.ReadAll(io.LimitReader(f, entryHeadBytes))
	if err != nil {
		return nil, false, err
	}
	if head, ok := readEntryHead(data); ok && head.Version == TraceCacheVersion && !worthReading(head) {
		return data, true, nil
	}
	rest, err := io.ReadAll(f)
	if err != nil {
		return nil, false, err
	}
	return append(data, rest...), false, nil
}

// SaveCache writes a trace cache to disk atomically. The parent
// directory is created if it doesn't exist; the file is written to a
// temporary file of this call's own alongside and renamed into place
// (writeFileAtomically), so a concurrent reader never sees a partial
// write and two concurrent writers never mix their bytes.
//
// Python's version is NON-atomic (json.dump direct to the final path).
// rx-go adds atomicity because concurrent serve requests on the same
// file are a real scenario for us — Python is single-threaded enough
// per process to get away without it.
func SaveCache(cachePath string, data *rxtypes.TraceCacheData) error {
	// 0o700 is intentional: cache files may contain matched line text
	// that could be sensitive (application logs). Match Python's behavior
	// of Path.mkdir which uses the process umask; on default umask=022
	// that also produces 0o755 directories. We tighten to 0o700 here
	// since the content is per-user cache data.
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o700); err != nil {
		return fmt.Errorf("SaveCache: mkdir %s: %w", filepath.Dir(cachePath), err)
	}
	// Compact JSON: an entry holds one record per match and one
	// [start, end] pair per submatch, and an indented layout would put
	// each number on a line of its own, several times the content. Any
	// JSON reader reads either layout; rx-python writes indent=2, but the
	// two backends treat each other's entries as absent by version.
	body, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("SaveCache: marshal: %w", err)
	}
	if err := writeFileAtomically(cachePath, body); err != nil {
		return fmt.Errorf("SaveCache: %w", err)
	}
	// gated helper — CLI mode skips collection.
	prometheus.IncTraceCacheWrites()
	return nil
}

// writeFileAtomically puts body at path through a temporary file of its
// own in the same directory, renamed into place. os.CreateTemp gives
// every call a unique name, so two traces that write the same entry at
// once never share a temporary file: each rename installs one writer's
// whole body, and the last rename wins. A rename within one directory
// is atomic, so a reader sees the old entry or a new one, never a part.
//
// os.CreateTemp creates the file with mode 0o600, which suits cache
// JSON that may hold matched line text. On any error the temporary file
// is removed.
func writeFileAtomically(path string, body []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	// After a successful rename the temporary name no longer exists and
	// this Remove fails harmlessly; after any failure it cleans up.
	defer func() { _ = os.Remove(tmp.Name()) }()

	if _, err := tmp.Write(body); err != nil {
		_ = tmp.Close() // the write error is the one worth reporting
		return fmt.Errorf("write %s: %w", tmp.Name(), err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmp.Name(), err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("rename %s -> %s: %w", tmp.Name(), path, err)
	}
	return nil
}

// ============================================================================
// Validity checks
// ============================================================================

// IsCacheValid returns true when the cache file exists, the version
// and the patterns hash match, the entry lists the same patterns as
// the caller (in any order) with every record naming one of them, the
// cache records the scan's chunk count, and the source file is still
// the file the cache was built from: the same size, mtime, inode,
// device, ctime and fingerprint, compared by
// index.SourceIdentity.MatchesFile exactly as the line index compares
// them.
func IsCacheValid(
	cachePath string,
	sourcePath string,
	patterns, rgFlags []string,
) bool {
	return loadValidCache(cachePath, sourcePath, patterns, rgFlags, everyEntry) != nil
}

// cacheLookup is what a lookup weighs an entry against: the rule in force,
// the search's cap (nil uncapped) and the seek table of a seekable-zstd
// source (nil for a plain one).
type cacheLookup struct {
	rule       cacheRule
	maxResults *int
	table      *seekable.SeekTable
}

// everyEntry weighs nothing: every entry within any record count answers
// an uncapped search.
var everyEntry = cacheLookup{rule: cacheRule{minScanMs: 0, maxRecords: math.MaxInt64}}

// takesHit reports whether the search answers from an entry that records
// a scan of scanMs and holds records records.
func (l cacheLookup) takesHit(scanMs, records int64) bool {
	return l.rule.takesHit(weighed{scanMs: scanMs, records: records, maxResults: l.maxResults, leastRead: leastReadOf(l.table)})
}

// loadValidCache reads the cache at cachePath and returns it when
// IsCacheValid accepts it, nil otherwise. One read serves both the
// check and the caller, so a cache hit loads the file once.
//
// The entry is weighed against the search (lookup) twice: on its head,
// before its records are read, and once parsed and checked; an entry not
// worth reading is a miss without a warning. Every record of a seekable
// entry must store the frame lookup.table holds its offset in.
//
// The entry it returns is in the caller's pattern order: its Patterns
// are patterns, and each record's PatternIndex is a position in them
// (see toReaderPatternOrder). Its records are in offset order.
func loadValidCache(
	cachePath string,
	sourcePath string,
	patterns, rgFlags []string,
	lookup cacheLookup,
) *rxtypes.TraceCacheData {
	data, err := loadEntry(cachePath, func(head entryHead) bool { return lookup.takesHit(head.ScanMs, head.RecordCount) })
	if err != nil {
		// A missing entry or one of another version is an ordinary
		// miss. Anything else is an entry that exists and cannot be
		// read (truncated JSON, a permission error): a miss too, so the
		// trace scans and a complete scan replaces the entry, but the
		// operator hears about it.
		if !errors.Is(err, ErrCacheMiss) {
			slog.Default().Warn("trace_cache_unreadable",
				"path", cachePath,
				"error", err.Error(),
			)
		}
		return nil
	}
	if data.PatternsHash != ComputePatternsHash(patterns, rgFlags) {
		return nil
	}
	// The hash sorts the patterns, so the entry may come from a search
	// that listed them in another order. Its records are put into this
	// search's order; an entry that cannot be put into it is a miss.
	if err := toReaderPatternOrder(data, patterns); err != nil {
		warnInconsistent(cachePath, err)
		return nil
	}
	// An entry without spans predates them and is an ordinary miss, like
	// one of another version; spans no line can hold are an inconsistency.
	if err := checkSubmatchSpans(data.Matches); err != nil {
		if !errors.Is(err, errNoSubmatchSpans) {
			warnInconsistent(cachePath, err)
		}
		return nil
	}
	if data.RecordCount != int64(len(data.Matches)) {
		warnInconsistent(cachePath, fmt.Errorf("the entry counts %d records and holds %d", data.RecordCount, len(data.Matches)))
		return nil
	}
	// Every scan has at least one chunk. A cache without the count
	// cannot report the scan's file_chunks, so it is not used.
	if data.ChunkCount < 1 {
		return nil
	}
	if !recordedSource(data).MatchesFile(sourcePath) {
		return nil
	}
	// Weighed again on the entry as it parsed: the scan is expected to
	// cost less than reading the entry back.
	if !lookup.takesHit(data.ScanMs, int64(len(data.Matches))) {
		return nil
	}
	// A pass reads the records in offset order, records of one offset in
	// the entry's order.
	sort.SliceStable(data.Matches, func(i, j int) bool { return data.Matches[i].Offset < data.Matches[j].Offset })
	if err := checkLineNumbers(data.Matches); err != nil {
		warnInconsistent(cachePath, err)
		return nil
	}
	if lookup.table != nil {
		if err := checkFrames(data.Matches, lookup.table); err != nil {
			warnInconsistent(cachePath, err)
			return nil
		}
	}
	return data
}

// warnInconsistent logs that the entry at cachePath is not one a scan
// could have written, and why. The trace then scans the file, and a
// complete scan writes a new entry over it.
func warnInconsistent(cachePath string, why error) {
	slog.Default().Warn("trace_cache_inconsistent",
		"path", cachePath,
		"error", why.Error(),
	)
}

// checkLineNumbers checks that the stored line numbers of records, in
// offset order, are numbers some text could give them: the first is at
// least 1 and at most its offset plus 1 (one line per byte before it);
// records of one offset store one line; and a later offset stores a
// later line, at most as many lines after the one before it as there
// are bytes between them. A hit counts the line numbers again from the
// file, so a stored number only needs to be possible; one no text can
// have marks an edited or damaged entry.
func checkLineNumbers(records []rxtypes.TraceCacheMatch) error {
	for i, r := range records {
		var possible bool
		switch {
		case i == 0:
			possible = r.LineNumber >= 1 && r.LineNumber-1 <= r.Offset
		case records[i-1].Offset == r.Offset:
			possible = r.LineNumber == records[i-1].LineNumber
		default:
			p := records[i-1]
			possible = r.LineNumber > p.LineNumber && r.LineNumber-p.LineNumber <= r.Offset-p.Offset
		}
		if !possible {
			return fmt.Errorf("the record at offset %d names line %d, which no text can have there", r.Offset, r.LineNumber)
		}
	}
	return nil
}

// checkFrames checks that every record of a seekable entry, in offset
// order, stores the frame table holds its offset in. A record before the
// text or past its end is left to the pass, which fails on it.
func checkFrames(records []rxtypes.TraceCacheMatch, table *seekable.SeekTable) error {
	if len(table.Frames) == 0 {
		return nil
	}
	textSize := table.Frames[len(table.Frames)-1].DecompressedEnd()
	for _, r := range records {
		if r.Offset < 0 || r.Offset >= textSize {
			continue
		}
		// sort.Search gives the first frame that ends past the offset,
		// which is the frame holding it.
		frame := sort.Search(len(table.Frames), func(i int) bool { return table.Frames[i].DecompressedEnd() > r.Offset })
		if r.FrameIndex == nil {
			return fmt.Errorf("the record at offset %d names no frame, the seek table holds it in frame %d", r.Offset, frame)
		}
		if *r.FrameIndex != frame {
			return fmt.Errorf("the record at offset %d names frame %d, the seek table holds it in frame %d", r.Offset, *r.FrameIndex, frame)
		}
	}
	return nil
}

// toReaderPatternOrder rewrites the entry data, written by a search with
// its patterns in the order data.Patterns lists them, for a search with
// the same patterns in the order readerPatterns lists them: every
// record's pattern_index becomes the position of its pattern in
// readerPatterns, and data.Patterns becomes readerPatterns.
//
// A pattern given more than once is matched occurrence by occurrence:
// the k-th copy in the writer's list is the k-th copy in the reader's.
// Every copy of a pattern matches the same lines, so any pairing gives
// the scan's answer, and this one is deterministic.
//
// It returns an error, and leaves data unchanged, when the two lists are
// not the same patterns (a hash collision or an edited entry) or a
// record names a position the writer's list does not have. The caller
// treats that as a miss, so a record is never credited to a pattern by
// guess.
//
// The work is one pass over each list: O(len(data.Patterns) +
// len(readerPatterns) + len(data.Matches)).
func toReaderPatternOrder(data *rxtypes.TraceCacheData, readerPatterns []string) error {
	if len(data.Patterns) != len(readerPatterns) {
		return fmt.Errorf("entry has %d patterns, the search has %d", len(data.Patterns), len(readerPatterns))
	}
	// readerSlots holds, for each pattern text, the reader's positions
	// of it not yet paired with a writer position, in increasing order.
	readerSlots := make(map[string][]int, len(readerPatterns))
	for i, p := range readerPatterns {
		readerSlots[p] = append(readerSlots[p], i)
	}
	// readerIndex[w] is the reader's position for the writer's position w.
	readerIndex := make([]int, len(data.Patterns))
	for w, p := range data.Patterns {
		slots := readerSlots[p]
		if len(slots) == 0 {
			return fmt.Errorf("entry pattern %q is not one of the search's patterns, or is there more often", p)
		}
		readerIndex[w], readerSlots[p] = slots[0], slots[1:]
	}
	// Check every record before changing any, so a bad entry is left as
	// it was read.
	for _, m := range data.Matches {
		if m.PatternIndex < 0 || m.PatternIndex >= len(readerIndex) {
			return fmt.Errorf("a record at offset %d names pattern_index %d of %d patterns",
				m.Offset, m.PatternIndex, len(readerIndex))
		}
	}
	for i := range data.Matches {
		data.Matches[i].PatternIndex = readerIndex[data.Matches[i].PatternIndex]
	}
	data.Patterns = append([]string(nil), readerPatterns...)
	return nil
}

// errNoSubmatchSpans reports a record that stores no submatch spans.
var errNoSubmatchSpans = errors.New("a record stores no submatch spans")

// checkSubmatchSpans checks that every record stores its submatch spans
// (errNoSubmatchSpans otherwise) and that each list is one a scan could
// have written: every span starts at 0 or later, ends no earlier than it
// starts, and starts no earlier than the span before it ends. ripgrep's
// spans come in order and never overlap, an empty one included.
//
// Two things rest on it. A hit cuts the list to the bounds in force by
// keeping its first spans, which is the scan's rule only on a list in
// ripgrep's order. And a hit copies each span's bytes from its line, so
// spans that do not overlap copy at most the line's kept bytes per
// record, whatever the entry holds. Whether a span fits its line is
// known only once the line is read (submatchesFromSpans).
//
// The work is one pass over every stored span.
func checkSubmatchSpans(records []rxtypes.TraceCacheMatch) error {
	for _, m := range records {
		if m.Submatches == nil {
			return fmt.Errorf("%w: the record at offset %d", errNoSubmatchSpans, m.Offset)
		}
		previousEnd := 0
		for _, span := range m.Submatches {
			start, end := span[0], span[1]
			if start < 0 || end < start {
				return fmt.Errorf("the record at offset %d has submatch [%d, %d), which is no span", m.Offset, start, end)
			}
			if start < previousEnd {
				return fmt.Errorf("the record at offset %d has submatch [%d, %d) before the one before it ends at %d",
					m.Offset, start, end, previousEnd)
			}
			previousEnd = end
		}
	}
	return nil
}

// lookupCache is loadValidCache counted as one trace cache lookup: a
// hit when it returns a cache, a miss otherwise.
func lookupCache(sourcePath string, patterns, rgFlags []string, lookup cacheLookup) *rxtypes.TraceCacheData {
	data := loadValidCache(CachePath(sourcePath, patterns, rgFlags), sourcePath, patterns, rgFlags, lookup)
	// gated helpers — no-op in CLI mode.
	if data == nil {
		prometheus.IncTraceCacheMisses()
	} else {
		prometheus.IncTraceCacheHits()
	}
	return data
}

// recordedSource gathers the identity fields a trace cache carries.
func recordedSource(data *rxtypes.TraceCacheData) index.SourceIdentity {
	return index.SourceIdentity{
		SizeBytes:   data.SourceSizeBytes,
		ModifiedAt:  data.SourceModifiedAt,
		ModifiedNs:  data.SourceMtimeNs,
		Inode:       data.SourceInode,
		Device:      data.SourceDevice,
		ChangedAt:   data.SourceChangedAt,
		ChangedNs:   data.SourceCtimeNs,
		Fingerprint: data.SourceFingerprint,
	}
}

// GetCachedScan returns the cached scan for (source, patterns, flags)
// when the cache is valid, or ErrCacheMiss otherwise. The caller
// reconstructs the answer from its matches and reports its chunk count.
// The entry is weighed for an uncapped search under the rule the
// environment sets.
func GetCachedScan(
	sourcePath string,
	patterns, rgFlags []string,
) (*rxtypes.TraceCacheData, error) {
	data := lookupCache(sourcePath, patterns, rgFlags, cacheLookup{rule: currentCacheRule()})
	if data == nil {
		return nil, ErrCacheMiss
	}
	return data, nil
}

// CompressedCacheInfo is the equivalent of Python's
// get_compressed_cache_info return value — the cache's
// compression_format + frames_with_matches alongside the matches,
// for use by the seekable-zstd fast path.
type CompressedCacheInfo struct {
	CompressionFormat string
	FramesWithMatches []int
	Matches           []rxtypes.TraceCacheMatch
	// ChunkCount is the frame count the scan that wrote the cache
	// reported as file_chunks.
	ChunkCount int
}

// GetCompressedCacheInfo returns cache info for a compressed file, or
// ErrCacheMiss if the cache is invalid. Callers should treat a miss as
// "no fast path available — decompress and re-scan". The entry is
// weighed for an uncapped search under the rule the environment sets.
func GetCompressedCacheInfo(
	sourcePath string,
	patterns, rgFlags []string,
	table *seekable.SeekTable,
) (*CompressedCacheInfo, error) {
	data := lookupCache(sourcePath, patterns, rgFlags, cacheLookup{rule: currentCacheRule(), table: table})
	if data == nil {
		return nil, ErrCacheMiss
	}
	return compressedCacheInfoOf(data), nil
}

// compressedCacheInfoOf is the seekable-zstd fast path's view of a
// valid entry.
func compressedCacheInfoOf(data *rxtypes.TraceCacheData) *CompressedCacheInfo {
	return &CompressedCacheInfo{
		CompressionFormat: data.CompressionFormat,
		FramesWithMatches: append([]int(nil), data.FramesWithMatches...),
		Matches:           data.Matches,
		ChunkCount:        data.ChunkCount,
	}
}

// ============================================================================
// Cache construction
// ============================================================================

// ScannedFile is what one completed scan of a file contributes to its
// trace cache.
type ScannedFile struct {
	// Path is the file as the caller named it.
	Path string
	// Source is the file's identity taken before the scan was planned.
	// The cache is stamped with it, so the cache describes exactly the
	// bytes the scan covered.
	Source index.SourceIdentity
	// Matches are the scan's matches with pattern IDs already resolved
	// to a single pattern each (post-identify): the cache stores one
	// match per (pattern, offset) combination.
	Matches []rxtypes.Match
	// FrameIndexByOffset maps a match offset to its frame, for a
	// seekable-zstd source; nil otherwise.
	FrameIndexByOffset map[int64]int
	// CompressionFormat is "zstd-seekable" for a seekable-zstd source
	// and empty for a plain file.
	CompressionFormat string
	// Chunks is the file_chunks value the scan reported: chunks of a
	// plain file, frames of a seekable-zstd one.
	Chunks int
	// ScanMs is how long the scan of the file took, in whole
	// milliseconds.
	ScanMs int64
}

// BuildCache converts a scan's output into the on-disk cache shape. For
// a seekable-zstd source the matches that have a frame index recorded
// produce frames_with_matches, which enables the fast-path
// reconstruction on later cache hits.
func BuildCache(scan ScannedFile, patterns, rgFlags []string) *rxtypes.TraceCacheData {
	abs, err := filepath.Abs(scan.Path)
	if err != nil {
		abs = scan.Path
	}

	// Map "p1" -> 0, "p2" -> 1, ...
	patternIndex := func(pid string) int {
		if len(pid) < 2 || pid[0] != 'p' {
			return 0
		}
		// Parse pN where N is a positive integer. A direct
		// int conversion avoids the strconv allocation on the hot path.
		n := 0
		for i := 1; i < len(pid); i++ {
			c := pid[i]
			if c < '0' || c > '9' {
				return 0
			}
			n = n*10 + int(c-'0')
		}
		return n - 1
	}

	cachedMatches := make([]rxtypes.TraceCacheMatch, 0, len(scan.Matches))
	framesSet := map[int]struct{}{}
	for _, m := range scan.Matches {
		var lineNum int64
		if m.RelativeLineNumber != nil {
			lineNum = int64(*m.RelativeLineNumber)
		}
		cm := rxtypes.TraceCacheMatch{
			PatternIndex: patternIndex(m.Pattern),
			Offset:       m.Offset,
			LineNumber:   lineNum,
			Submatches:   submatchSpans(m.Submatches),
		}
		if fi, ok := scan.FrameIndexByOffset[m.Offset]; ok {
			fiCopy := fi
			cm.FrameIndex = &fiCopy
			framesSet[fi] = struct{}{}
		}
		cachedMatches = append(cachedMatches, cm)
	}

	// Filter/sort the flags slice the way Python does for on-disk rg_flags.
	relevantFlags := make([]string, 0, len(rgFlags))
	for _, f := range rgFlags {
		if _, ok := matchingFlags[f]; ok {
			relevantFlags = append(relevantFlags, f)
		}
	}
	sort.Strings(relevantFlags)

	out := &rxtypes.TraceCacheData{
		Version:           TraceCacheVersion,
		SourcePath:        abs,
		SourceModifiedAt:  scan.Source.ModifiedAt,
		SourceSizeBytes:   scan.Source.SizeBytes,
		SourceInode:       scan.Source.Inode,
		SourceChangedAt:   scan.Source.ChangedAt,
		SourceFingerprint: scan.Source.Fingerprint,
		SourceMtimeNs:     scan.Source.ModifiedNs,
		SourceCtimeNs:     scan.Source.ChangedNs,
		SourceDevice:      scan.Source.Device,
		Patterns:          append([]string(nil), patterns...),
		PatternsHash:      ComputePatternsHash(patterns, rgFlags),
		RgFlags:           relevantFlags,
		CreatedAt:         index.FormatMtime(time.Now()),
		ChunkCount:        scan.Chunks,
		ScanMs:            scan.ScanMs,
		RecordCount:       int64(len(cachedMatches)),
		Matches:           cachedMatches,
	}

	if scan.CompressionFormat != "" {
		out.CompressionFormat = scan.CompressionFormat
		if scan.CompressionFormat == "zstd-seekable" && len(framesSet) > 0 {
			frames := make([]int, 0, len(framesSet))
			for fi := range framesSet {
				frames = append(frames, fi)
			}
			sort.Ints(frames)
			out.FramesWithMatches = frames
		}
	}

	return out
}

// submatchSpans is the [start, end) of each submatch, in their order, as
// a cache record stores them; [] (never nil) when there is none, so the
// record says "no span" rather than "no spans stored". A cached scan
// left no span out (see submatchesLeftOut), so a list holds at most
// RX_MAX_SUBMATCHES_PER_LINE spans.
func submatchSpans(subs []rxtypes.Submatch) [][2]int {
	spans := make([][2]int, 0, len(subs))
	for _, sm := range subs {
		spans = append(spans, [2]int{sm.Start, sm.End})
	}
	return spans
}

// cacheWriteWarned is set once a failed trace cache write has been
// logged, so a full disk produces one warning rather than one per file.
var cacheWriteWarned atomic.Bool

// SaveScannedFile writes the trace cache for one completed scan, unless
// the file on disk is no longer the file the scan was planned on.
//
// The scan read the bytes that were there when its chunks were planned.
// If the file changed since (a live log grew, or the file was
// replaced), a cache written now would describe a file the scan never
// read, so nothing is written and the next trace scans again. The cache
// is stamped with the planned identity in any case, so even a change
// that lands after this check makes the next read see a mismatch.
//
// Errors are not returned: a cache that cannot be written only means
// the next trace scans again. The first failure in a process is logged
// as a warning, because one that repeats (a full disk, a cache
// directory that cannot be created) silently turns the cache off.
func SaveScannedFile(scan ScannedFile, patterns, rgFlags []string) {
	if !scan.Source.MatchesFile(scan.Path) {
		return
	}
	err := SaveCache(CachePath(scan.Path, patterns, rgFlags), BuildCache(scan, patterns, rgFlags))
	if err != nil && cacheWriteWarned.CompareAndSwap(false, true) {
		// CompareAndSwap lets exactly one goroutine through, however
		// many scans fail at the same moment.
		slog.Default().Warn("trace_cache_write_failed",
			"path", scan.Path, "error", err.Error(),
			"note", "later failures are not logged; traces still work, uncached")
	}
}

// ============================================================================
// Cache-write policy
// ============================================================================

// ShouldCache reports whether a finished scan on a file of the given
// size should be persisted, given the max_results cap and a completion
// flag. Matches Python's should_cache_file / should_cache_compressed_file.
//
// Regular files: cached iff size >= LARGE_FILE_THRESHOLD (configured)
// AND max_results is nil AND the scan completed. Compressed files use
// a 1 MB lower threshold because decompression is expensive.
func ShouldCache(fileSize int64, maxResults *int, scanCompleted, compressed bool) bool {
	threshold := largeFileThresholdBytes()
	if compressed {
		threshold = 1 * 1024 * 1024 // Python's 1 MB for compressed
	}
	if fileSize < threshold {
		return false
	}
	if maxResults != nil {
		return false
	}
	return scanCompleted
}
