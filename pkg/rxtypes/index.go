package rxtypes

// FileType mirrors Python's FileType enum (rx-python/src/rx/models.py).
// The string values are emitted verbatim in JSON.
type FileType string

// FileType constants used in UnifiedFileIndex.
const (
	FileTypeText         FileType = "text"
	FileTypeBinary       FileType = "binary"
	FileTypeCompressed   FileType = "compressed"
	FileTypeSeekableZstd FileType = "seekable_zstd"
)

// FrameLineInfo describes a single frame inside a seekable-zstd file:
// where it lives in the compressed stream, where its decompressed
// bytes land, and which lines it contains.
//
// FirstLine is the line that holds the frame's first byte, which may
// have begun in an earlier frame. The lines a frame holds are the ones
// it ends with a line break (and, in the last frame, a last line that
// no break ends), so LastLine is FirstLine+LineCount-1. A frame inside
// a line longer than a frame ends no line: LineCount is 0, LastLine is
// FirstLine-1, and the next frame starts on the same line.
//
// 1-based line numbers match Python; 0-based frame index matches the
// zstd frame ordering.
type FrameLineInfo struct {
	Index              int   `json:"index"`
	CompressedOffset   int64 `json:"compressed_offset"`
	CompressedSize     int64 `json:"compressed_size"`
	DecompressedOffset int64 `json:"decompressed_offset"`
	DecompressedSize   int64 `json:"decompressed_size"`
	FirstLine          int64 `json:"first_line"`
	LastLine           int64 `json:"last_line"`
	LineCount          int64 `json:"line_count"`
}

// UnifiedFileIndex is the single cache schema used for all indexable
// files (text, compressed, seekable-zstd). Fields are nullable (pointer
// types) when they only apply to a subset of file types; the Python
// Pydantic model uses Optional[...] for exactly the same reason.
//
// Field order and JSON tag names match
// rx-python/src/rx/models.py::UnifiedFileIndex exactly. Do NOT reorder
// without updating the cross-format cache compatibility tests.
type UnifiedFileIndex struct {
	// Version & identification
	Version          int     `json:"version"`
	SourcePath       string  `json:"source_path"`
	SourceModifiedAt string  `json:"source_modified_at"`
	SourceSizeBytes  int64   `json:"source_size_bytes"`
	CreatedAt        string  `json:"created_at"`
	BuildTimeSeconds float64 `json:"build_time_seconds"`

	// Source identity. SourceModifiedAt and SourceSizeBytes alone
	// cannot tell a rewritten file from an untouched one: a copy that
	// restores the mtime, or an in-place edit that keeps the byte
	// count, leaves both unchanged. The inode number and the
	// inode-change time close that gap. Nothing can set ctime through
	// utime, so any write to the file moves it.
	//
	// Both are pointers because a filesystem may not report them and
	// because rx-python writes null when it cannot.
	SourceInode     *uint64 `json:"source_inode"`
	SourceChangedAt *string `json:"source_changed_at"`

	// The times validation compares, as nanoseconds since the Unix
	// epoch, and the device that holds the inode. SourceModifiedAt and
	// SourceChangedAt are the same times as local wall-clock text, kept
	// for a person reading the file: the text changes with the time
	// zone, so it is never compared. SourceCtimeNs and SourceDevice are
	// null when the filesystem does not report them, like SourceInode.
	SourceMtimeNs int64   `json:"source_mtime_ns"`
	SourceCtimeNs *int64  `json:"source_ctime_ns"`
	SourceDevice  *uint64 `json:"source_device"`

	// SourceFingerprint is a digest of the file size plus the first and
	// last 64 KiB. It is what catches a rewrite on a filesystem whose
	// ctime does not move, which is the common case inside containers
	// and on some network mounts.
	SourceFingerprint *string `json:"source_fingerprint"`

	// File type information
	FileType          FileType `json:"file_type"`
	CompressionFormat *string  `json:"compression_format"`
	IsText            bool     `json:"is_text"`

	// Basic metadata
	Permissions *string `json:"permissions"`
	Owner       *string `json:"owner"`

	// Line indexing
	LineIndex      []LineIndexEntry `json:"line_index"`
	IndexStepBytes *int64           `json:"index_step_bytes"`

	// Compression-specific
	DecompressedSizeBytes *int64   `json:"decompressed_size_bytes"`
	CompressionRatio      *float64 `json:"compression_ratio"`

	// Seekable-zstd specific
	FrameCount      *int   `json:"frame_count"`
	FrameSizeTarget *int64 `json:"frame_size_target"`
	// Frames: nullable schema field per Python model. // rule — documented schema fields must emit null (or their value),
	// never be absent. Using a typed `*[]FrameLineInfo` pointer gives us
	// three distinct states (nil = "null", empty = "[]", populated = [...])
	// matching Python's Optional[list[FrameLineInfo]] = None semantics.
	Frames *[]FrameLineInfo `json:"frames"`

	// Line counts and line-length statistics of the text. A plain or
	// stream-compressed file's index has every one of them; a
	// seekable-zstd index has line_count only, from its frame table,
	// and null for the rest, as rx-python writes it.
	LineCount               *int64   `json:"line_count"`
	EmptyLineCount          *int64   `json:"empty_line_count"`
	LineLengthMax           *int64   `json:"line_length_max"`
	LineLengthAvg           *float64 `json:"line_length_avg"`
	LineLengthMedian        *float64 `json:"line_length_median"`
	LineLengthP95           *float64 `json:"line_length_p95"`
	LineLengthP99           *float64 `json:"line_length_p99"`
	LineLengthStddev        *float64 `json:"line_length_stddev"`
	LineLengthMaxLineNumber *int64   `json:"line_length_max_line_number"`
	LineLengthMaxByteOffset *int64   `json:"line_length_max_byte_offset"`
	LineEnding              *string  `json:"line_ending"`

	// Prefix pattern detection. rx-go never fills these and writes
	// null; rx-python's analysis writes them, and the names are kept so
	// the two indexes keep one field list.
	PrefixPattern  *string  `json:"prefix_pattern"`
	PrefixRegex    *string  `json:"prefix_regex"`
	PrefixCoverage *float64 `json:"prefix_coverage"`
	PrefixLength   *int     `json:"prefix_length"`

	// TimeIndex is what every build records about the timestamps at
	// the start of the file's lines, or null when no timestamp format
	// was recognized in the first mebibyte of the text. rx-go only:
	// rx-python's model has no such field.
	TimeIndex *TimeIndex `json:"time_index"`

	// Journal is what the build found reading a systemd journal: the
	// entries it showed, left out and did not reach, and the facts of
	// the journal's header. Null for a file that is not a journal.
	// rx-go only: rx-python's model has no such field.
	Journal *JournalInfo `json:"journal"`
}

