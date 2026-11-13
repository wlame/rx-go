package sigscan

import (
	"strings"
	"testing"
)

// MaskLineShown says whether the limit cut the line: a line longer than
// the limit is cut, masked or not; a line that fits, or fits exactly, is
// not.
func TestLineMasker_MaskLineShownSaysWhetherTheLimitCutTheLine(t *testing.T) {
	masker := newMasker(t, lineMaskSigs(t), 1<<20)
	plain := strings.Repeat("x", 100)
	for _, c := range []struct {
		label, line string
		limit       int
		cut         bool
	}{
		{"longer than the limit", plain, 64, true},
		{"exactly the limit", plain[:64], 64, false},
		{"shorter than the limit", "LINE 1 start", 64, false},
		{"masked and longer than the limit", "password=" + strings.Repeat("s", 40) + " " + plain, 64, true},
	} {
		got := masker.MaskLineShown([]byte(c.line), c.limit)
		if got.Cut != c.cut || len(got.Text) > c.limit {
			t.Errorf("%s: %+v, want cut %v and at most %d bytes", c.label, got, c.cut, c.limit)
		}
		text, masked := masker.MaskLine([]byte(c.line), c.limit)
		if text != got.Text || masked != got.Masked {
			t.Errorf("%s: MaskLine gives (%q, %v), MaskLineShown %+v", c.label, text, masked, got)
		}
	}
}
