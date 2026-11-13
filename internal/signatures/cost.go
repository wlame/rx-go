package signatures

import (
	"fmt"
	"strconv"
)

// CostlyLongLineWindow is the long-line window above which
// `rx signatures check` warns: ten times the default (100), 2,000
// comparisons of each line. Every line is compared with the lengths of
// the window's lines on each side, 2 × window comparisons a line, so a
// window far above the default slows the whole scan.
const CostlyLongLineWindow = 1000

// CostWarnings are the warnings `rx signatures check` gives s for a cost
// that grows with a choice its author made: a long-line window above
// CostlyLongLineWindow. Empty for any other signature.
func CostWarnings(s *Signature) []string {
	var warnings []string
	if s.Measure != nil {
		// Go note: a type assertion with ok reads the parameters only
		// when the measure is a long-line one.
		if p, ok := s.Measure.Params.(LongLineParams); ok && p.Window > CostlyLongLineWindow {
			warnings = append(warnings, fmt.Sprintf(
				"costly long-line window: %d compares each line with %s neighbor lengths; above %d the scan slows with the window",
				p.Window, groupThousands(2*p.Window), CostlyLongLineWindow))
		}
	}
	return warnings
}

// groupThousands is n with a comma between each group of three digits
// (4,097).
func groupThousands(n int) string {
	digits := strconv.Itoa(n)
	out := make([]byte, 0, len(digits)+len(digits)/3)
	for i := range len(digits) {
		if i > 0 && (len(digits)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, digits[i])
	}
	return string(out)
}
