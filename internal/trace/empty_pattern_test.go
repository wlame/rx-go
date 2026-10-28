package trace

import (
	"context"
	"errors"
	"testing"
)

// An empty pattern is refused, alone or beside others, before the
// resolver walks or reads anything: it would match every line, which is
// never what an empty search box means; `^` asks for every line.
func TestRunResolved_RefusesAnEmptyPatternBeforeResolving(t *testing.T) {
	for _, patterns := range [][]string{{""}, {"a", ""}, {"", "a"}} {
		for _, fixed := range []bool{false, true} {
			resolved := false
			resolve := func(context.Context) (*SearchPlan, error) {
				resolved = true
				return &SearchPlan{}, nil
			}
			_, err := New().RunResolved(context.Background(), resolve, patterns, Options{RgExtraArgs: fixedArgs(fixed)})
			if err == nil || err.Error() != "pattern must not be empty" {
				t.Errorf("%q fixed=%v: err %v, want pattern must not be empty", patterns, fixed, err)
			}
			if !errors.Is(err, ErrInvalidPattern) || !errors.Is(err, ErrEmptyPattern) {
				t.Errorf("%q: %v is not ErrInvalidPattern and ErrEmptyPattern", patterns, err)
			}
			if resolved {
				t.Errorf("%q: the resolver ran", patterns)
			}
		}
	}
}

// fixedArgs is the rg argument -F turns into, or none.
func fixedArgs(fixed bool) []string {
	if fixed {
		return []string{"--fixed-strings"}
	}
	return nil
}
