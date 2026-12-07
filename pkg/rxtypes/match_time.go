package rxtypes

import (
	"encoding/json"
	"fmt"
)

// MatchTime is the time of a match's line, the value of its member
// time_ms. It has three states on the wire: the member is absent when
// the search was not asked for times (the zero value), null when the
// line has no time, and the time otherwise.
//
// Go note: a *int64 has only two states, nil and a value, so it cannot
// tell "not asked for" from "no time". With `omitzero` on the field,
// encoding/json calls IsZero and leaves the member out when it is true;
// MarshalJSON writes the other two.
type MatchTime struct {
	// Asked is true when the search read times: the member is written.
	Asked bool
	// MS is the time in milliseconds since the Unix epoch, nil for a line
	// that has none.
	MS *int64
	// Written is the clock the stamped line writes, whatever zone it is in,
	// in milliseconds read as UTC; nil when there is no time. The human
	// output prints it. It is not in the JSON, whose reader gets the
	// instant alone.
	Written *int64
}

// IsZero reports whether the member is left out of the JSON: the search
// was not asked for times.
func (t MatchTime) IsZero() bool { return !t.Asked }

// MarshalJSON writes the time, or null for a line without one.
func (t MatchTime) MarshalJSON() ([]byte, error) { return json.Marshal(t.MS) }

// UnmarshalJSON reads a member that is present, null included: the
// search was asked for times. An absent member leaves the zero value,
// because encoding/json calls this only for a member it finds.
func (t *MatchTime) UnmarshalJSON(data []byte) error {
	var ms *int64
	if err := json.Unmarshal(data, &ms); err != nil {
		return fmt.Errorf("time_ms: %w", err)
	}
	*t = MatchTime{Asked: true, MS: ms}
	return nil
}