// JournalInfo is the journal section of a line index: what a full read
// of a systemd journal's text found, and some facts of its header. A
// damaged journal is read as far as it can be: an entry that cannot be
// read whole is left out, and the entries after the place where the
// entry list breaks off are not reached. Entries is always Shown +
// WithoutMessage + LeftOut + NotReached.
//
// The `_` field makes the schema itself nullable, for the reason
// LineLengthStats gives.
type JournalInfo struct {
	_                 struct{} `nullable:"true"`
	Entries           int64    `json:"entries" doc:"The entries the journal's header counts."`
	Shown             int64    `json:"shown" doc:"The entries in the text, each one line, or more for a message of several lines."`
	WithoutMessage    int64    `json:"without_message" doc:"The entries with no MESSAGE field, which journalctl does not show either."`
	LeftOut           int64    `json:"left_out" doc:"The damaged entries left out of the text: an entry any object of which cannot be read."`
	NotReached        int64    `json:"not_reached" doc:"The entries after the place where the journal's entry list breaks off, which no read can reach."`
	FirstDamagedEntry *int64   `json:"first_damaged_entry" doc:"The 1-based number, in the order of the entry list, of the first entry left out or not reached; null when none is."`
	DamageReason      *string  `json:"damage_reason" doc:"Why that entry was left out or not reached; null when none is."`
	State             string   `json:"state" enum:"online,offline,archived" doc:"The header's state: online while a writer has the journal open (or had it when it stopped without closing it), offline when closed, archived when rotated away."`
	Compact           bool     `json:"compact" doc:"Whether the journal is in compact mode."`
	SeqnumID          string   `json:"seqnum_id" doc:"The id of the counter that numbered the entries, as 32 lowercase hex digits; the journals of one journald share it."`
	HeadSeqnum        uint64   `json:"head_seqnum" doc:"The sequence number of the first entry, as the header gives it."`
	TailSeqnum        uint64   `json:"tail_seqnum" doc:"The sequence number of the last entry, as the header gives it."`
}

