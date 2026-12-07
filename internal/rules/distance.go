package rules

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/wlame/rx-go/internal/durations"
)

// DistanceKind is what a distance counts.
type DistanceKind int

const (
	// Lines counts lines of the file.
	Lines DistanceKind = iota
	// Bytes counts bytes of the file's text.
	Bytes
	// Time counts milliseconds between two findings' times.
	Time
)

// String is lines, bytes or time.
func (k DistanceKind) String() string {
	return [...]string{Lines: "lines", Bytes: "bytes", Time: "time"}[k]
}

// Distance is one distance: lines (written as a bare whole number, 50),
// bytes of text (a whole number and B, KB, MB or GB, 1 KB = 1024 B) or
// time (a number and ms, s, m, h or d, in whole milliseconds).
type Distance struct {
	// Kind is what it counts.
	Kind DistanceKind
	// Amount is how many lines, bytes or milliseconds.
	Amount uint64
	// At is where it was written.
	At Span
}

// Canonical is the distance's one text: lines as a number, bytes in the
// largest unit that divides them (1024B is 1KB), time as a measure
// parameter prints it (60s is 1m).
func (d Distance) Canonical() string {
	return formatAmount(d.Kind, d.Amount)
}

// Range is a range of distances: at least Min when HasMin is true, at
// most Max when HasMax is true; at least one of the two is. It is
// written A..B, A.., ..B, or as a bare distance N, which means at most N.
type Range struct {
	// Kind is what both ends count.
	Kind DistanceKind
	// Min and Max are the ends, in Kind's unit (lines, bytes or
	// milliseconds). An end that is not set is 0.
	Min, Max uint64
	// HasMin and HasMax say which ends are set: 0..50 has a Min of 0,
	// ..50 has none.
	HasMin, HasMax bool
	// At is where it was written.
	At Span
}

// Canonical is the range's one text: ..50, 20.. or 20..50, each end as
// Distance.Canonical writes it. A bare 50 is ..50.
func (r Range) Canonical() string {
	low, high := "", ""
	if r.HasMin {
		low = formatAmount(r.Kind, r.Min)
	}
	if r.HasMax {
		high = formatAmount(r.Kind, r.Max)
	}
	return low + rangeMark + high
}

// rangeMark stands between the two ends of a range.
const rangeMark = ".."

// byteUnits are the byte units, largest first: the printer takes the
// first that divides an amount.
var byteUnits = []struct {
	name string
	size uint64
}{
	{"GB", 1 << 30},
	{"MB", 1 << 20},
	{"KB", 1 << 10},
	{"B", 1},
}

// byteMisspellings are unit spellings that look like bytes but are not
// written so, in upper case, with the unit meant. m alone is minutes,
// never megabytes.
var byteMisspellings = map[string]string{
	"K": "KB", "KB": "KB",
	"M": "MB", "MB": "MB",
	"G": "GB", "GB": "GB",
	"B": "B",
}

// timeSuffixes end the texts that are meant as times (s ends ms too):
// durations.Parse says best what is wrong with one. Any other text that
// is no distance gets the general form.
var timeSuffixes = []string{"s", "m", "h", "d"}

// formatAmount is the canonical text of amount units of kind.
func formatAmount(kind DistanceKind, amount uint64) string {
	switch kind {
	case Bytes:
		for _, u := range byteUnits {
			if amount != 0 && amount%u.size == 0 {
				return strconv.FormatUint(amount/u.size, 10) + u.name
			}
		}
		return "0B"
	case Time:
		// INVARIANT: a time distance is at most durations.MaxDays days, so
		// its nanoseconds fit a time.Duration.
		return durations.Format(time.Duration(amount) * time.Millisecond) //nolint:gosec // bounded, see above
	}
	return strconv.FormatUint(amount, 10)
}

// looksLikeDistance reports whether a word is a distance or a range by
// its look: it starts with a digit or a dot. Inside a function such a
// word is read as one, never as a name.
func looksLikeDistance(word string) bool {
	return word != "" && (isDigit(word[0]) || word[0] == '.')
}

// notADistance is the error of a word at a place that does not read as a
// distance; reason names the right form.
func notADistance(at Span, reason string) *Error {
	return &Error{At: at, Message: reason, unreadDistance: true}
}

