// Package durations reads and writes a duration the way a signature
// file and a rule condition write one: a whole number of days ("1d") or
// Go's duration syntax ("500ms", "60s", "1h30m"), from 0 to ten years.
package durations

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Day is the length of the "d" unit.
const Day = 24 * time.Hour

// MaxDays is the longest duration Parse takes, in days (about ten
// years). Every use's own range is far shorter; the bound is checked
// before a day count is multiplied into a time.Duration, so a large
// count is refused rather than wrapped around to a small value.
const MaxDays = 3650

// units are the units Format writes, largest first: it takes the
// largest that divides the value.
var units = []struct {
	suffix string
	unit   time.Duration
}{
	{"d", Day},
	{"h", time.Hour},
	{"m", time.Minute},
	{"s", time.Second},
	{"ms", time.Millisecond},
}

// Parse reads a duration: a whole number of days ("1d"), or Go's
// duration syntax. It refuses a negative duration and one longer than
// MaxDays days; the error is a sentence that quotes the text and says
// what to write.
func Parse(text string) (time.Duration, error) {
	tooLong := fmt.Errorf("%q is longer than %dd", text, MaxDays)
	if days, ok := strings.CutSuffix(text, "d"); ok {
		n, err := strconv.ParseInt(days, 10, 64)
		switch {
		case err != nil && errors.Is(err, strconv.ErrRange):
			return 0, tooLong
		case err != nil || n < 0:
			return 0, fmt.Errorf("%q is not a duration: write a whole number of days, such as 1d", text)
		case n > MaxDays:
			return 0, tooLong
		}
		return time.Duration(n) * Day, nil
	}
	// time.ParseDuration refuses a value that does not fit a
	// time.Duration with the same error as a typo, so one message
	// covers both.
	d, err := time.ParseDuration(text)
	switch {
	case err != nil:
		return 0, fmt.Errorf("%q is not a duration of at most %dd: write a number and a unit (ms, s, m, h, d), such as 60s",
			text, MaxDays)
	case d < 0:
		return 0, fmt.Errorf("%q is negative: a duration is 0 or more", text)
	case d > MaxDays*Day:
		return 0, tooLong
	}
	return d, nil
}

// Format writes a duration in the largest unit that divides it exactly
// ("60s" is "1m", "90s" stays "90s"); one that is not whole
// milliseconds is written in Go's syntax.
func Format(d time.Duration) string {
	if d == 0 {
		return "0s"
	}
	for _, u := range units {
		if d%u.unit == 0 {
			return strconv.FormatInt(int64(d/u.unit), 10) + u.suffix
		}
	}
	return d.String()
}