// TimeIndex is the time section of a line index: the timestamp format
// of the file, the range and the order of its timestamps, and, for each
// line-index checkpoint, the latest timestamp written before it.
//
// Every value is in milliseconds since the Unix epoch, in the file's
// frame: the UTC instant for a timestamp that carries a zone, and the
// wall-clock reading as if it were UTC for one that does not. The index
// never applies a time zone, so the values do not depend on the
// environment of the process that built it.
//
// A line's "own" timestamp is the one written on that line; a line
// without one (a traceback, a continuation line) has none and counts
// in nothing below.
type TimeIndex struct {
	// Format, Anchored, DayFirst and HasZone are the detected format,
	// with the JSON names internal/timestamps.Format uses.
	Format   string `json:"format"`
	Anchored bool   `json:"anchored"`
	DayFirst *bool  `json:"day_first"`
	HasZone  bool   `json:"has_zone"`
	// YearFromMtime is true for a format that writes no year: each
	// timestamp's year comes from the file's mtime (source_mtime_ns).
	YearFromMtime bool `json:"year_from_mtime"`
	// TimestampedLines is the number of lines with an own timestamp.
	TimestampedLines int64 `json:"timestamped_lines"`
	// First and Last are the first and the last line with an own
	// timestamp, in file order; null when no line has one.
	First *TimePoint `json:"first"`
	Last  *TimePoint `json:"last"`
	// Max is the line with the highest own timestamp in the whole file,
	// in the same frame as First and Last; when several lines share the
	// highest value, the first of them. It is null exactly when First
	// is. Last is not the highest when the lines go back in time, and
	// MaxBefore says nothing about the lines after the last checkpoint,
	// so a reader that needs the highest time of a file reads it here.
	Max *TimePoint `json:"max"`
	// FirstZoneOffsetMinutes is the zone offset, east of UTC, written
	// with the first timestamp of a file whose timestamps carry zones
	// (0 for `Z`, `UTC` and a line that carries no zone); null when
	// the file's timestamps carry none.
	FirstZoneOffsetMinutes *int `json:"first_zone_offset_minutes"`
	// BackwardSteps counts the lines whose own timestamp is more than
	// one second earlier than the latest timestamp before them.
	// MaxBackwardMs is the largest such step, 0 when there is none.
	BackwardSteps int64 `json:"backward_steps"`
	MaxBackwardMs int64 `json:"max_backward_ms"`
	// MaxBefore is aligned one-to-one with line_index: entry i is the
	// latest own timestamp of every line numbered below checkpoint i's
	// line, or null when none of those lines has one. It never
	// decreases.
	MaxBefore []*int64 `json:"max_before"`
	// FirstText is the timestamp of the first line, as that line writes
	// it (timestamps.Parser.Text: printable ASCII, other bytes escaped,
	// at most 64 bytes); null when no line has one. A client shows the
	// file's times in its own layout from it.
	FirstText *string `json:"first_text"`
	// ZoneOffsets lists where the zone offset the lines write changes,
	// in line order: the first entry names the first timestamped line,
	// and each later one the first line that writes another offset. A
	// line's stored value plus its offset is the wall clock it writes,
	// which is what a request that reads the file in another zone needs.
	// A line that writes no zone counts as offset 0 (its value is stored
	// as written), and in a file whose timestamps carry no zone every
	// line does, so the list is [[first, 0]]. It is empty when no line
	// has a timestamp, and null when the offset changes more often than
	// the index records (index.MaxZoneOffsets entries).
	ZoneOffsets []ZoneOffset `json:"zone_offsets"`
}

// TimePoint is one timestamped line: its timestamp, its 1-based line
// number and the byte offset where it starts in the file's text.
type TimePoint struct {
	Ms     int64 `json:"ms"`
	Line   int64 `json:"line"`
	Offset int64 `json:"offset"`
}

// IndexRequest is the body for POST /v1/index (background task).
//
// Threshold is a pointer with omitempty: on a request body that is how
// a field says "may be omitted", and huma marks it optional in the
// schema accordingly. The design contract's ban on omitempty is about
// response fields, where a reader has to be able to tell an absent key
// from a null one; nothing reads a request back.
//
// The schema allows no other property: a body that names one, such as
// the `analyze` and `analyze_window_lines` that contract 1 had, answers
// 422.
type IndexRequest struct {
	Path      string `json:"path" doc:"The file to index, or a directory: every file the file tree lists under it is indexed, recursively, one at a time. Must be inside a configured --search-root."`
	Force     bool   `json:"force,omitempty" doc:"Build the index again even when a valid one is stored; over a directory, for every file."`
	Threshold *int   "json:\"threshold,omitempty\" doc:\"The smallest file indexed, in MB; RX_LARGE_FILE_MB when absent. A single file below it is refused with 400; under a directory it is skipped with the reason. From -8796093022208 to 8796093022207 (the sizes whose byte count fits in 64 bits); another value is refused with 422 (`threshold must be at most 8796093022207, got <n>`) before the path is looked at.\"" // MB; nil = use env default
}

