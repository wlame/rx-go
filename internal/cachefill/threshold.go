package cachefill

import (
	"fmt"
	"math"
)

// bytesPerMB is the unit of an index threshold: `rx index --threshold`,
// the threshold of POST /v1/index and RX_LARGE_FILE_MB count MiB.
const bytesPerMB = 1 << 20

// MinThresholdMB and MaxThresholdMB bound an index threshold given in
// MB: the thresholds whose byte count fits in an int64. Outside them the
// multiplication by 1 MiB would wrap and turn a threshold that asks for
// no file into one that indexes every file.
const (
	MinThresholdMB = math.MinInt64 / bytesPerMB // -8796093022208
	MaxThresholdMB = math.MaxInt64 / bytesPerMB // 8796093022207
)

// CheckThresholdMB refuses a threshold outside MinThresholdMB ..
// MaxThresholdMB with `must be at most <max>, got <mb>` (or `at least
// <min>`); the caller puts the name of its flag or field before it.
func CheckThresholdMB(mb int64) error {
	switch {
	case mb > MaxThresholdMB:
		return fmt.Errorf("must be at most %d, got %d", int64(MaxThresholdMB), mb)
	case mb < MinThresholdMB:
		return fmt.Errorf("must be at least %d, got %d", int64(MinThresholdMB), mb)
	}
	return nil
}

// ThresholdBytes is the byte count of a threshold of mb MB. The caller
// has checked mb with CheckThresholdMB, so the product fits.
func ThresholdBytes(mb int64) int64 {
	return mb * bytesPerMB
}