// parseDistance reads the distance text, written at a place. It refuses
// a text that is no distance, a byte unit written another way (18K:
// write 18KB), a time that is not whole milliseconds or that
// durations.Parse refuses, and a number too large.
func parseDistance(text string, at Span) (Distance, error) {
	digits := 0
	for digits < len(text) && isDigit(text[digits]) {
		digits++
	}
	number, suffix := text[:digits], text[digits:]
	if number != "" {
		if size, ok := unitSize(suffix); ok {
			amount, err := strconv.ParseUint(number, 10, 64)
			if err != nil || amount*size/size != amount {
				return Distance{}, notADistance(at, text+" is too large")
			}
			kind := Bytes
			if suffix == "" {
				kind = Lines
			}
			return Distance{Kind: kind, Amount: amount * size, At: at}, nil
		}
		if unit, ok := byteMisspellings[strings.ToUpper(suffix)]; ok && suffix != "m" {
			reason := fmt.Sprintf("%s: write %s%s for bytes", text, number, unit)
			if suffix == "M" {
				reason += fmt.Sprintf("; %sm, in lower case, is minutes", number)
			}
			return Distance{}, notADistance(at, reason)
		}
	}
	ms, err := parseTime(text)
	if err != nil {
		return Distance{}, notADistance(at, err.Error())
	}
	return Distance{Kind: Time, Amount: ms, At: at}, nil
}

// unitSize is what one unit after a whole number counts: 1 line for no
// unit, the bytes of a byte unit. It is false for any other suffix.
func unitSize(suffix string) (uint64, bool) {
	if suffix == "" {
		return 1, true
	}
	for _, u := range byteUnits {
		if u.name == suffix {
			return u.size, true
		}
	}
	return 0, false
}

// parseTime reads a time distance in whole milliseconds.
func parseTime(text string) (uint64, error) {
	d, err := durations.Parse(text)
	if err != nil {
		for _, suffix := range timeSuffixes {
			if strings.HasSuffix(text, suffix) {
				return 0, err
			}
		}
		return 0, fmt.Errorf("%s is not a distance: write lines as 50, bytes as 18KB, or a time as 500ms, 20m or 1d", text)
	}
	if d%time.Millisecond != 0 {
		return 0, fmt.Errorf("%s is not a whole number of milliseconds: a finding's time is kept in milliseconds", text)
	}
	// durations.Parse refuses a negative duration.
	return uint64(d / time.Millisecond), nil //nolint:gosec // never negative
}

// parseRange reads the range text, written at a place. It refuses an end
// that is no distance, .. alone, more than one .., two ends of different
// kinds, and a lower end above the upper one.
func parseRange(text string, at Span) (Range, error) {
	low, high, isRange := strings.Cut(text, rangeMark)
	if !isRange {
		d, err := parseDistance(text, at)
		return Range{Kind: d.Kind, Max: d.Amount, HasMax: true, At: at}, err
	}
	if strings.Contains(high, rangeMark) {
		return Range{}, notADistance(at, text+": a range has one "+rangeMark)
	}
	if low == "" && high == "" {
		return Range{}, errorAt(at, "%s: a range needs an end, as 20.., ..50 or 20..50", text)
	}
	r := Range{HasMin: low != "", HasMax: high != "", At: at}
	var lower, upper Distance
	var err error
	if r.HasMin {
		if lower, err = parseDistance(low, Span{at.Start, at.Start + len(low)}); err != nil {
			return Range{}, err
		}
		r.Kind, r.Min = lower.Kind, lower.Amount
	}
	if r.HasMax {
		if upper, err = parseDistance(high, Span{at.End - len(high), at.End}); err != nil {
			return Range{}, err
		}
		r.Kind, r.Max = upper.Kind, upper.Amount
	}
	if r.HasMin && r.HasMax {
		if lower.Kind != upper.Kind {
			return Range{}, errorAt(upper.At, "%s: both ends of a range count one unit, and these count %s and %s",
				text, lower.Kind, upper.Kind)
		}
		if lower.Amount > upper.Amount {
			return Range{}, errorAt(at, "%s: the lower end is above the upper end", text)
		}
	}
	return r, nil
}

// QuotingHint is the sentence for a value that is only a distance or
// only a range, "" for any other value.
//
// Unquoted, a shell expands --rule={a,b,1h} into --rule=a --rule=b
// --rule=1h. The last value is a distance, which is never a whole
// condition, so the hint tells the user what happened: "1h is a
// distance: was the condition quoted?". A caller asks this for a value
// that failed as a condition: a bare number is also a name a signature
// may have (404).
func QuotingHint(value string) string {
	word := strings.TrimSpace(value)
	if !looksLikeDistance(word) {
		return ""
	}
	if _, err := parseRange(word, Span{0, len(word)}); err != nil {
		return ""
	}
	what := "a distance"
	if strings.Contains(word, rangeMark) {
		what = "a range"
	}
	return fmt.Sprintf("%s is %s: was the condition quoted?", word, what)
}