// IndexResponse is the body of GET /v1/index: the cached index of one
// file, projected for a client. It is a view of UnifiedFileIndex with
// client-facing names (path, size_bytes), the line-length statistics
// grouped, and counts precomputed. IndexTaskResult extends it with the
// fields a finished POST /v1/index task adds.
//
// Every field is always present; a value that does not apply is null.
// The shape follows rx-python's _unified_index_to_dict, except that
// rx-python leaves longest_line out when it has no line number.
type IndexResponse struct {
	Path             string   `json:"path" doc:"The indexed file."`
	FileType         FileType `json:"file_type" enum:"text,binary,compressed,seekable_zstd"`
	SizeBytes        int64    `json:"size_bytes" doc:"Size of the file on disk."`
	CreatedAt        string   `json:"created_at" doc:"When the index was built (ISO 8601)."`
	BuildTimeSeconds float64  `json:"build_time_seconds"`

	// LineIndex is never null: an index without checkpoints answers [].
	LineIndex    []LineIndexEntry `json:"line_index" nullable:"false"`
	IndexEntries int              `json:"index_entries" doc:"Number of line_index entries."`

	LineCount      *int64           `json:"line_count"`
	EmptyLineCount *int64           `json:"empty_line_count"`
	LineEnding     *string          `json:"line_ending" doc:"LF, CRLF, CR or mixed; null for a seekable zstd file."`
	LineLength     *LineLengthStats `json:"line_length" doc:"Line-length statistics; null for a seekable zstd file."`
	LongestLine    *LongestLine     `json:"longest_line" doc:"Where the longest line is; null for a seekable zstd file."`

	CompressionFormat     *string  `json:"compression_format"`
	DecompressedSizeBytes *int64   `json:"decompressed_size_bytes"`
	CompressionRatio      *float64 `json:"compression_ratio"`

	TimeSummary *TimeSummary `json:"time_summary" doc:"The timestamps of the file's lines; null when no timestamp format is recognized."`

	Journal *JournalInfo `json:"journal" doc:"What the build found reading a systemd journal: the entries its text shows, those left out as damaged and those not reached, and some facts of its header. Null for a file that is not a journal."`

	CLICommand string `json:"cli_command" doc:"The rx command that gives this answer."`
}

// TimeSummary is the client's view of an index's time section: the
// format of the timestamps at the start of the file's lines, their
// range and how often they step back. It leaves out max_before, which
// only a search by time needs.
//
// Values are milliseconds since the Unix epoch in the file's frame:
// UTC instants when HasZone is true, the wall-clock time as written
// (read as if it were UTC) when it is false. Nullable for the reason
// LineLengthStats gives.
type TimeSummary struct {
	_                struct{} `nullable:"true"`
	Format           string   `json:"format" enum:"iso,clf,ctime,syslog,slash,dotted,epoch" doc:"The timestamp format of the lines."`
	HasZone          bool     `json:"has_zone" doc:"Whether most timestamps carry a zone, so the values are UTC instants; false means wall-clock time read as UTC."`
	FirstMs          *int64   `json:"first_ms" doc:"The timestamp of the first line that carries one, in ms; null when no line carries one."`
	LastMs           *int64   `json:"last_ms" doc:"The timestamp of the last line that carries one, in ms; null when no line carries one."`
	TimestampedLines int64    `json:"timestamped_lines" doc:"How many lines carry a timestamp."`
	BackwardSteps    int64    `json:"backward_steps" doc:"How many lines carry a timestamp more than one second earlier than the latest one before them."`
	MaxBackwardMs    int64    `json:"max_backward_ms" doc:"The largest such step back, in ms; 0 when there is none."`
}

// IndexTaskResult is the result of a completed POST /v1/index task: the
// index it built or reused, plus where it is stored.
//
// IndexResponse is embedded, so its fields sit at the top level of the
// JSON object (encoding/json and huma both flatten an embedded struct).
type IndexTaskResult struct {
	IndexResponse
	Success   bool   `json:"success"`
	IndexPath string `json:"index_path" doc:"Where the index is stored in the cache."`
}

// LineLengthStats groups the line-length statistics of an index, in
// bytes.
//
// The `_` field makes the schema itself nullable: huma cannot mark a
// field that refers to a named object as nullable, so the object
// declares it once for every field that refers to it.
type LineLengthStats struct {
	_      struct{} `nullable:"true"`
	Max    int64    `json:"max"`
	Avg    *float64 `json:"avg"`
	Median *float64 `json:"median"`
	P95    *float64 `json:"p95"`
	P99    *float64 `json:"p99"`
	Stddev *float64 `json:"stddev"`
}

// LongestLine locates the longest line of an index. Nullable for the
// reason LineLengthStats gives.
type LongestLine struct {
	_          struct{} `nullable:"true"`
	LineNumber int64    `json:"line_number"`
	ByteOffset int64    `json:"byte_offset"`
}
