package rxtypes

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// timedMatch is a match of an invented log whose time_ms is t.
func timedMatch(t MatchTime) Match {
	line, text := 2, "b"
	return Match{
		Pattern: "p1", File: "f1", Offset: 12, RelativeLineNumber: &line, AbsoluteLineNumber: 2,
		LineText: &text, TimeMS: t,
	}
}

// The member time_ms has three states on the wire: absent for a search
// without times, whose match is then written as it was before the member
// existed, null for a line without a time, and the time, last of all.
func TestMatch_TimeIsAbsentNullOrAValue(t *testing.T) {
	const members = `{"pattern":"p1","file":"f1","offset":12,"relative_line_number":2,"absolute_line_number":2,` +
		`"line_text":"b","submatches":null,"line_text_truncated":false,"submatches_truncated":false`
	ms := int64(1_772_442_001_250)
	for name, tc := range map[string]struct {
		time MatchTime
		want string
	}{
		"not asked for": {MatchTime{}, members + `}`},
		"no time":       {MatchTime{Asked: true}, members + `,"time_ms":null}`},
		"a time":        {MatchTime{Asked: true, MS: &ms}, members + `,"time_ms":1772442001250}`},
	} {
		t.Run(name, func(t *testing.T) {
			encoded, err := json.Marshal(timedMatch(tc.time))
			if err != nil {
				t.Fatal(err)
			}
			if string(encoded) != tc.want {
				t.Errorf("got  %s\nwant %s", encoded, tc.want)
			}
			var read Match
			if err := json.Unmarshal(encoded, &read); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(read.TimeMS, tc.time) {
				t.Errorf("read back as %+v, want %+v", read.TimeMS, tc.time)
			}
		})
	}
}

// The clock the log line writes is for the human output alone: it is not
// in the JSON.
func TestMatchTime_TheWrittenClockIsNotOnTheWire(t *testing.T) {
	ms, written := int64(1_768_467_605_000), int64(1_768_471_205_000)
	encoded, err := json.Marshal(timedMatch(MatchTime{Asked: true, MS: &ms, Written: &written}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(encoded), `"time_ms":1768467605000}`) || strings.Contains(string(encoded), "1768471205000") {
		t.Errorf("encoded as %s", encoded)
	}
}
