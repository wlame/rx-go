package rxtypes

// RuleRef is a rule a trace evaluated: one value of TraceResponse.Rules.
// Its ID, Level and Name are nil (null) for a condition given on the
// command line rather than by a rule's id.
type RuleRef struct {
	ID         *string  `json:"id" doc:"The rule's id; null for a condition given inline."`
	Condition  string   `json:"condition" doc:"The condition in canonical form: words and round brackets."`
	Signatures []string `json:"signatures" nullable:"false" doc:"The signatures the condition names, in catalogue order: what the run scanned for the rule."`
	NeedsTimes bool     `json:"needs_times" doc:"The condition compares times, so the run read them."`
	Level      *string  `json:"level" doc:"The rule's level; null for a condition given inline."`
	Name       *string  `json:"name" doc:"The rule's short title; null for a condition given inline."`
}

// RuleResult is one rule's answer for one file: one element of
// TraceResponse.RuleResults.
type RuleResult struct {
	Rule            string         `json:"rule" doc:"The rule's key in rules."`
	File            string         `json:"file" doc:"The file's id in files."`
	Matched         bool           `json:"matched" doc:"The condition holds for the file."`
	Complete        bool           `json:"complete" doc:"matched is final: false when a signature the condition needs reached RX_FINDINGS_MAX_PER_SIGNATURE and the findings past the cap could change the answer."`
	UntimedFindings int            `json:"untimed_findings" doc:"Findings at an end of a time distance that had no time and took no part in it."`
	Matches         []RuleMatch    `json:"matches" nullable:"false" doc:"The first match: one element when matched, empty otherwise."`
	Error           *RuleFileError `json:"error" doc:"Why the file could not be evaluated; null when it was."`
}

// RuleMatch is one match of a rule in a file: the finding bound to each
// term that made the condition true.
type RuleMatch struct {
	Terms []RuleTerm `json:"terms" nullable:"false" doc:"The finding bound to each term that made the condition true, by the term's position in the condition."`
}

// RuleTerm is the finding bound to one term of a rule's condition.
type RuleTerm struct {
	Term        int    `json:"term" doc:"The term's position in the condition, from 1 in written order."`
	Operand     string `json:"operand" doc:"The selection word of the term's operand that named the signature found (disk-full, group:memory)."`
	Signature   string `json:"signature" doc:"The id of the signature found."`
	StartLine   int64  `json:"start_line" doc:"The finding's first line, 1-based."`
	EndLine     int64  `json:"end_line" doc:"The finding's last line."`
	StartOffset int64  `json:"start_offset" doc:"The byte offset the finding's first line starts at."`
	EndOffset   int64  `json:"end_offset" doc:"The byte offset just past the finding's last line."`
	TimeMS      *int64 `json:"time_ms" doc:"The finding's time_ms; null without one or when the run read no times."`
}

// RuleFileError says why a rule could not be evaluated on a file.
type RuleFileError struct {
	Code    string `json:"code" doc:"no_timestamps: the condition compares times and the file has none; no_first_time, no_last_time: a time distance reaches START or END and the file cannot give its first or last time (a stream-compressed file has no last time without an index); not_scanned: the file's scan failed (skip_reasons says why)."`
	Message string `json:"message" doc:"The reason in words."`
}
