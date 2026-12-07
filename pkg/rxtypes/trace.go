package rxtypes

// Submatch is a single regex match within a matched line.
//
// Submatches are derived from ripgrep's --json output and represent
// byte positions (NOT rune indices) into Match.LineText. This matches
// Python re.Match.start()/end() semantics on a bytes object.
type Submatch struct {
	Text  string `json:"text"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

// ContextLine is a non-matching line shown around a match.
//
// Both numbers are the line's position in the file whenever the scan
// could work it out, which is every completed scan: the workers count
// newlines as they read, so a file split across chunks is numbered as
// one file. A scan cut short by a max_results cap can leave a line
// unnumbered, and AbsoluteLineNumber is then -1 while
// RelativeLineNumber holds its number counted from the first line of
// its chunk: 0 or below for a line read just before the chunk to
// complete a window.
//
// LineText holds at most RX_MAX_LINE_TEXT_BYTES bytes of the line (1 MiB
// by default). A longer line is cut at the start of a UTF-8 character
// at or before that many bytes, and LineTextTruncated says so; the
// offset and numbers are still the whole line's.
type ContextLine struct {
	RelativeLineNumber int    `json:"relative_line_number"`
	AbsoluteLineNumber int    `json:"absolute_line_number"`
	LineText           string `json:"line_text"`
	AbsoluteOffset     int64  `json:"absolute_offset"`
	LineTextTruncated  bool   `json:"line_text_truncated" doc:"True when line_text holds only the first RX_MAX_LINE_TEXT_BYTES bytes of a longer line."`
}

// Match is a single matched line returned by the trace engine.
//
// RelativeLineNumber and AbsoluteLineNumber follow the same rule as
// ContextLine: both hold the line's position in the file for a
// completed scan, and only a scan a cap cut short can leave
// AbsoluteLineNumber at -1.
//
// Pattern and File are ID strings (e.g. "p1", "f1") that index into
// TraceResponse.Patterns and TraceResponse.Files respectively. This
// indirection matches Python's design and keeps the response compact
// when the same pattern/file pair is reported many times. A line that
// several patterns match is one Match per pattern, and Submatches are
// that pattern's own matches on the line, as a search for the pattern
// alone reports them.
//
// One line cannot make a match unbounded. LineText is cut like a
// ContextLine's (LineTextTruncated), and Submatches lists at most
// RX_MAX_SUBMATCHES_PER_LINE of the line's submatches (10,000 by
// default), only those that start inside LineText. SubmatchesTruncated
// is true when the list may leave some out: the line had more than the
// cap, or LineText is cut and the list covers only the text it holds. A
// submatch that runs past the end of a cut LineText keeps its true Start
// and End and the part of its text that LineText holds. Offset and the
// line numbers are always the whole line's.
type Match struct {
	Pattern             string     `json:"pattern"`
	File                string     `json:"file"`
	Offset              int64      `json:"offset"`
	RelativeLineNumber  *int       `json:"relative_line_number"`
	AbsoluteLineNumber  int        `json:"absolute_line_number"`
	LineText            *string    `json:"line_text"`
	Submatches          []Submatch `json:"submatches"`
	LineTextTruncated   bool       `json:"line_text_truncated" doc:"True when line_text holds only the first RX_MAX_LINE_TEXT_BYTES bytes of a longer line."`
	SubmatchesTruncated bool       `json:"submatches_truncated" doc:"True when submatches may leave some of the line's submatches out: the line had more than RX_MAX_SUBMATCHES_PER_LINE, or line_text is cut and the list covers only the text it holds."`
	// TimeMS is the one member a match may lack: a search that read no
	// times leaves it out (MatchTime), so its answer keeps the shape it
	// had before the member existed.
	TimeMS MatchTime `json:"time_ms,omitzero" doc:"Time of the matched line in milliseconds since the Unix epoch (its own timestamp, or that of the nearest earlier stamped line within RX_TIMESTAMP_LOOKBACK_KB); null when there is none. Present only when the search asked for times (rx trace --time, time=true)."`
}

// SkippedFile names a path a search passed over, or did not search in
// full, and says why: for example "not a text file: a NUL byte in its
// first 8 KiB", "permission denied", a symbolic link the walk refused,
// or "not searched in full: …" for a compressed file whose matches up to
// the damage are kept. It is the shape `rx index` gives its
// skip_reasons too.
type SkippedFile struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// TraceResponse is the full response shape for GET /v1/trace.
//
// every schema-documented field must emit
// an explicit null when unset — omitempty is only acceptable for fields
// that are "extensions" NOT part of the advertised schema. All fields
// below are documented in rx-python/src/rx/models.py::TraceResponse and
// Python emits each as either its typed value or null.
//
// CLICommand is typed as *string because Go's string zero value is the
// empty string, which JSON marshals as "" (not null). Python emits null
// for an unset CLICommand, so we use a pointer to preserve that
// distinction.
//
// Signatures, Findings and FindingSummary are the answer of a trace with
// signatures (`rx trace --signatures`). A trace without them leaves the
// three out of the JSON entirely, so its answer keeps the shape it had
// before they existed: `omitzero` drops a nil map or slice, and keeps
// an empty one, so a trace with signatures that found nothing still
// answers `"findings": []`. Rules and RuleResults are the answer of a trace
// with rules (`rx trace --rule`), left out of every other answer in the
// same way.
type TraceResponse struct {
	RequestID     string                   `json:"request_id"`
	Path          []string                 `json:"path" nullable:"false"`
	Time          float64                  `json:"time"`
	Patterns      map[string]string        `json:"patterns"`
	Files         map[string]string        `json:"files"`
	Matches       []Match                  `json:"matches" nullable:"false"`
	ScannedFiles  []string                 `json:"scanned_files" nullable:"false"`
	SkippedFiles  []string                 `json:"skipped_files" nullable:"false"`
	SkipReasons   []SkippedFile            `json:"skip_reasons" nullable:"false" doc:"Why each path of skipped_files was passed over or not searched in full, one entry per path in the same order."`
	MaxResults    *int                     `json:"max_results"`
	FileChunks    map[string]int           `json:"file_chunks"`
	ContextLines  map[string][]ContextLine `json:"context_lines"`
	BeforeContext *int                     `json:"before_context"`
	AfterContext  *int                     `json:"after_context"`
	CLICommand    *string                  `json:"cli_command"`

	// Signatures describes every signature of the selection, by id.
	Signatures map[string]SignatureRef `json:"signatures,omitzero" doc:"Every signature of the selection, by id (rx trace --signatures only)."`
	// Findings are the findings of every scanned file, ordered by file
	// id, first line, last line, then signature id (CompareFindings).
	Findings []Finding `json:"findings,omitzero" nullable:"false" doc:"The findings of every scanned file, ordered by file id, first line, last line, then signature id (rx trace --signatures only)."`
	// FindingSummary is what the scan of each file found, by file id.
	FindingSummary map[string]FileFindingSummary `json:"finding_summary,omitzero" doc:"What the signature scan of each file found, by file id (rx trace --signatures only)."`

	// Rules describes every rule of the run, by its key.
	Rules map[string]RuleRef `json:"rules,omitzero" doc:"Every rule of the run, by its key: the rule's id, or the canonical text of a condition given inline (rx trace --rule only: the command line only, for now)."`
	// RuleResults are the rules' answers, by rule in command-line order,
	// then by file id.
	RuleResults []RuleResult `json:"rule_results,omitzero" nullable:"false" doc:"Each rule's answer for each file, by rule in command-line order, then by file id (rx trace --rule only: the command line only, for now)."`
}
