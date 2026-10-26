package cachefill

import "testing"

// The thresholds whose byte count fits in an int64 are accepted; one
// past either end is refused with the bound and the value.
func TestCheckThresholdMB(t *testing.T) {
	for mb, want := range map[int64]string{
		0: "", -1: "", MaxThresholdMB: "", MinThresholdMB: "",
		MaxThresholdMB + 1: "must be at most 8796093022207, got 8796093022208",
		MinThresholdMB - 1: "must be at least -8796093022208, got -8796093022209",
		1<<63 - 1:          "must be at most 8796093022207, got 9223372036854775807",
	} {
		err := CheckThresholdMB(mb)
		got := ""
		if err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("CheckThresholdMB(%d) = %q, want %q", mb, got, want)
		}
	}
	if MaxThresholdMB != 8796093022207 || MinThresholdMB != -8796093022208 {
		t.Errorf("bounds %d..%d, want -8796093022208..8796093022207", MinThresholdMB, MaxThresholdMB)
	}
}

// ThresholdBytes is the byte count of a threshold within the bounds.
func TestThresholdBytes(t *testing.T) {
	for mb, want := range map[int64]int64{0: 0, 1: 1 << 20, -1: -(1 << 20), MaxThresholdMB: MaxThresholdMB << 20} {
		if got := ThresholdBytes(mb); got != want {
			t.Errorf("ThresholdBytes(%d) = %d, want %d", mb, got, want)
		}
	}
}
