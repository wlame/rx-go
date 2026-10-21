package compressfile

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// The bounds both parsers share: a frame holds at least one byte and at
// most 128 MiB.
func TestCheckFrameSize(t *testing.T) {
	for bytes, wantErr := range map[int64]error{
		-1: ErrFrameSizeBelowMinimum, 0: ErrFrameSizeBelowMinimum,
		1: nil, 4 << 20: nil, MaxFrameSize: nil,
		MaxFrameSize + 1: ErrFrameSizeAboveMaximum,
	} {
		if err := CheckFrameSize(bytes); !errors.Is(err, wantErr) || (wantErr == nil) != (err == nil) {
			t.Errorf("CheckFrameSize(%d) = %v, want %v", bytes, err, wantErr)
		}
	}
}

func TestParseFrameSize_ReadsTheDocumentedForms(t *testing.T) {
	for in, want := range map[string]int64{
		"4M": 4 << 20, " 4m ": 4 << 20, "4 MB": 4 << 20, "16mb": 16 << 20,
		"64K": 64 << 10, "1.5M": 1572864, "0.5K": 512, "1.999B": 1,
		"+2K": 2048, "100": 100, "+5": 5, "00012": 12,
		"128M": MaxFrameSize, "0.125GB": MaxFrameSize, "134217728": MaxFrameSize,
	} {
		got, err := ParseFrameSize(in, CLIFrameSizeNames)
		if err != nil || got != want {
			t.Errorf("ParseFrameSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
}

// A spelling strconv.ParseFloat reads but the grammar does not is
// unreadable, quoted as given and with the number upper-cased.
func TestParseFrameSize_AGoFloatSpellingOutsideTheGrammarIsUnreadable(t *testing.T) {
	for in, number := range map[string]string{
		"1_000K": "1_000", "0x1p4K": "0X1P4", "1e3K": "1E3", "infK": "INF",
		"NANB": "NAN", ".5M": ".5", "1.M": "1.", "1e400B": "1E400",
		"-1e3K": "-1E3", "0x1p40B": "0X1P40", "1E-10G": "1E-10",
	} {
		_, err := ParseFrameSize(in, CLIFrameSizeNames)
		want := fmt.Sprintf("frame-size %q: strconv.ParseFloat: parsing %q: invalid syntax", in, number)
		if err == nil || err.Error() != want {
			t.Errorf("ParseFrameSize(%q) = %v, want %q", in, err, want)
		}
		if errors.Is(err, ErrFrameSizeBelowMinimum) || errors.Is(err, ErrFrameSizeAboveMaximum) {
			t.Errorf("ParseFrameSize(%q): an unreadable value must not be a bound error", in)
		}
	}
	_, err := ParseFrameSize("0x1p20B", HTTPFrameSizeNames)
	if want := `frame_size "0x1p20B": strconv.ParseFloat: parsing "0X1P20": invalid syntax`; err == nil || err.Error() != want {
		t.Errorf("HTTP: %v, want %q", err, want)
	}
}

func TestParseFrameSize_ASizeAbove128MiBIsRefusedWithTheValueAsGiven(t *testing.T) {
	for _, in := range []string{"2G", "129M", "134217729", " 0.2GB ", "99999999999999999999G", "9223372036854775807"} {
		_, err := ParseFrameSize(in, CLIFrameSizeNames)
		want := "--frame-size must be at most 128 MiB, got " + strings.TrimSpace(in)
		if err == nil || err.Error() != want {
			t.Errorf("ParseFrameSize(%q) = %v, want %q", in, err, want)
		}
		if !errors.Is(err, ErrFrameSizeAboveMaximum) {
			t.Errorf("ParseFrameSize(%q): want ErrFrameSizeAboveMaximum", in)
		}
	}
	_, err := ParseFrameSize("2G", HTTPFrameSizeNames)
	if want := "frame_size must be at most 128 MiB, got 2G"; err == nil || err.Error() != want {
		t.Errorf("HTTP: %v, want %q", err, want)
	}
}

func TestParseFrameSize_TheOlderRefusalsKeepTheirWords(t *testing.T) {
	for in, want := range map[string]string{
		"":                    "frame-size is empty",
		"MB":                  "frame-size missing number before MB",
		"0":                   "--frame-size must be at least 1 byte, got 0",
		"-1K":                 "--frame-size must be at least 1 byte, got -1K",
		"0.1B":                "--frame-size must be at least 1 byte, got 0.1B",
		"4X":                  `frame-size "4X": strconv.ParseInt: parsing "4X": invalid syntax`,
		"1_000":               `frame-size "1_000": strconv.ParseInt: parsing "1_000": invalid syntax`,
		"9223372036854775808": `frame-size "9223372036854775808": strconv.ParseInt: parsing "9223372036854775808": value out of range`,
	} {
		_, err := ParseFrameSize(in, CLIFrameSizeNames)
		if err == nil || err.Error() != want {
			t.Errorf("ParseFrameSize(%q) = %v, want %q", in, err, want)
		}
	}
}

func TestParseFrameSize_ADecimalBeyondADoubleIsOutOfRange(t *testing.T) {
	number := "1" + strings.Repeat("0", 400)
	in := number + "B"
	_, err := ParseFrameSize(in, CLIFrameSizeNames)
	want := fmt.Sprintf("frame-size %q: strconv.ParseFloat: parsing %q: value out of range", in, number)
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}
