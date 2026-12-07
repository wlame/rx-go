package durations

import (
	"testing"
	"time"
)

// A duration is a whole number of days or Go's syntax, at most MaxDays
// days: a longer one, or one that does not fit a time.Duration, is an
// error rather than a wrapped-around value.
func TestParse(t *testing.T) {
	cases := []struct {
		text string
		want time.Duration
		ok   bool
	}{
		{"60s", time.Minute, true},
		{"500ms", 500 * time.Millisecond, true},
		{"1d", 24 * time.Hour, true},
		{"3650d", 3650 * 24 * time.Hour, true},
		{"3651d", 0, false},
		{"213504d", 0, false},
		{"9223372036854775807d", 0, false},
		{"87601h", 0, false},
		{"99999999999h", 0, false},
		{"-1d", 0, false},
		{"-5s", 0, false},
		{"d", 0, false},
	}
	for _, tc := range cases {
		got, err := Parse(tc.text)
		if (err == nil) != tc.ok || (tc.ok && got != tc.want) {
			t.Errorf("%q: %v, %v; want %v, ok=%v", tc.text, got, err, tc.want, tc.ok)
		}
	}
}

// A duration is written in the largest unit that divides it.
func TestFormat(t *testing.T) {
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"},
		{time.Minute, "1m"},
		{90 * time.Second, "90s"},
		{90 * time.Minute, "90m"},
		{48 * time.Hour, "2d"},
		{1500 * time.Millisecond, "1500ms"},
		{1500 * time.Microsecond, "1.5ms"},
	} {
		if got := Format(tc.d); got != tc.want {
			t.Errorf("Format(%v) = %q, want %q", int64(tc.d), got, tc.want)
		}
	}
}
