package config

import "testing"

// RX_TIME is off unless set to a truthy value, in the boolean forms of
// every RX_* switch, any case; an empty value or another word is the
// default, off.
func TestReadTimes_ReadsTheBooleanForms(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"", false},
		{"1", true},
		{"true", true},
		{"YES", true},
		{"On", true},
		{"0", false},
		{"false", false},
		{"no", false},
		{"OFF", false},
		{"maybe", false},
	}
	for _, tc := range cases {
		t.Run("value "+tc.value, func(t *testing.T) {
			t.Setenv("RX_TIME", tc.value)
			if got := ReadTimes(); got != tc.want {
				t.Errorf("RX_TIME=%q: ReadTimes() = %v, want %v", tc.value, got, tc.want)
			}
		})
	}
}
