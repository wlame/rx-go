package rules

// The findings of one file, as a rule reads them. The scan and the
// findings cache have richer types of their own (internal/sigscan); this
// package is below them and cannot import them, so the caller hands it
// the few numbers a rule looks at.

// Finding is the place and the time of one finding.
type Finding struct {
	// StartLine and EndLine are its first and last line, counted from 1.
	StartLine, EndLine int64
	// StartOffset is where its first line starts in the text, EndOffset
	// just past its last line, the line break included.
	StartOffset, EndOffset int64
	// TimeMS is the time of its first line in milliseconds, in the file's
	// own frame, as the scan stores it. Nil when it has none: such a
	// finding takes no part in a time distance.
	TimeMS *int64
}

// SignatureFindings are the findings of one signature in a file.
type SignatureFindings struct {
	// Findings are the findings the scan kept, by first line, then last
	// line.
	Findings []Finding
	// Count is how many findings the file has, those past the scan's cap
	// included. A count above len(Findings) says that the cap cut the
	// list.
	Count int64
}

// FileEnds are the start and the end of a file, which START and END stand
// for. The lines and bytes are those of the text the scan read, so they
// describe the text the findings describe; the times are in the frame of
// the findings' times.
type FileEnds struct {
	// Lines and Bytes are the length of the text. A last line without a
	// line break counts as a line.
	Lines, Bytes int64
	// FirstTimeMS and LastTimeMS are the times of the first and the last
	// stamped line. Nil when the caller did not read them (Condition's
	// FileTimes says which a condition needs) or the file cannot give
	// them.
	FirstTimeMS, LastTimeMS *int64
}

// FileFindings is what a rule is evaluated over: one file.
type FileFindings struct {
	// BySignature are the findings by signature id. A signature the
	// condition names and the map lacks counts as having no finding;
	// signatures the condition does not name are not looked at.
	BySignature map[string]SignatureFindings
	// HasTimestamps says whether the file has a timestamp format rx
	// knows.
	HasTimestamps bool
	// Ends are the start and the end of the file.
	Ends FileEnds
}
