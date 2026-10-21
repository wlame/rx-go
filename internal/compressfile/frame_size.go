package compressfile

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// MinFrameSize is the smallest frame size a caller may ask for, in
// bytes. A frame holds at least one byte of text; a smaller "frame" has
// no meaning, and the encoder would replace it with its default without
// a word (Options.FrameSize: zero means the default). Both parsers of a
// frame size, `rx compress --frame-size` and the frame_size field of
// POST /v1/compress, refuse such a value before the encoder sees it.
const MinFrameSize = 1

// MaxFrameSize is the largest frame size a caller may ask for, 128 MiB.
// A frame is held whole in memory while it is compressed (its header
// carries its size), and rx reads a file whose frames exceed its
// 128 MiB decoding window as one plain zstd stream, without its seek
// table; a larger frame is never useful.
const MaxFrameSize = 128 << 20

// maxFrameSizeWords is MaxFrameSize as the refusal names it.
const maxFrameSizeWords = "128 MiB"

// ErrFrameSizeBelowMinimum is the error for a frame size below
// MinFrameSize. A parser wraps it with the name of its flag or field
// (`--frame-size must be at least 1 byte`, `frame_size must be at least
// 1 byte`), and a caller tells it from a value that could not be read
// with errors.Is: the HTTP handler answers 422 for a size out of range
// and 400 for one it cannot read, as it does for every other field.
var ErrFrameSizeBelowMinimum = fmt.Errorf("must be at least %d byte", MinFrameSize)

// ErrFrameSizeAboveMaximum is the error for a frame size above
// MaxFrameSize, wrapped and told apart as ErrFrameSizeBelowMinimum is.
var ErrFrameSizeAboveMaximum = errors.New("must be at most " + maxFrameSizeWords)

// CheckFrameSize returns ErrFrameSizeBelowMinimum when bytes is below
// MinFrameSize, ErrFrameSizeAboveMaximum when it is above MaxFrameSize,
// and nil otherwise.
func CheckFrameSize(bytes int64) error {
	switch {
	case bytes < MinFrameSize:
		return ErrFrameSizeBelowMinimum
	case bytes > MaxFrameSize:
		return ErrFrameSizeAboveMaximum
	}
	return nil
}

// FrameSizeNames is how a parser of a frame size names what it reads:
// Value before the text of a value it cannot read, Bound before
// `must be at least` and `must be at most`.
type FrameSizeNames struct {
	Value string
	Bound string
}

// CLIFrameSizeNames names `rx compress --frame-size`.
var CLIFrameSizeNames = FrameSizeNames{Value: "frame-size", Bound: "--frame-size"}

// HTTPFrameSizeNames names the frame_size of POST /v1/compress.
var HTTPFrameSizeNames = FrameSizeNames{Value: "frame_size", Bound: "frame_size"}

// frameSizeSuffixes are the suffixes in the order they are tried: the
// two-letter ones first, so `4MB` is read as `4` and `MB`, not `4M` and
// `B`.
var frameSizeSuffixes = []struct {
	tag      string
	multiple int64
}{
	{"GB", 1 << 30},
	{"MB", 1 << 20},
	{"KB", 1 << 10},
	{"G", 1 << 30},
	{"M", 1 << 20},
	{"K", 1 << 10},
	{"B", 1},
}

// ParseFrameSize reads a human-readable size in bytes, naming the value
// as names says.
//
// The grammar, after surrounding spaces are trimmed and the value is
// upper-cased: a bare integer `[+-]?[0-9]+` is bytes (a value beyond the
// int64 range is `value out of range`); a decimal number
// `[+-]?[0-9]+(\.[0-9]+)?` followed by `GB MB KB G M K B` (spaces allowed
// between them) is multiplied by that binary multiple and truncated
// toward zero (`1.5M` is 1572864). The checks run in this order: empty,
// missing number, grammar, at least one byte, at most 128 MiB.
//
// The errors read `frame-size is empty`, `frame-size missing number
// before MB`, `frame-size "4X": strconv.ParseInt: parsing "4X": invalid
// syntax`, `frame-size "1e3K": strconv.ParseFloat: parsing "1E3":
// invalid syntax`, `--frame-size must be at least 1 byte, got 0` and
// `--frame-size must be at most 128 MiB, got 2G` (for CLIFrameSizeNames).
// The last two wrap ErrFrameSizeBelowMinimum and
// ErrFrameSizeAboveMaximum.
func ParseFrameSize(s string, names FrameSizeNames) (int64, error) {
	up := strings.ToUpper(strings.TrimSpace(s))
	if up == "" {
		return 0, fmt.Errorf("%s is empty", names.Value)
	}
	for _, sf := range frameSizeSuffixes {
		if !strings.HasSuffix(up, sf.tag) {
			continue
		}
		number := strings.TrimSpace(strings.TrimSuffix(up, sf.tag))
		if number == "" {
			return 0, fmt.Errorf("%s missing number before %s", names.Value, sf.tag)
		}
		value, err := parseDecimal(number)
		if err != nil {
			return 0, fmt.Errorf("%s %q: %w", names.Value, s, err)
		}
		// The multiples are powers of two, exact in a double. Go's
		// int64() of a float outside the int64 range is not defined, so
		// the bounds are checked on the float: a product below 1 truncates
		// to 0 or less, one at or above MaxFrameSize+1 truncates above the
		// cap, and anything between converts exactly toward zero.
		product := value * float64(sf.multiple)
		switch {
		case product < MinFrameSize:
			return 0, frameSizeOutOfBounds(s, names, ErrFrameSizeBelowMinimum)
		case product >= MaxFrameSize+1:
			return 0, frameSizeOutOfBounds(s, names, ErrFrameSizeAboveMaximum)
		}
		return int64(product), nil
	}
	value, err := strconv.ParseInt(up, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s %q: %w", names.Value, s, err)
	}
	if err := CheckFrameSize(value); err != nil {
		return 0, frameSizeOutOfBounds(s, names, err)
	}
	return value, nil
}

// frameSizeOutOfBounds wraps a bound error with the flag or field name
// and the value as given, trimmed.
func frameSizeOutOfBounds(s string, names FrameSizeNames, bound error) error {
	return fmt.Errorf("%s %w, got %s", names.Bound, bound, strings.TrimSpace(s))
}

// parseDecimal reads a decimal number `[+-]?[0-9]+(\.[0-9]+)?`, rounded
// to the nearest double. Any other spelling strconv.ParseFloat would
// take (`1_000`, `0x1p4`, `1e3`, `.5`, `1.`, `inf`, `nan`) is the
// *strconv.NumError ParseFloat gives for invalid syntax; a number too
// large for a double is ParseFloat's own `value out of range`.
func parseDecimal(number string) (float64, error) {
	if !isDecimal(number) {
		return 0, &strconv.NumError{Func: "ParseFloat", Num: number, Err: strconv.ErrSyntax}
	}
	return strconv.ParseFloat(number, 64)
}

// isDecimal reports whether s is `[+-]?[0-9]+(\.[0-9]+)?`.
func isDecimal(s string) bool {
	unsigned := s
	if strings.HasPrefix(s, "+") || strings.HasPrefix(s, "-") {
		unsigned = s[1:]
	}
	whole, fraction, hasDot := strings.Cut(unsigned, ".")
	if hasDot {
		return isDigits(whole) && isDigits(fraction)
	}
	return isDigits(whole)
}

// isDigits reports whether s is one or more ASCII digits.
func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
